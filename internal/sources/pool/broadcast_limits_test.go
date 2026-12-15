package pool

import (
	"context"
	"errors"
	"fmt"
	"math"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/codermaybe/ethguard/internal/jsonsafe"
	upstream "github.com/codermaybe/ethguard/internal/sources/transport"
	nativehttp "github.com/codermaybe/ethguard/internal/sources/transport/http"
	"github.com/codermaybe/ethguard/rpc"
	"github.com/codermaybe/ethguard/rpctest"
)

const boundedBroadcastMethod = "eth_sendRawTransaction"

func TestBroadcastLimitsPreflightIncludesEveryFixedMember(t *testing.T) {
	for _, chain := range []uint64{0, 1} {
		for _, fixed := range []bool{false, true} {
			for _, state := range []string{"active", "closed", "cooldown", "identity invalid"} {
				t.Run(fmt.Sprintf("chain=%d/fixed=%t/%s", chain, fixed, state), func(t *testing.T) {
					good := newDeclaredReadDialer(newBoundedReadPeer(), true)
					bad := newDeclaredReadDialer(newBoundedReadPeer(), false)
					p, err := NewWithMembers(chain, []Member{
						{Name: "first", URL: "http://first.example", Dialer: good},
						{Name: "last", URL: "http://last.example", Dialer: bad},
					})
					if err != nil {
						t.Fatal(err)
					}
					t.Cleanup(p.Close)
					members := p.VotingMembers()
					switch state {
					case "closed":
						members[1].close()
					case "cooldown":
						for range eligibleFailureThreshold {
							members[1].stats.observeFailure(errors.New("reset"))
						}
					case "identity invalid":
						members[1].identityMu.Lock()
						members[1].identityInvalid = true
						members[1].identityMu.Unlock()
					}
					before := members[1].Health()
					opts := []BroadcastOption{WithBroadcastLimits(777, 333)}
					if fixed {
						opts = append(opts, WithBroadcastSources(members))
					}
					emissions, err := p.Broadcast(t.Context(), boundedBroadcastMethod, []any{"0x01"}, opts...)
					if !errors.Is(err, upstream.ErrBoundedReadUnsupported) || errors.Is(err, rpc.ErrMemoryBudget) || len(emissions) != 0 || good.dialCount() != 0 || bad.dialCount() != 0 {
						t.Fatalf("partial broadcast before fleet preflight: emissions=%d good/bad dials=%d/%d err=%v", len(emissions), good.dialCount(), bad.dialCount(), err)
					}
					after := members[1].Health()
					if before.Successes != after.Successes || before.Failures != after.Failures || members[0].Health().Successes != 0 || members[0].Health().Failures != 0 {
						t.Fatal("capability rejection changed source health")
					}
				})
			}
		}
	}
}

func TestBroadcastLimitsRejectInvalidAndCanceledDeclarationsBeforeDial(t *testing.T) {
	for _, limits := range [][2]int64{{0, 1}, {1, 0}, {-1, -1}, {-1, 1}, {1, -1}, {math.MaxInt64, 1}, {1, jsonsafe.MaxBodyBytes + 1}} {
		t.Run(fmt.Sprint(limits), func(t *testing.T) {
			dialer := newDeclaredReadDialer(newBoundedReadPeer(), true)
			p, err := NewWithMembers(0, []Member{{Name: "s", URL: "http://source.example", Dialer: dialer}})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(p.Close)
			emissions, err := p.Broadcast(t.Context(), boundedBroadcastMethod, nil, WithBroadcastLimits(limits[0], limits[1]))
			if !errors.Is(err, rpc.ErrInvalidRequest) || errors.Is(err, rpc.ErrMemoryBudget) || len(emissions) != 0 {
				t.Fatalf("invalid declaration=%v emissions=%d", err, len(emissions))
			}
			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			_, err = p.Broadcast(ctx, boundedBroadcastMethod, nil, WithBroadcastLimits(limits[0], limits[1]))
			if !errors.Is(err, context.Canceled) || dialer.dialCount() != 0 {
				t.Fatalf("cancellation precedence/dial changed: %v dials=%d", err, dialer.dialCount())
			}
		})
	}
	for _, badSources := range [][]*Source{{nil}, {}} {
		p := testPool(t, 0, WithDialer(nativehttp.NewDialer()))
		emissions, err := p.Broadcast(t.Context(), boundedBroadcastMethod, nil, WithBroadcastSources(badSources), WithBroadcastLimits(128, 128))
		if err == nil || len(emissions) != 0 {
			t.Fatal("invalid fixed basis reached scheduling")
		}
	}
}

