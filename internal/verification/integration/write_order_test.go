package ethguard_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/internal/rpccall/methods"
	"github.com/codermaybe/ethguard/internal/rpccall/sourcecapture"
	guardruntime "github.com/codermaybe/ethguard/internal/runtime"
	"github.com/codermaybe/ethguard/internal/sources/pool"
	"github.com/codermaybe/ethguard/internal/sources/transport"
	"github.com/codermaybe/ethguard/rpc"
)

type orderedWriteTransport struct {
	call func(context.Context, string, ...any) rpc.Response
}

func (s orderedWriteTransport) Call(ctx context.Context, method string, args ...any) rpc.Response {
	return s.call(ctx, method, args...)
}
func (s orderedWriteTransport) CallBounded(ctx context.Context, _ int64, method string, args ...any) rpc.Response {
	return s.call(ctx, method, args...)
}
func (orderedWriteTransport) ChainID(context.Context) (*big.Int, error) { return big.NewInt(1), nil }
func (s orderedWriteTransport) ChainIDBounded(ctx context.Context, _ int64) (*big.Int, error) {
	return s.ChainID(ctx)
}
func (orderedWriteTransport) Close() {}
func (s orderedWriteTransport) DialContext(context.Context, string) (transport.Transport, error) {
	return s, nil
}
func (orderedWriteTransport) SupportsBoundedReads() bool { return true }

func orderedWriteResponse(raw json.RawMessage) rpc.Response {
	return rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeCompleted}, Answer: rpc.Answer{Kind: rpc.AnswerResult, Result: raw}}
}

