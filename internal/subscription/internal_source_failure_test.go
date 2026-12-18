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
	"time"

	"github.com/codermaybe/ethguard/rpc"
	"github.com/ethereum/go-ethereum/core/types"
)

func TestContentLateInternalFailureRespectsReceiveCutoff(t *testing.T) {
	for _, kind := range []string{"logs", "transactions", "receipts"} {
		for _, cutoff := range []string{"epoch", "timeout", "owner"} {
			t.Run(kind+"/"+cutoff, func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					block := makeLogsBlock(t, nil, 100, 1, 1)
					owner, cancel := context.WithCancel(context.Background())
					defer cancel()
					started := make(chan context.Context, 1)
					release := make(chan struct{})
					unblock := sync.OnceFunc(func() { close(release) })
					defer unblock()
					cause := fmt.Errorf("%w: %w", rpc.ErrInvalidOutcome, rpc.ErrInvalidResponseState)
					var feeds []*newHeadTestFeed
					var epochs *EpochGate
					var next func() error
					var closeStream func() error
					var terminal func() error
					var terminated <-chan struct{}
					var used func() uint64
					var requestTimeout time.Duration
					id := "source-0"
					if kind == "logs" {
						valid := logsFixtureLookup(t, block)
						var calls atomic.Int32
						p := testLogsPolicy()
						p.MaxConcurrentRequests = 1
						s, f := startTestLogs(t, owner, `{}`, p, func(ctx context.Context, m string, args ...any) (json.RawMessage, error) {
							if calls.Add(1) == 1 {
								started <- ctx
								<-release
								return nil, cause
							}
							return valid(ctx, m, args...)
						})
						feeds, epochs, id = f, s.head.epochs, "a"
						requestTimeout = p.RequestTimeout
						next = func() error {
							e, err := s.Next(context.Background())
							if err == nil && e.Path.Appended[0].ObjectSupplier.Epoch.SourceID == id {
								t.Fatal("late supplier selected")
							}
							return err
						}
						closeStream, terminal, terminated = s.Close, s.TerminalError, s.Terminated()
						used = func() uint64 { return s.budget.Used() + s.head.budget.Used() }
					} else {
						valid := receiptLookup(t, block)
						target := "eth_getBlockByHash"
						if kind == "receipts" {
							target = "eth_getBlockReceipts"
						}
						p := testReceiptsPolicy()
						p.MaxConcurrentRequests = 1
						s, f := startTestReceipts(t, owner, nil, p, func(ctx context.Context, m string, args ...any) rpc.Response {
							if m == target {
								started <- ctx
								<-release
								return rpc.Response{Exchange: rpc.Exchange{Cause: cause}}
							}
							return valid(ctx, m, args...)
						}, valid)
						feeds, epochs = f, s.head.epochs
						requestTimeout = p.RequestTimeout
						next = func() error {
							e, err := s.Next(context.Background())
							if err == nil && kind == "transactions" && e.Path.Appended[0].BlockSupplier.Epoch.SourceID == id {
								t.Fatal("late transaction supplier selected")
							}
							return err
						}
						closeStream, terminal, terminated = s.Close, s.TerminalError, s.Terminated()
						used = func() uint64 { return s.budget.Used() + s.head.budget.Used() }
					}
					pushLogsHead(feeds, block.head)
					request := <-started
					switch cutoff {
					case "epoch":
						if _, err := epochs.Open(id); err != nil {
							t.Fatal(err)
						}
					case "timeout":
						time.Sleep(requestTimeout)
						synctest.Wait()
						if !errors.Is(request.Err(), context.DeadlineExceeded) {
							t.Fatalf("request cutoff not effective: %v", request.Err())
						}
					case "owner":
						cancel()
						<-terminated
					}
					unblock()
					if cutoff != "owner" {
						err := next()
						if errors.Is(err, rpc.ErrInvalidOutcome) || errors.Is(err, rpc.ErrInvalidResponseState) {
							t.Fatalf("late internal failure reopened scope: %v", err)
						}
						if kind == "receipts" {
							// Two-source receipt majority still needs the failed member;
							// unlike transaction/log object proof, one supplier cannot win.
							if !errors.Is(err, ErrRecoveryExhausted) {
								t.Fatalf("late receipt failure changed quorum result: %v", err)
							}
						} else if err != nil {
							t.Fatalf("independent fallback lost: %v", err)
						}
					}
					_ = closeStream()
					if errors.Is(terminal(), rpc.ErrInvalidOutcome) || (cutoff == "owner" && terminal() != nil) || used() != 0 {
						t.Fatalf("late terminal or leaked ownership: %v bytes=%d", terminal(), used())
					}
				})
			})
		}
	}
}

