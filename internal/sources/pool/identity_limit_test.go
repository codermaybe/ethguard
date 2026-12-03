package pool

import (
	"context"
	"errors"
	"fmt"
	"math/big"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	upstream "github.com/codermaybe/ethguard/internal/sources/transport"
	nativehttp "github.com/codermaybe/ethguard/internal/sources/transport/http"
	"github.com/codermaybe/ethguard/rpc"
	"github.com/codermaybe/ethguard/rpctest"
)

func TestBoundedIdentityLimitStopsBusinessAndRecovery(t *testing.T) {
	for _, route := range []string{"collect", "voting", "forward", "stream"} {
		for _, wireLimit := range []int64{0, 128} {
			t.Run(fmt.Sprintf("%s/wire=%d", route, wireLimit), func(t *testing.T) {
				node := rpctest.NewNode(1)
				t.Cleanup(node.Close)
				node.Return("eth_chainId", "0x"+strings.Repeat("f", 4096))
				node.Return("m", "ok")
				p, err := NewWithMembers(1, []Member{{Name: "s", URL: node.URL()}}, WithDialer(nativehttp.Dialer{BodyLimit: wireLimit}))
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(p.Close)
				members := p.VotingMembers()
				opts := CollectOptions{Sources: members, ResponseLimit: 128, IdentityResponseLimit: 128, DeferHealth: true}
				emissions, err := runBoundedReadRoute(t.Context(), p, route, opts)
				if len(emissions) != 1 {
					t.Fatalf("emissions=%v err=%v", emissions, err)
				}
				e := emissions[0]
				var exceeded *upstream.BodyLimitError
				if !errors.Is(e.Response.Err(), rpc.ErrMemoryBudget) || !errors.As(e.Response.Err(), &exceeded) || exceeded.Source != upstream.LocalMethodCap || e.Response.Exchange.Progress != rpc.ExchangeNotStarted {
					t.Fatalf("probe failure became a business observation: %+v", e.Response)
				}
				e.FinalizeHealth(e.Response.Err())
				if h := members[0].Health(); h.Successes != 0 || h.Failures != 0 || members[0].isIdentityInvalid() {
					t.Fatalf("probe cap changed health/identity: health=%+v invalid=%v", h, members[0].isIdentityInvalid())
				}
				calls := node.Calls()
				if len(calls) != 1 || calls[0].Method != "eth_chainId" {
					t.Fatalf("probe was retried or business was sent: %+v", calls)
				}
				// Local rejection did not cache an invalid identity. The next
				// invocation may verify a now-valid source and send business.
				node.Return("eth_chainId", "0x1")
				emissions, err = runBoundedReadRoute(t.Context(), p, route, opts)
				if err != nil || len(emissions) != 1 || emissions[0].Response.Err() != nil {
					t.Fatalf("valid follow-up result=%v err=%v", emissions, err)
				}
				emissions[0].FinalizeHealth(nil)
				calls = node.Calls()
				if len(calls) != 3 || calls[1].Method != "eth_chainId" || calls[2].Method != "m" {
					t.Fatalf("follow-up request sequence=%+v", calls)
				}
				if h := members[0].Health(); h.Successes != 1 || h.Failures != 0 {
					t.Fatalf("follow-up health=%+v", h)
				}
			})
		}
	}
}

func TestBoundedIdentityLimitKeepsAnotherSourceUsable(t *testing.T) {
	large, valid := rpctest.NewNode(1), rpctest.NewNode(1)
	t.Cleanup(large.Close)
	t.Cleanup(valid.Close)
	large.Return("eth_chainId", "0x"+strings.Repeat("f", 4096))
	large.Return("m", "must not send")
	valid.Return("m", "ok")
	p, err := NewWithMembers(1, []Member{{Name: "large", URL: large.URL()}, {Name: "valid", URL: valid.URL()}}, WithDialer(nativehttp.NewDialer()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Close)
	emissions, err := runBoundedReadRoute(t.Context(), p, "stream", CollectOptions{ResponseLimit: 128, IdentityResponseLimit: 128, DeferHealth: true})
	if err != nil || len(emissions) != 2 || p.Len() != 2 {
		t.Fatalf("emissions=%v err=%v members=%d", emissions, err, p.Len())
	}
	for _, e := range emissions {
		e.FinalizeHealth(e.Response.Err())
		if e.Src.Name() == "large" {
			if !errors.Is(e.Response.Err(), rpc.ErrMemoryBudget) || e.Src.Health().Successes != 0 || e.Src.Health().Failures != 0 {
				t.Fatalf("large probe=%+v health=%+v", e.Response, e.Src.Health())
			}
		} else if e.Response.Err() != nil || string(e.Response.Answer.Result) != `"ok"` || e.Src.Health().Successes != 1 || e.Src.Health().Failures != 0 {
			t.Fatalf("valid source=%+v health=%+v", e.Response, e.Src.Health())
		}
	}
	if len(large.Calls()) != 1 || len(valid.Calls()) != 2 {
		t.Fatalf("request counts large=%d valid=%d", len(large.Calls()), len(valid.Calls()))
	}
}

func TestBoundedIdentityMismatchStaysSticky(t *testing.T) {
	peer := newBoundedReadPeer()
	peer.chainID = big.NewInt(2)
	dialer := newDeclaredReadDialer(peer, true)
	p, err := NewWithMembers(1, []Member{{Name: "s", URL: "http://example.test", Dialer: dialer}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Close)
	for range 2 {
		emissions, err := p.Collect(t.Context(), "m", nil, CollectOptions{Sources: p.VotingMembers(), ResponseLimit: 1024, IdentityResponseLimit: 256})
		if !errors.Is(err, ErrChainIDMismatch) || len(emissions) != 1 || !errors.Is(emissions[0].Response.Err(), ErrChainIDMismatch) {
			t.Fatalf("mismatch result=%v err=%v", emissions, err)
		}
	}
	if calls, probes, _ := peer.counts(); calls != 0 || probes != 1 || !p.VotingMembers()[0].isIdentityInvalid() {
		t.Fatalf("sticky mismatch calls=%d probes=%d", calls, probes)
	}
}

// Done marks the exact point where verifyChainID has found a shared probe
// and entered its wait select. No scheduler delay is used as proof of entry.
type identityWaitContext struct {
	context.Context
	waiting chan struct{}
	once    sync.Once
}

func (c *identityWaitContext) Done() <-chan struct{} {
	c.once.Do(func() { close(c.waiting) })
	return c.Context.Done()
}

func awaitIdentitySignal(t *testing.T, ch <-chan struct{}) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(3 * time.Second):
		t.Fatal("identity test did not reach its ordered gate")
	}
}