// D=1 retains the parent's workspace across dependency I/O. Exercise caller
// cancellation while the second source is binding, after the first source has
// formed a valid receipt observation. A majority cannot concurrently cancel a
// dependency inside this serial admission stage.
func TestSyncWriteDependencyCancellationEvidenceOrder(t *testing.T) {
	for _, completed := range []bool{true, false} {
		t.Run(fmt.Sprintf("dependency-completed-before-cancel=%t", completed), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				raw, hash := writeTxFixture(t)
				receipt := syncReceiptFixture(t, hash, 17)
				header, err := json.Marshal(wireHeader(referenceHeader(17, 0)))
				if err != nil {
					t.Fatal(err)
				}
				firstBound := make(chan struct{})
				entered := make(chan struct{})
				dependencyResponse := make(chan rpc.Response, 1)
				members := make([]pool.Member, 2)
				for i := range members {
					members[i] = pool.Member{Name: fmt.Sprintf("node-%c", 'a'+i), URL: fmt.Sprintf("http://node-%d.test", i)}
					members[i].Dialer = orderedWriteTransport{call: func(ctx context.Context, method string, args ...any) rpc.Response {
						switch method {
						case methods.MethodSendRawTransaction:
							return orderedWriteResponse(json.RawMessage(`"` + hash.Hex() + `"`))
						case methods.MethodGetTransactionReceipt:
							if i == 1 {
								select {
								case <-firstBound:
								case <-ctx.Done():
									return rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeStarted, Cause: ctx.Err()}}
								}
							}
							return orderedWriteResponse(receipt)
						case methods.MethodGetBlockByNumber:
							if len(args) == 2 && args[0] == "latest" {
								return orderedWriteResponse(header)
							}
							if len(args) != 2 || args[0] != "0x11" {
								t.Errorf("dependency must bind receipt height: %v", args)
							}
							if i == 0 {
								close(firstBound)
								return orderedWriteResponse(header)
							}
							response := rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeStarted}}
							if completed {
								response = orderedWriteResponse(header)
							}
							close(entered)
							<-ctx.Done()
							// Complete bytes survive cancellation before final delivery.
							response.Exchange.Cause = ctx.Err()
							dependencyResponse <- response
							return response
						default:
							t.Errorf("unexpected method %s", method)
							return rpc.Response{}
						}
					}}
				}
				p, err := pool.NewWithMembers(1, members)
				if err != nil {
					t.Fatal(err)
				}
				defer p.Close()
				engine, err := guardruntime.Build(guardruntime.Inputs{Pool: p, CollectTimeout: time.Hour, Corroboration: adjudication.Corroboration{Mode: rpc.CorroborationMajority, Floor: 1}})
				if err != nil {
					t.Fatal(err)
				}
				collector := sourcecapture.New(sourcecapture.Config{BudgetBytes: 1 << 20})
				ctx, cancel := context.WithCancel(sourcecapture.WithCapture(t.Context(), collector))
				defer cancel()
				finished := make(chan struct{})
				var wait *guardruntime.ReceiptWait
				go func() {
					defer close(finished)
					got, write, observed, callErr := engine.BroadcastAndWait(ctx, raw, nil)
					wait = observed
					if !errors.Is(callErr, context.Canceled) || got != nil || write == nil || write.Status != rpc.WriteAccepted {
						t.Errorf("sync result: receipt=%+v write=%+v err=%v", got, write, callErr)
					}
				}()
				select {
				case <-entered:
				case <-finished:
					t.Fatal("sync call finished before entering the expected dependency")
				case <-time.After(time.Second):
					cancel()
					<-finished
					t.Fatal("receipt did not reach the expected dependency")
				}
				synctest.Wait()
				select {
				case <-finished:
					t.Fatal("decided before dependency cancellation")
				default:
				}
				cancel()
				<-finished
				synctest.Wait()
				response := <-dependencyResponse
				wantProgress, wantKind := rpc.ExchangeStarted, rpc.AnswerUnassessed
				if completed {
					wantProgress, wantKind = rpc.ExchangeCompleted, rpc.AnswerResult
				}
				if response.Exchange.Progress != wantProgress || response.Answer.Kind != wantKind || !errors.Is(response.Exchange.Cause, context.Canceled) || (completed && !bytes.Equal(response.Answer.Result, header)) {
					t.Fatalf("dependency exchange lost its completion boundary: %+v", response)
				}
				if wait == nil || wait.LastObservation == nil || wait.LastObservation.Decision == nil || wait.LastObservation.Sequence != 1 || wait.LastAttempt != wait.LastObservation {
					t.Fatalf("missing formed observation: %+v", wait)
				}
				d := wait.LastObservation.Decision
				if d.Status != rpc.Unknown || len(d.Support) != 1 || len(d.Sources) != 2 {
					t.Fatalf("cancellation changed fixed-basis evidence: %+v", d)
				}
				canceled := d.Sources[1]
				if canceled.Exchange.Progress != rpc.ExchangeCompleted || canceled.Exchange.Cause != nil || canceled.Answer.Kind != rpc.AnswerResult || canceled.Answer.Interpretation.State != rpc.InterpretationUnassessed || !errors.Is(canceled.Answer.Interpretation.Cause, rpc.ErrDecisionComplete) {
					t.Fatalf("receipt answer must survive canceled dependency admission: %+v", canceled)
				}
				material := collector.Snapshot()
				found := false
				for _, item := range material.Raw {
					if item.Source == canceled.Source && item.Stage == "dependency" {
						found = true
						if item.Error != context.Canceled.Error() || (completed && !bytes.Equal(item.Value, header)) || (!completed && len(item.Value) != 0) {
							t.Fatalf("dependency material lost event order: %+v", item)
						}
					}
				}
				if !found {
					t.Fatal("missing canceled dependency material")
				}
				// This caller-cancellation scenario has two honest broadcasters.
				// Check its own raw trail rather than the three-source helper's
				// intentionally dissenting broadcaster / majority-cancel model.
				broadcasts, receipts := map[string]int{}, map[string]int{}
				for _, item := range material.Raw {
					switch item.Stage {
					case "broadcast":
						if item.Method != methods.MethodSendRawTransaction || string(item.Value) != `"`+hash.Hex()+`"` || item.Error != "" {
							t.Fatalf("broadcast evidence: %+v", item)
						}
						broadcasts[item.Source.URL]++
					case "response":
						if item.Method == methods.MethodGetTransactionReceipt {
							if !bytes.Equal(item.Value, receipt) || item.Error != "" {
								t.Fatalf("receipt evidence: %+v", item)
							}
							receipts[item.Source.URL]++
						} else {
							if item.Method != "anchor" || item.Error != "" {
								t.Fatalf("reference evidence: %+v", item)
							}
							assertSyncHeaderEvidence(t, item.Value)
						}
					case "dependency":
						if item.Method != methods.MethodGetBlockByNumber {
							t.Fatalf("dependency method: %+v", item)
						}
						if len(item.Value) != 0 {
							assertSyncHeaderEvidence(t, item.Value)
						}
					case "admission":
						if item.Source != canceled.Source || item.Method != methods.MethodGetTransactionReceipt || len(item.Value) != 0 || !strings.Contains(item.Error, context.Canceled.Error()) {
							t.Fatalf("canceled admission: %+v", item)
						}
					case "collect":
						if item.Source != (rpc.SourceRef{}) || item.Error != context.Canceled.Error() || len(item.Value) != 0 {
							t.Fatalf("canceled collection: %+v", item)
						}
					default:
						t.Fatalf("unexpected raw stage: %+v", item)
					}
				}
				for _, source := range p.VotingMembers() {
					if broadcasts[source.Ref().URL] != 1 || receipts[source.Ref().URL] != 1 {
						t.Fatalf("source %s broadcast/receipt counts = %d/%d", source.Ref().URL, broadcasts[source.Ref().URL], receipts[source.Ref().URL])
					}
				}
			})
		})
	}
}