func TestLogsAcceptedInternalFailureSurvivesOwnerCleanup(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		block := makeLogsBlock(t, nil, 100, 1, 1)
		owner, cancel := context.WithCancel(context.Background())
		defer cancel()
		started, release := make(chan struct{}), make(chan struct{})
		unblock := sync.OnceFunc(func() { close(release) })
		defer unblock()
		var calls atomic.Int32
		cause := fmt.Errorf("%w: %w", rpc.ErrInvalidOutcome, rpc.ErrInvalidResponseState)
		s, feeds := startTestLogs(t, owner, `{}`, testLogsPolicy(), func(context.Context, string, ...any) (json.RawMessage, error) {
			if calls.Add(1) == 1 {
				<-started
				return nil, cause
			}
			close(started)
			<-release
			return nil, cause
		})
		pushLogsHead(feeds, block.head)
		<-s.Terminated()
		if !errors.Is(s.TerminalError(), rpc.ErrInvalidResponseState) {
			t.Fatalf("accepted internal cause missing: %v", s.TerminalError())
		}
		select {
		case <-s.done:
			t.Fatal("cleanup skipped blocked supplier")
		default:
		}
		cancel()
		unblock()
		_ = s.Close()
		if !errors.Is(s.TerminalError(), rpc.ErrInvalidResponseState) || s.budget.Used() != 0 || s.head.budget.Used() != 0 {
			t.Fatalf("cleanup rewrote internal cause or leaked ownership: %v", s.TerminalError())
		}
	})
}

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

func TestHeadLateInternalParentRespectsReceiveCutoff(t *testing.T) {
	for _, cutoff := range []string{"epoch", "timeout", "owner"} {
		t.Run(cutoff, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				a, fa := newHeadSource("a")
				b, fb := newHeadSource("b")
				owner, cancel := context.WithCancel(context.Background())
				defer cancel()
				n100 := &types.Header{Number: big.NewInt(100), Difficulty: big.NewInt(1)}
				n101 := &types.Header{Number: big.NewInt(101), Difficulty: big.NewInt(1), ParentHash: n100.Hash()}
				n102 := &types.Header{Number: big.NewInt(102), Difficulty: big.NewInt(1), ParentHash: n101.Hash()}
				started, release := make(chan context.Context, 2), make(chan struct{})
				unblock := sync.OnceFunc(func() { close(release) })
				defer unblock()
				cause := fmt.Errorf("%w: %w", rpc.ErrInvalidOutcome, rpc.ErrInvalidResponseState)
				lookup := func(ctx context.Context, _ string, _ ...any) (json.RawMessage, error) {
					started <- ctx
					<-release
					return nil, cause
				}
				p := testHeadPolicy()
				p.RequestTimeout = time.Second
				s, err := startNewHeadSubscription(owner, context.Background(), []Source{&headLookupSource{a, lookup}, &headLookupSource{b, lookup}}, p, rpc.CorroborationMajority, RuntimeHooks{})
				if err != nil {
					t.Fatal(err)
				}
				pushLogsHead([]*newHeadTestFeed{fa, fb}, n100)
				if _, err := s.Next(context.Background()); err != nil {
					t.Fatal(err)
				}
				pushLogsHead([]*newHeadTestFeed{fa, fb}, n102)
				requests := []context.Context{<-started, <-started}
				switch cutoff {
				case "epoch":
					for _, id := range []string{"a", "b"} {
						if _, err := s.epochs.Open(id); err != nil {
							t.Fatal(err)
						}
					}
				case "timeout":
					time.Sleep(p.RequestTimeout)
					synctest.Wait()
					for _, request := range requests {
						if !errors.Is(request.Err(), context.DeadlineExceeded) {
							t.Fatalf("deadline not effective: %v", request.Err())
						}
					}
				case "owner":
					cancel()
					<-s.Terminated()
				}
				unblock()
				if cutoff != "owner" {
					if event, err := s.Next(context.Background()); errors.Is(err, rpc.ErrInvalidOutcome) || err == nil {
						t.Fatalf("late parent revived: %+v / %v", event, err)
					}
				}
				_ = s.Close()
				if errors.Is(s.TerminalError(), rpc.ErrInvalidOutcome) || (cutoff == "owner" && s.TerminalError() != nil) || s.budget.Used() != 0 {
					t.Fatalf("late parent cause/ownership: %v bytes=%d", s.TerminalError(), s.budget.Used())
				}
			})
		})
	}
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
