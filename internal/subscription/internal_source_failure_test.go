package subscription

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"

	"github.com/codermaybe/ethguard/rpc"
	"github.com/ethereum/go-ethereum/core/types"
)

func TestHeadLateInternalParentCannotReopenCompletedFetch(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a, fa := newHeadSource("a")
		b, fb := newHeadSource("b")
		c, _ := newHeadSource("c")
		n100 := &types.Header{Number: big.NewInt(100), Difficulty: big.NewInt(1)}
		n101 := &types.Header{Number: big.NewInt(101), Difficulty: big.NewInt(1), ParentHash: n100.Hash()}
		n102 := &types.Header{Number: big.NewInt(102), Difficulty: big.NewInt(1), ParentHash: n101.Hash()}
		started := make(chan struct{})
		release := make(chan struct{})
		mark := sync.OnceFunc(func() { close(started) })
		fast := func(context.Context, string, ...any) (json.RawMessage, error) {
			<-started
			return testHeader(n101), nil
		}
		slow := func(ctx context.Context, _ string, _ ...any) (json.RawMessage, error) {
			mark()
			<-ctx.Done()
			<-release
			return nil, fmt.Errorf("%w: %w", rpc.ErrInvalidOutcome, rpc.ErrInvalidResponseState)
		}
		s, err := startNewHeadSubscription(context.Background(), context.Background(), []Source{&headLookupSource{a, fast}, &headLookupSource{b, fast}, &headLookupSource{c, slow}}, testHeadPolicy(), rpc.CorroborationMajority, RuntimeHooks{})
		if err != nil {
			t.Fatal(err)
		}
		defer s.Close()
		synctest.Wait()
		pushLogsHead([]*newHeadTestFeed{fa, fb}, n100)
		if _, err := s.Next(context.Background()); err != nil {
			t.Fatal(err)
		}
		pushLogsHead([]*newHeadTestFeed{fa, fb}, n102)
		if event, err := s.Next(context.Background()); err != nil || len(event.Path.Appended) != 2 {
			t.Fatalf("parent proof: %+v / %v", event, err)
		}
		close(release)
		synctest.Wait()
		s.mu.Lock()
		stopping, cause := s.stopping, s.terminalCause
		s.mu.Unlock()
		if stopping || cause != nil {
			t.Fatalf("late internal reopened completed fetch: %v", cause)
		}
	})
}

func TestHeadInternalParentFailureBeforeCutoffIsTerminal(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a, fa := newHeadSource("a")
		b, fb := newHeadSource("b")
		n100 := &types.Header{Number: big.NewInt(100), Difficulty: big.NewInt(1)}
		n101 := &types.Header{Number: big.NewInt(101), Difficulty: big.NewInt(1), ParentHash: n100.Hash()}
		n102 := &types.Header{Number: big.NewInt(102), Difficulty: big.NewInt(1), ParentHash: n101.Hash()}
		cause := fmt.Errorf("%w: %w", rpc.ErrInvalidOutcome, rpc.ErrInvalidResponseState)
		lookup := func(context.Context, string, ...any) (json.RawMessage, error) { return nil, cause }
		s, err := startNewHeadSubscription(context.Background(), context.Background(), []Source{&headLookupSource{a, lookup}, &headLookupSource{b, lookup}}, testHeadPolicy(), rpc.CorroborationMajority, RuntimeHooks{})
		if err != nil {
			t.Fatal(err)
		}
		defer s.Close()
		pushLogsHead([]*newHeadTestFeed{fa, fb}, n100)
		if _, err := s.Next(context.Background()); err != nil {
			t.Fatal(err)
		}
		pushLogsHead([]*newHeadTestFeed{fa, fb}, n102)
		if _, err := s.Next(context.Background()); !errors.Is(err, rpc.ErrInvalidResponseState) {
			t.Fatalf("internal parent became recovery failure: %v", err)
		}
	})
}

func TestLogsInternalSourceFailureStopsBeforeFallback(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		block := makeLogsBlock(t, nil, 100, 1, 1)
		cause := fmt.Errorf("%w: %w", rpc.ErrInvalidOutcome, rpc.ErrInvalidResponseState)
		var calls atomic.Int32
		s, feeds := startTestLogs(t, context.Background(), `{}`, testLogsPolicy(), func(context.Context, string, ...any) (json.RawMessage, error) { calls.Add(1); return nil, cause })
		pushLogsHead(feeds, block.head)
		_, err := s.Next(context.Background())
		var terminal *LogsTerminalError
		if !errors.As(err, &terminal) || !errors.Is(err, rpc.ErrInvalidResponseState) || terminal.PathVersion != 0 {
			t.Fatalf("internal source failure retried/committed: %v", err)
		}
		if calls.Load() == 0 {
			t.Fatal("supplier was not called")
		}
		_ = s.Close()
		if s.budget.Used() != 0 || s.head.budget.Used() != 0 {
			t.Fatal("internal terminal retained memory")
		}
	})
}

func TestReceiptsInternalSourceFailureStopsBeforeCommit(t *testing.T) {
	for _, method := range []string{"eth_getBlockByHash", "eth_getBlockReceipts"} {
		t.Run(method, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				block := makeLogsBlock(t, nil, 100, 1, 1)
				lookup := receiptLookup(t, block)
				calls := 0
				cause := fmt.Errorf("%w: %w", rpc.ErrInvalidOutcome, rpc.ErrInvalidResponseState)
				s, feeds := startTestReceipts(t, context.Background(), nil, testReceiptsPolicy(), func(ctx context.Context, m string, args ...any) rpc.Response {
					if m == method {
						calls++
						return rpc.Response{Exchange: rpc.Exchange{Cause: cause}}
					}
					return lookup(ctx, m, args...)
				})
				pushLogsHead(feeds, block.head)
				_, err := s.Next(context.Background())
				var terminal *ReceiptsTerminalError
				if !errors.As(err, &terminal) || !errors.Is(err, rpc.ErrInvalidResponseState) || terminal.PathVersion != 0 || calls != 1 {
					t.Fatalf("internal source failure retried/committed: %v calls=%d", err, calls)
				}
				_ = s.Close()
				if s.budget.Used() != 0 || s.head.budget.Used() != 0 {
					t.Fatal("internal terminal retained memory")
				}
			})
		})
	}
}