func TestSyncWriteDoesNotAccumulateSupportAcrossRounds(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		raw, hash := writeTxFixture(t)
		receipt := syncReceiptFixture(t, hash, 17)
		header, err := json.Marshal(wireHeader(referenceHeader(17, 0)))
		if err != nil {
			t.Fatal(err)
		}
		var broadcasts atomic.Int32
		var rounds [3]atomic.Int32
		thirdEntered := make(chan struct{}, 3)
		members := make([]pool.Member, 3)
		for i := range members {
			members[i] = pool.Member{Name: fmt.Sprintf("node-%c", 'a'+i), URL: fmt.Sprintf("http://round-%d.test", i)}
			members[i].Dialer = orderedWriteTransport{call: func(ctx context.Context, method string, _ ...any) rpc.Response {
				switch method {
				case methods.MethodSendRawTransaction:
					broadcasts.Add(1)
					return orderedWriteResponse(json.RawMessage(`"` + hash.Hex() + `"`))
				case methods.MethodGetBlockByNumber:
					return orderedWriteResponse(header)
				case methods.MethodGetTransactionReceipt:
					round := rounds[i].Add(1)
					if round >= 3 {
						thirdEntered <- struct{}{}
						<-ctx.Done()
						return rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeStarted, Cause: ctx.Err()}}
					}
					if int(round)-1 == i {
						return orderedWriteResponse(receipt)
					}
					return rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeCompleted}, Answer: rpc.ProtocolAnswer(scriptRPCError{code: -32601, msg: "receipt unavailable"})}
				default:
					t.Errorf("unexpected method %s", method)
					return rpc.Response{}
				}
			}}
		}
		p, err := pool.NewWithMembers(1, members)
		if err != nil {
			t.Fatal(err)
		}
		defer p.Close()
		engine, err := guardruntime.Build(guardruntime.Inputs{Pool: p, CollectTimeout: time.Hour, Corroboration: adjudication.Corroboration{Mode: rpc.CorroborationMajority, Floor: 2}})
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		done := make(chan struct{})
		var wait *guardruntime.ReceiptWait
		var write *rpc.WriteDecision
		var callErr error
		go func() {
			defer close(done)
			var got json.RawMessage
			got, write, wait, callErr = engine.BroadcastAndWait(ctx, raw, nil)
			if got != nil {
				t.Errorf("cross-round votes produced a receipt: %s", got)
			}
		}()
		for range members {
			select {
			case <-thirdEntered:
			case <-done:
				t.Fatal("operation completed before the independent third round started")
			}
		}
		synctest.Wait()
		select {
		case <-done:
			t.Fatal("cross-round votes completed the operation")
		default:
		}
		cancel()
		<-done
		synctest.Wait()
		if !errors.Is(callErr, context.Canceled) || errors.Is(callErr, rpc.ErrInsufficientSupport) || write == nil || write.Status != rpc.WriteAccepted || broadcasts.Load() != 3 {
			t.Fatalf("round cutoff changed broadcast or terminal: write=%+v sends=%d err=%v", write, broadcasts.Load(), callErr)
		}
		if wait == nil || wait.LastAttempt == nil || wait.LastObservation == nil || wait.LastAttempt.Sequence != 3 || wait.LastObservation.Sequence != 2 {
			t.Fatalf("lost independent receipt rounds: %+v", wait)
		}
		observed, last := wait.LastObservation.Decision, wait.LastAttempt.Decision
		if !errors.Is(wait.LastObservation.Err, rpc.ErrInsufficientSupport) || observed.Adjudication.Basis != 3 || observed.Adjudication.Required != 2 || len(observed.Support) != 1 || observed.Support[0].Name != "node-b" || len(observed.Adjudication.Candidates) != 1 || len(observed.Adjudication.Candidates[0].Sources) != 1 || observed.Adjudication.Candidates[0].Sources[0].Name != "node-b" {
			t.Fatalf("second round inherited first-round support: %+v", wait.LastObservation)
		}
		if last == nil || last.Adjudication.Reason != rpc.ReasonUnassessed || len(last.Support) != 0 || len(last.Adjudication.Candidates) != 0 {
			t.Fatalf("interrupted third round inherited votes: %+v", last)
		}
		for i := range rounds {
			if rounds[i].Load() != 3 {
				t.Fatalf("source %d queried %d rounds", i, rounds[i].Load())
			}
		}
		if state := engine.MemoryStatus(); state.ActiveSyncWrites != 0 || state.InFlightLight != 0 || state.WaitingCalls != 0 {
			t.Fatalf("write permits leaked: %+v", state)
		}
	})
}

