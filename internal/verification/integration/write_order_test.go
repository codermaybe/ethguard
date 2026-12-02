package ethguard_test

import (
	"bytes"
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

	"github.com/codermaybe/ethguard/ethapi"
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
func (orderedWriteTransport) ChainID(context.Context) (*big.Int, error) { return big.NewInt(1), nil }
func (orderedWriteTransport) Close()                                    {}
func (s orderedWriteTransport) DialContext(context.Context, string) (transport.Transport, error) {
	return s, nil
}

func orderedWriteResponse(raw json.RawMessage) rpc.Response {
	return rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeCompleted}, Answer: rpc.Answer{Kind: rpc.AnswerResult, Result: raw}}
}

// Exercise the same BroadcastAndWait -> real receipt admission -> majority
// cancellation path as TestSyncWriteRootEvidenceWithoutCapture. Only the
// source exchanges are controlled: no resolver, decision or evidence is mocked.
func TestSyncWriteCancellationEvidenceOrder(t *testing.T) {
	for _, completed := range []bool{true, false} {
		t.Run(fmt.Sprintf("dependency-completed-before-cancel=%t", completed), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				raw, hash := writeTxFixture(t)
				receipt := syncReceiptFixture(t, hash, 17)
				header, err := json.Marshal(referenceHeader(17, 0))
				if err != nil {
					t.Fatal(err)
				}
				entered := make(chan struct{})
				majority := make(chan struct{})
				minorityResponse := make(chan rpc.Response, 1)
				members := make([]pool.Member, 3)
				for i := range members {
					members[i] = pool.Member{Name: fmt.Sprintf("node-%c", 'a'+i), URL: fmt.Sprintf("http://node-%d.test", i)}
					members[i].Dialer = orderedWriteTransport{call: func(ctx context.Context, method string, args ...any) rpc.Response {
						switch method {
						case methods.MethodSendRawTransaction:
							value := hash.Hex()
							if i == 2 {
								value = syncForeignHash().Hex()
							}
							return orderedWriteResponse(json.RawMessage(`"` + value + `"`))
						case methods.MethodGetTransactionReceipt:
							return orderedWriteResponse(receipt)
						case methods.MethodGetBlockByNumber:
							if len(args) == 2 && args[0] == "latest" {
								return orderedWriteResponse(header)
							}
							if len(args) != 2 || args[0] != "0x11" {
								t.Errorf("dependency must bind receipt height: %v", args)
							}
							if i != 2 {
								<-majority
								return orderedWriteResponse(header)
							}
							response := rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeStarted}}
							if completed {
								response = orderedWriteResponse(header)
							}
							close(entered)
							<-ctx.Done()
							// This is the native HTTP contract: complete bytes survive
							// cancellation between body completion and final delivery.
							response.Exchange.Cause = ctx.Err()
							minorityResponse <- response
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
				collector := sourcecapture.NewCollector(sourcecapture.Config{BudgetBytes: 1 << 20})
				ctx := sourcecapture.WithCollector(t.Context(), collector)
				finished := make(chan struct{})
				var wait *guardruntime.ReceiptWait
				go func() {
					defer close(finished)
					got, write, observed, callErr := engine.BroadcastAndWait(ctx, raw, nil)
					wait = observed
					if callErr != nil || got == nil || string(got.TransactionHash) != hash.Hex() || write.Status != rpc.WriteAccepted {
						t.Errorf("sync result: receipt=%+v write=%+v err=%v", got, write, callErr)
					}
				}()
				<-entered
				synctest.Wait()
				select {
				case <-finished:
					t.Fatal("decided before the majority's dependencies completed")
				default:
				}
				close(majority)
				<-finished
				synctest.Wait()
				response := <-minorityResponse
				wantProgress, wantKind := rpc.ExchangeStarted, rpc.AnswerUnassessed
				if completed {
					wantProgress, wantKind = rpc.ExchangeCompleted, rpc.AnswerResult
				}
				if response.Exchange.Progress != wantProgress || response.Answer.Kind != wantKind || !errors.Is(response.Exchange.Cause, context.Canceled) || (completed && !bytes.Equal(response.Answer.Result, header)) {
					t.Fatalf("minority exchange lost its completion boundary: %+v", response)
				}
				if wait == nil || wait.LastObservation == nil || wait.LastObservation.Decision == nil || wait.LastObservation.Sequence != 1 {
					t.Fatalf("missing final observation: %+v", wait)
				}
				d := wait.LastObservation.Decision
				if d.Status != rpc.Corroborated || len(d.Support) != 2 || len(d.Faults) != 0 || len(d.Sources) != 3 {
					t.Fatalf("minority cancellation changed fixed-basis result: %+v", d)
				}
				minority := d.Sources[2]
				if minority.Exchange.Progress != rpc.ExchangeCompleted || minority.Exchange.Cause != nil || minority.Answer.Kind != rpc.AnswerResult || minority.Answer.Interpretation.State != rpc.InterpretationUnassessed || !errors.Is(minority.Answer.Interpretation.Cause, rpc.ErrDecisionComplete) {
					t.Fatalf("receipt answer must survive canceled dependency admission: %+v", minority)
				}
				material := collector.Snapshot()
				found := false
				for _, item := range material.Raw {
					if item.Source == minority.Source && item.Stage == "dependency" {
						found = true
						if item.Error != rpc.ErrDecisionComplete.Error() || (completed && !bytes.Equal(item.Value, header)) || (!completed && len(item.Value) != 0) {
							t.Fatalf("dependency material lost event order: %+v", item)
						}
					}
				}
				if !found {
					t.Fatal("missing canceled dependency material")
				}
				refs := make([]rpc.SourceRef, 3)
				wantRaw := make(map[string]json.RawMessage)
				for i, source := range p.VotingMembers() {
					refs[i] = source.Ref()
					wantRaw[source.Ref().URL] = receipt
				}
				assertSyncRawEvidenceForSources(t, &material, refs, hash, wantRaw, 1, d)
			})
		})
	}
}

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
	}{
		{name: "nil-default", want: 20 * time.Second},
		{name: "zero-default", timeout: &zero, want: 20 * time.Second},
		{name: "explicit", timeout: &explicit, want: explicit},
		{name: "parent-earlier", parent: time.Second, want: time.Second},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				raw, hash := writeTxFixture(t)
				header, err := json.Marshal(referenceHeader(17, 0))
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
				go func() {
					defer close(done)
					var receipt *ethapi.Receipt
					var write *rpc.WriteDecision
					receipt, write, wait, callErr = engine.BroadcastAndWait(ctx, raw, tc.timeout)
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