func TestBroadcastLimitsPassActualCapsAndZeroKeepsLegacy(t *testing.T) {
	for _, chain := range []uint64{0, 1} {
		t.Run(fmt.Sprint(chain), func(t *testing.T) {
			peers := []*boundedReadPeer{newBoundedReadPeer(), newBoundedReadPeer()}
			members := make([]Member, len(peers))
			for i, peer := range peers {
				members[i] = Member{Name: fmt.Sprint(i), URL: fmt.Sprintf("http://source%d.example", i), Dialer: newDeclaredReadDialer(peer, true)}
			}
			p, err := NewWithMembers(chain, members)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(p.Close)
			emissions, err := p.Broadcast(t.Context(), boundedBroadcastMethod, []any{"0x01"}, WithBroadcastLimits(777, 333))
			if err != nil || len(emissions) != 2 {
				t.Fatalf("bounded broadcast: %v count=%d", err, len(emissions))
			}
			for _, peer := range peers {
				if !reflect.DeepEqual(peer.businessCaps, []int64{777}) || chain == 1 && !reflect.DeepEqual(peer.identityCaps, []int64{333}) || chain == 0 && len(peer.identityCaps) != 0 {
					t.Fatalf("wrong actual limits: business=%v identity=%v", peer.businessCaps, peer.identityCaps)
				}
			}
		})
	}
	legacy := &contractTransport{}
	legacy.result = []byte(`"0x1"`)
	dialer := &contractDialer{transport: legacy}
	p, err := NewWithMembers(0, []Member{{Name: "legacy", URL: "http://legacy.example", Dialer: dialer}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Close)
	for _, opts := range [][]BroadcastOption{nil, {WithBroadcastLimits(0, 0)}} {
		emissions, err := p.Broadcast(t.Context(), boundedBroadcastMethod, nil, opts...)
		if err != nil || len(emissions) != 1 || !emissions[0].Attempted {
			t.Fatalf("zero limits changed legacy transport: count=%d err=%v", len(emissions), err)
		}
	}
	if calls, probes, _ := legacy.counts(); calls != 2 || probes != 0 || dialer.dialCount() != 1 {
		t.Fatalf("legacy calls=%d probes=%d dials=%d", calls, probes, dialer.dialCount())
	}
}

func TestBroadcastLimitsHTTPIdentityBusinessCapsAndRecovery(t *testing.T) {
	node := rpctest.NewNode(1)
	t.Cleanup(node.Close)
	node.Return("eth_chainId", "0x"+strings.Repeat("f", 2048))
	node.Return(boundedBroadcastMethod, "0x"+strings.Repeat("a", 64))
	p, err := NewWithMembers(1, []Member{{Name: "s", URL: node.URL()}}, WithDialer(nativehttp.NewDialer()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Close)
	source := p.VotingMembers()[0]
	call := func() ([]Emission, error) {
		return p.Broadcast(t.Context(), boundedBroadcastMethod, []any{"0x01"}, WithBroadcastLimits(128, 128))
	}
	emissions, err := call()
	var capErr *upstream.BodyLimitError
	if !errors.Is(err, rpc.ErrMemoryBudget) || len(emissions) != 1 || !errors.As(emissions[0].Response.Err(), &capErr) || capErr.Source != upstream.LocalMethodCap || emissions[0].Response.Exchange.Progress != rpc.ExchangeNotStarted || !emissions[0].Attempted {
		t.Fatalf("identity cap lost local/attempt facts: %+v %v", emissions, err)
	}
	if calls := node.Calls(); len(calls) != 1 || calls[0].Method != "eth_chainId" || source.Health().Failures != 0 || source.Health().Successes != 0 || source.isIdentityInvalid() {
		t.Fatal("identity cap retried, sent business, or penalized source")
	}
	node.Return("eth_chainId", "0x1")
	if emissions, err = call(); err != nil || len(emissions) != 1 || emissions[0].Response.Err() != nil {
		t.Fatalf("identity cap poisoned recovery: %+v %v", emissions, err)
	}
	node.Return(boundedBroadcastMethod, strings.Repeat("x", 4096))
	emissions, err = call()
	capErr = nil
	if !errors.Is(err, rpc.ErrMemoryBudget) || len(emissions) != 1 || !errors.As(emissions[0].Response.Err(), &capErr) || capErr.Source != upstream.LocalMethodCap || !emissions[0].Attempted || emissions[0].Response.Exchange.Progress < rpc.ExchangeStarted {
		t.Fatalf("business cap lost sent facts: %+v %v", emissions, err)
	}
	if h := source.Health(); h.Successes != 1 || h.Failures != 0 {
		t.Fatalf("local cap changed health: %+v", h)
	}
	node.Return(boundedBroadcastMethod, "0x"+strings.Repeat("a", 64))
	if _, err := call(); err != nil {
		t.Fatal(err)
	}
	var identities, writes int
	for _, call := range node.Calls() {
		if call.Method == "eth_chainId" {
			identities++
		} else if call.Method == boundedBroadcastMethod {
			writes++
		}
	}
	if identities != 2 || writes != 3 || source.Health().Successes != 2 || source.Health().Failures != 0 {
		t.Fatalf("unexpected retry/health: identity=%d writes=%d health=%+v", identities, writes, source.Health())
	}
}

func TestBroadcastLimitsKeepsWholeWaveAcrossDifferentHeights(t *testing.T) {
	entered, finish := make(chan int, 3), make(chan struct{})
	var once sync.Once
	release := func() { once.Do(func() { close(finish) }) }
	t.Cleanup(release)
	var members []Member
	for i := range 3 {
		node := rpctest.NewNode(1)
		t.Cleanup(node.Close)
		node.Return("eth_blockNumber", []string{"0x1", "0x64", "0x65"}[i])
		node.Handle(boundedBroadcastMethod, func(call rpctest.Call) (any, error) {
			entered <- i
			if i != 0 {
				select {
				case <-finish:
				case <-call.Context.Done():
					return nil, call.Context.Err()
				}
			}
			return "0x" + strings.Repeat("a", 64), nil
		})
		members = append(members, Member{Name: fmt.Sprint(i), URL: node.URL()})
	}
	p, err := NewWithMembers(0, members, WithDialer(nativehttp.NewDialer()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Close)
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	heights, err := p.Collect(ctx, "eth_blockNumber", nil, CollectOptions{})
	if err != nil || len(heights) != len(members) {
		t.Fatalf("block numbers: %+v, err=%v", heights, err)
	}
	for _, emission := range heights {
		if !emission.Attempted || emission.Response.Err() != nil {
			t.Fatalf("block number: %+v", emission)
		}
	}
	type result struct {
		emissions []Emission
		err       error
	}
	done := make(chan result, 1)
	go func() {
		emissions, err := p.Broadcast(ctx, boundedBroadcastMethod, []any{"0x01"}, WithBroadcastLimits(128, 128))
		done <- result{emissions: emissions, err: err}
	}()
	for range 3 {
		select {
		case <-entered:
		case <-ctx.Done():
			t.Fatal("bounded broadcast did not contact the whole fleet concurrently")
		}
	}
	select {
	case <-done:
		t.Fatal("broadcast stopped before every member completed")
	default:
	}
	release()
	select {
	case result := <-done:
		if result.err != nil || len(result.emissions) != 3 {
			t.Fatalf("whole wave failed: %v count=%d", result.err, len(result.emissions))
		}
		for i, emission := range result.emissions {
			if !emission.Attempted || emission.Response.Err() != nil || emission.Src.Name() != fmt.Sprint(i) {
				t.Fatalf("member %d was skipped/canceled/reordered", i)
			}
		}
	case <-ctx.Done():
		t.Fatal("broadcast did not join its fleet")
	}
}

func TestBroadcastSourcesOptionSnapshotsEachApplicationAndCanBeReused(t *testing.T) {
	first, second := rpctest.NewNode(1), rpctest.NewNode(1)
	t.Cleanup(first.Close)
	t.Cleanup(second.Close)
	first.Return(boundedBroadcastMethod, "first")
	second.Return(boundedBroadcastMethod, "second")
	p, err := NewWithMembers(0, []Member{{Name: "first", URL: first.URL()}, {Name: "second", URL: second.URL()}}, WithDialer(nativehttp.NewDialer()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Close)
	members := p.VotingMembers()
	snapshot := []*Source{members[0]}
	option := WithBroadcastSources(snapshot)
	applied, proceed := make(chan struct{}), make(chan struct{})
	var once sync.Once
	release := func() { once.Do(func() { close(proceed) }) }
	t.Cleanup(release)
	type result struct {
		emissions []Emission
		err       error
	}
	done := make(chan result, 1)
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	go func() {
		emissions, err := p.Broadcast(ctx, boundedBroadcastMethod, nil, option, func(*broadcastConfig) { close(applied); <-proceed }, WithBroadcastLimits(128, 128))
		done <- result{emissions, err}
	}()
	select {
	case <-applied:
	case <-ctx.Done():
		t.Fatal("source option was not applied")
	}
	// The option has finished reading the caller slice. Its copied config
	// must retain first, while the next application must observe second.
	snapshot[0] = members[1]
	release()
	select {
	case result := <-done:
		if result.err != nil || len(result.emissions) != 1 || result.emissions[0].Src != members[0] {
			t.Fatal("caller mutation changed an already applied source snapshot")
		}
	case <-ctx.Done():
		t.Fatal("first invocation did not complete")
	}
	var wg sync.WaitGroup
	results := make(chan result, 4)
	for range 4 {
		wg.Go(func() {
			emissions, err := p.Broadcast(ctx, boundedBroadcastMethod, nil, option, WithBroadcastLimits(128, 128))
			results <- result{emissions, err}
		})
	}
	wg.Wait()
	close(results)
	for result := range results {
		if result.err != nil || len(result.emissions) != 1 || result.emissions[0].Src != members[1] {
			t.Fatal("reusing a source option lost per-invocation membership")
		}
	}
	if len(first.Calls()) != 1 || len(second.Calls()) != 4 {
		t.Fatal("option snapshots contacted unintended members")
	}
	for _, bounded := range []bool{false, true} {
		opts := []BroadcastOption{WithBroadcastSources(nil)}
		if bounded {
			opts = append(opts, WithBroadcastLimits(128, 128))
		}
		if emissions, err := p.Broadcast(ctx, boundedBroadcastMethod, nil, opts...); err != nil || len(emissions) != 2 {
			t.Fatal("nil sources stopped selecting the default fleet")
		}
		opts[0] = WithBroadcastSources([]*Source{})
		before := len(first.Calls()) + len(second.Calls())
		if emissions, err := p.Broadcast(ctx, boundedBroadcastMethod, nil, opts...); !errors.Is(err, ErrNoEligibleSource) || len(emissions) != 0 || len(first.Calls())+len(second.Calls()) != before {
			t.Fatal("explicit empty sources stopped selecting an empty fleet")
		}
	}
}

func TestBroadcastForwardLimitsStopAtLocalResponseCap(t *testing.T) {
	first, second := rpctest.NewNode(1), rpctest.NewNode(1)
	t.Cleanup(first.Close)
	t.Cleanup(second.Close)
	first.Return(boundedBroadcastMethod, strings.Repeat("x", 2048))
	second.Return(boundedBroadcastMethod, "0x"+strings.Repeat("a", 64))
	p, err := NewWithMembers(0, []Member{{Name: "first", URL: first.URL()}, {Name: "second", URL: second.URL()}}, WithDialer(nativehttp.NewDialer()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Close)
	members := p.VotingMembers()
	emissions, err := p.Forward(t.Context(), boundedBroadcastMethod, []any{"0x01"}, CollectOptions{Sources: members, ResponseLimit: 128, IdentityResponseLimit: 128})
	if !errors.Is(err, rpc.ErrMemoryBudget) || len(emissions) != 1 || !emissions[0].Attempted || emissions[0].Src != members[0] || len(first.Calls()) != 1 || len(second.Calls()) != 0 {
		t.Fatalf("forwarded local cap retried/submitted elsewhere: first=%d second=%d emissions=%d err=%v", len(first.Calls()), len(second.Calls()), len(emissions), err)
	}
	if members[0].Health().Failures != 0 || members[0].Health().Successes != 0 {
		t.Fatal("local cap penalized the first forwarded member")
	}
}