type orderedBinaryTransaction func() ([]byte, error)

func (tx orderedBinaryTransaction) MarshalBinary() ([]byte, error) { return tx() }

// A receipt deadline starts after broadcast, not when the operation enters.
// Every source is registered before either side of the deadline is checked.
func TestSyncWriteVirtualReceiptDeadline(t *testing.T) {
	zero := time.Duration(0)
	explicit := time.Second
	for _, tc := range []struct {
		name    string
		timeout *time.Duration
		parent  time.Duration
		want    time.Duration
		typed   bool
	}{
		{name: "nil-default", want: 20 * time.Second},
		{name: "zero-default", timeout: &zero, want: 20 * time.Second},
		{name: "explicit", timeout: &explicit, want: explicit},
		{name: "parent-earlier", parent: time.Second, want: time.Second},
		{name: "typed-callback-mutates-timeout", timeout: &explicit, want: explicit, typed: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				raw, hash := writeTxFixture(t)
				header, err := json.Marshal(wireHeader(referenceHeader(17, 0)))
				if err != nil {
					t.Fatal(err)
				}
				broadcast := make(chan struct{})
				registered := make(chan struct{})
				onceRegistered := sync.OnceFunc(func() { close(registered) })
				var broadcasts, receipts atomic.Int32
				members := make([]pool.Member, 3)
				for i := range members {
					members[i] = pool.Member{Name: fmt.Sprintf("node-%d", i), URL: fmt.Sprintf("http://deadline-%d.test", i)}
					members[i].Dialer = orderedWriteTransport{call: func(ctx context.Context, method string, _ ...any) rpc.Response {
						switch method {
						case methods.MethodSendRawTransaction:
							broadcasts.Add(1)
							<-broadcast
							return orderedWriteResponse(json.RawMessage(`"` + hash.Hex() + `"`))
						case methods.MethodGetBlockByNumber:
							return orderedWriteResponse(header)
						case methods.MethodGetTransactionReceipt:
							receipts.Add(1)
							onceRegistered()
							return orderedWriteResponse(json.RawMessage("null"))
						default:
							t.Errorf("unexpected method %s", method)
							return rpc.Response{}
						}
					}}
				}
				p, err := pool.NewWithMembers(1, members)
				if err != nil {
					t.Fatal(err)
				}
				defer p.Close()
				engine, err := guardruntime.Build(guardruntime.Inputs{Pool: p, CollectTimeout: 24 * time.Hour, Corroboration: adjudication.Corroboration{Mode: rpc.CorroborationMajority, Floor: 1}})
				if err != nil {
					t.Fatal(err)
				}
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				// The parent clock starts at entry; only the receipt clock must
				// exclude the hour spent waiting for broadcast completion.
				if tc.parent != 0 {
					var stop context.CancelFunc
					ctx, stop = context.WithTimeout(ctx, time.Hour+tc.parent)
					defer stop()
				}
				done := make(chan struct{})
				var wait *guardruntime.ReceiptWait
				var callErr error
				var encodings int
				timeout := tc.timeout
				if timeout != nil {
					value := *timeout
					timeout = &value
				}
				go func() {
					defer close(done)
					var receipt json.RawMessage
					var write *rpc.WriteDecision
					if tc.typed {
						tx := orderedBinaryTransaction(func() ([]byte, error) {
							encodings++
							*timeout = 24 * time.Hour
							return raw, nil
						})
						receipt, write, wait, callErr = engine.BroadcastTransactionAndWait(ctx, tx, timeout)
					} else {
						receipt, write, wait, callErr = engine.BroadcastAndWait(ctx, raw, timeout)
					}
					if receipt != nil || write == nil || write.Status != rpc.WriteAccepted {
						t.Errorf("deadline changed broadcast: receipt=%+v write=%+v", receipt, write)
					}
				}()
				synctest.Wait()
				if broadcasts.Load() != 3 || receipts.Load() != 0 {
					t.Fatalf("broadcast checkpoint: sends=%d reads=%d", broadcasts.Load(), receipts.Load())
				}
				time.Sleep(time.Hour)
				synctest.Wait()
				select {
				case <-done:
					t.Fatal("receipt timeout consumed by broadcast")
				default:
				}
				deadline := time.Now().Add(tc.want)
				close(broadcast)
				<-registered
				synctest.Wait()
				remaining := time.Until(deadline)
				if remaining <= 0 {
					t.Fatal("request registration exceeded the receipt deadline")
				}
				time.Sleep(remaining - time.Nanosecond)
				synctest.Wait()
				select {
				case <-done:
					t.Fatalf("deadline fired early: %v", callErr)
				default:
				}
				time.Sleep(time.Nanosecond)
				<-done
				synctest.Wait()
				if !errors.Is(callErr, context.DeadlineExceeded) || errors.Is(callErr, rpc.ErrNotFound) || wait == nil || wait.LastAttempt == nil || wait.LastObservation == nil || !errors.Is(wait.LastObservation.Err, rpc.ErrNotFound) {
					t.Fatalf("deadline lost semantic history: wait=%+v err=%v", wait, callErr)
				}
				if tc.typed && encodings != 1 {
					t.Fatalf("typed transaction encoded %d times", encodings)
				}
				if broadcasts.Load() != 3 || wait.LastAttempt.Sequence < 2 {
					t.Fatalf("polling did not retry without rebroadcast: sends=%d wait=%+v", broadcasts.Load(), wait)
				}
				if tc.parent == 0 && ctx.Err() != nil {
					t.Fatalf("receipt timeout canceled parent: %v", ctx.Err())
				}
			})
		})
	}
}