func awaitIdentityError(t *testing.T, ch <-chan error) error {
	t.Helper()
	select {
	case err := <-ch:
		return err
	case <-time.After(3 * time.Second):
		t.Fatal("identity call did not finish")
		return nil
	}
}

func TestBoundedIdentityWaiterCancellationDoesNotCancelWinner(t *testing.T) {
	peer := newBoundedReadPeer()
	entered, finish := make(chan struct{}), make(chan struct{})
	var finishOnce sync.Once
	release := func() { finishOnce.Do(func() { close(finish) }) }
	t.Cleanup(release)
	peer.probe = func(ctx context.Context, _ int64) (*big.Int, error) {
		close(entered)
		select {
		case <-finish:
			return big.NewInt(1), ctx.Err()
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	src := &Source{expectedChainID: 1}
	winner := make(chan error, 1)
	go func() { winner <- src.verifyChainID(t.Context(), peer, 256) }()
	awaitIdentitySignal(t, entered)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	waitCtx := &identityWaitContext{Context: ctx, waiting: make(chan struct{})}
	waiter := make(chan error, 1)
	go func() { waiter <- src.verifyChainID(waitCtx, peer, 512) }()
	awaitIdentitySignal(t, waitCtx.waiting)
	cancel()
	if err := awaitIdentityError(t, waiter); !errors.Is(err, context.Canceled) {
		t.Fatalf("waiter error=%v", err)
	}
	select {
	case err := <-winner:
		t.Fatalf("waiter canceled winner: %v", err)
	default:
	}
	release()
	if err := awaitIdentityError(t, winner); err != nil {
		t.Fatal(err)
	}
	if err := src.verifyChainID(t.Context(), peer, 1024); err != nil {
		t.Fatal(err)
	}
	peer.probeMu.Lock()
	defer peer.probeMu.Unlock()
	if len(peer.identityCaps) != 1 || peer.identityCaps[0] != 256 {
		t.Fatalf("winner/cached identity caps=%v", peer.identityCaps)
	}
}

func TestBoundedIdentityCanceledWinnerExitsBeforeWaiterRetries(t *testing.T) {
	peer := newBoundedReadPeer()
	entered, canceled, exit := make(chan struct{}), make(chan struct{}), make(chan struct{})
	var exitOnce sync.Once
	release := func() { exitOnce.Do(func() { close(exit) }) }
	t.Cleanup(release)
	var probes atomic.Int32
	peer.probe = func(ctx context.Context, _ int64) (*big.Int, error) {
		if probes.Add(1) == 1 {
			close(entered)
			<-ctx.Done()
			close(canceled)
			<-exit // Cancellation is not proof that the probe has exited.
			return nil, ctx.Err()
		}
		return big.NewInt(1), nil
	}
	src := &Source{expectedChainID: 1}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	winner := make(chan error, 1)
	go func() { winner <- src.verifyChainID(ctx, peer, 256) }()
	awaitIdentitySignal(t, entered)
	waitCtx := &identityWaitContext{Context: t.Context(), waiting: make(chan struct{})}
	waiter := make(chan error, 1)
	go func() { waiter <- src.verifyChainID(waitCtx, peer, 512) }()
	awaitIdentitySignal(t, waitCtx.waiting)
	cancel()
	awaitIdentitySignal(t, canceled)
	if probes.Load() != 1 {
		t.Fatal("waiter acquired probe before previous winner exited")
	}
	src.identityMu.Lock()
	checking, checked, invalid := src.identityChecking != nil, src.identityChecked, src.identityInvalid
	src.identityMu.Unlock()
	if !checking || checked || invalid {
		t.Fatalf("canceling probe state checking=%v checked=%v invalid=%v", checking, checked, invalid)
	}
	release()
	if err := awaitIdentityError(t, winner); !errors.Is(err, context.Canceled) {
		t.Fatalf("winner error=%v", err)
	}
	if err := awaitIdentityError(t, waiter); err != nil {
		t.Fatalf("new winner error=%v", err)
	}
	peer.probeMu.Lock()
	defer peer.probeMu.Unlock()
	if len(peer.identityCaps) != 2 || peer.identityCaps[0] != 256 || peer.identityCaps[1] != 512 {
		t.Fatalf("retried probe did not keep new winner's cap: %v", peer.identityCaps)
	}
}
