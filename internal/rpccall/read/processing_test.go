package read

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/internal/rpccall/methods"
	"github.com/codermaybe/ethguard/internal/rpccall/sourcecapture"
	"github.com/codermaybe/ethguard/internal/sources/pool"
	nativehttp "github.com/codermaybe/ethguard/internal/sources/transport/http"
	"github.com/codermaybe/ethguard/observe"
	"github.com/codermaybe/ethguard/rpc"
	"github.com/codermaybe/ethguard/rpctest"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
)

type readProcessingGate struct {
	permits chan struct{}
	waiting chan struct{}
}

func newReadProcessingGate() *readProcessingGate {
	return &readProcessingGate{make(chan struct{}, 1), make(chan struct{}, 16)}
}
func (g *readProcessingGate) Acquire(ctx context.Context) (func(), error) {
	select {
	case g.permits <- struct{}{}:
	default:
		select {
		case g.waiting <- struct{}{}:
		default:
		}
		select {
		case g.permits <- struct{}{}:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	var once sync.Once
	return func() { once.Do(func() { <-g.permits }) }, nil
}

type processingRecorder func(observe.DecisionEvent)

func (f processingRecorder) RecordDecision(e observe.DecisionEvent) { f(e) }

type processingReference struct {
	gate *readProcessingGate
	ref  rpc.ReferenceEvidence
}

func (s processingReference) Establish(ctx context.Context, _ adjudication.Invocation, _ rpc.ReferenceRequest) (*rpc.ReferenceEvidence, error) {
	release, err := s.gate.Acquire(ctx)
	if err != nil {
		return nil, err
	}
	defer release()
	ref := s.ref
	return &ref, nil
}
func (s processingReference) EstablishBounded(ctx context.Context, in adjudication.Invocation, r rpc.ReferenceRequest, _ ReceiveLimits) (*rpc.ReferenceEvidence, error) {
	return s.Establish(ctx, in, r)
}
func processingRead(t *testing.T, node *rpctest.Node, method string, gate *readProcessingGate, opts ...Option) (*Aggregator, *pool.Pool) {
	t.Helper()
	p := fixedPoolWith(t, 1, nil, pool.Member{Name: "s", URL: node.URL(), Dialer: nativehttp.NewDialer()})
	plan, err := methods.PlanFor(method)
	if err != nil {
		t.Fatal(err)
	}
	opts = append(opts, WithDecodeGate(gate), WithPlans(map[string]adjudication.ReadPlan{method: plan}))
	return New(p, adjudication.Corroboration{Floor: 1}, opts...), p
}
func TestProcessingHTTPCompletedBodyCanceledWhileWaitingForD(t *testing.T) {
	for _, kind := range []string{"result", "revert"} {
		t.Run(kind, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			node := rpctest.NewNode(1)
			defer node.Close()
			gate := newReadProcessingGate()
			held := make(chan func(), 1)
			method := methods.MethodGasPrice
			params := []any(nil)
			wantKind := rpc.AnswerResult
			if kind == "revert" {
				method = methods.MethodCall
				params = []any{map[string]any{}, "pending"}
				wantKind = rpc.AnswerProtocolError
			}
			node.Handle(method, func(c rpctest.Call) (any, error) {
				release, err := gate.Acquire(c.Context)
				if err != nil {
					return nil, err
				}
				held <- release
				if kind == "revert" {
					return nil, rpctest.RPCErrorWithData(3, "execution reverted", json.RawMessage(`"0xdead"`), true)
				}
				return "0x7", nil
			})
			p := fixedPoolWith(t, 1, nil, pool.Member{Name: "s", URL: node.URL(), Dialer: nativehttp.NewDialer()})
			plan, err := methods.PlanFor(method)
			if err != nil {
				t.Fatal(err)
			}
			plan.Workload = adjudication.WorkloadHeavy
			a := New(p, adjudication.Corroboration{Floor: 1}, WithDecodeGate(gate), WithPlans(map[string]adjudication.ReadPlan{method: plan}))
			type result struct {
				d   rpc.Decision
				err error
			}
			done := make(chan result, 1)
			go func() {
				d, err := a.AggregateStrict(ctx, rpc.Request{Method: method, Params: params}, declaredReadLimits())
				done <- result{d, err}
			}()
			var release func()
			select {
			case release = <-held:
			case <-ctx.Done():
				t.Fatal("HTTP handler never ran")
			}
			defer release()
			select {
			case <-gate.waiting:
			case <-ctx.Done():
				t.Fatal("completed body never queued for D")
			}
			cancel()
			got := <-done
			if !errors.Is(got.err, context.Canceled) || got.d.Value != nil || len(got.d.Sources) != 1 {
				t.Fatalf("canceled D wait: %+v %v", got.d, got.err)
			}
			source := got.d.Sources[0]
			if source.Exchange.Progress != rpc.ExchangeCompleted || source.Exchange.Cause != nil || source.Answer.Kind != wantKind || source.Answer.Interpretation.State != rpc.InterpretationUnassessed || !errors.Is(source.Answer.Interpretation.Cause, context.Canceled) || errors.Is(got.err, rpc.ErrMemoryBudget) || errors.Is(got.err, rpc.ErrDecisionComplete) || errors.Is(got.err, rpc.ErrInvalidCanonicalResult) {
				t.Fatalf("rewritten completed exchange: %+v %v", source, got.err)
			}
			// A completed protocol answer owns its healthy exchange independently
			// of method processing; only an unprocessed Result is health-neutral.
			if h := p.VotingMembers()[0].Health(); h.Failures != 0 || kind == "result" && h.Successes != 0 || kind == "revert" && h.Successes != 1 {
				t.Fatalf("processing cancellation rewrote communication health: %+v", h)
			}
		})
	}
}
func TestProcessingHTTPRecorderOutsideDAndValidatedHealthSurvivesCancel(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	gate := newReadProcessingGate()
	node := rpctest.NewNode(1)
	defer node.Close()
	node.Return(methods.MethodGasPrice, "0x7")
	var called bool
	a, p := processingRead(t, node, methods.MethodGasPrice, gate, WithRecorder(processingRecorder(func(observe.DecisionEvent) {
		release, err := gate.Acquire(ctx)
		if err != nil {
			t.Error(err)
			return
		}
		release()
		called = true
		cancel()
	})))
	d, err := a.AggregateStrict(ctx, rpc.Request{Method: methods.MethodGasPrice}, declaredReadLimits())
	if err != nil || !called || len(d.Sources) != 1 || d.Sources[0].Answer.Interpretation.State != rpc.InterpretationValidated {
		t.Fatalf("validated result rewritten: %+v %v", d, err)
	}
	if h := p.VotingMembers()[0].Health(); h.Successes != 1 || h.Failures != 0 {
		t.Fatalf("validated health rewritten: %+v", h)
	}
}
func processingHeader(t *testing.T) (*types.Header, json.RawMessage) {
	t.Helper()
	h := &types.Header{Number: big.NewInt(1), UncleHash: types.EmptyUncleHash, TxHash: types.EmptyTxsHash, ReceiptHash: types.EmptyReceiptsHash, Difficulty: new(big.Int), GasLimit: 100, GasUsed: 50, BaseFee: big.NewInt(10)}
	raw, err := h.MarshalJSON()
	if err != nil {
		t.Fatal(err)
	}
	return h, processingHeaderWire(t, raw)
}
func TestProcessingHTTPD1UncleFeeAndLogsDependencies(t *testing.T) {
	for _, kind := range []string{"uncle", "fee", "logs"} {
		t.Run(kind, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			gate := newReadProcessingGate()
			node := rpctest.NewNode(1)
			defer node.Close()
			head, header := processingHeader(t)
			var method string
			var params []any
			var deps atomic.Int32
			dependency := func(raw json.RawMessage) rpctest.Handler {
				return func(c rpctest.Call) (any, error) {
					release, err := gate.Acquire(c.Context)
					if err != nil {
						return nil, err
					}
					release()
					deps.Add(1)
					return raw, nil
				}
			}
			switch kind {
			case "uncle":
				uncle := &types.Header{Number: big.NewInt(1), Difficulty: new(big.Int), GasLimit: 1, Time: 1}
				u, err := uncle.MarshalJSON()
				if err != nil {
					t.Fatal(err)
				}
				head.UncleHash = types.CalcUncleHash([]*types.Header{uncle})
				header, err = head.MarshalJSON()
				if err != nil {
					t.Fatal(err)
				}
				var obj map[string]json.RawMessage
				if err = json.Unmarshal(processingHeaderWire(t, header), &obj); err != nil {
					t.Fatal(err)
				}
				obj["size"], _ = json.Marshal(fmt.Sprintf("0x%x", types.NewBlockWithHeader(head).Size()))
				obj["transactions"] = json.RawMessage(`[]`)
				obj["uncles"], _ = json.Marshal([]common.Hash{uncle.Hash()})
				raw, _ := json.Marshal(obj)
				method = methods.MethodGetBlockByHash
				params = []any{head.Hash().Hex(), true}
				node.Return(method, json.RawMessage(raw))
				node.Handle("eth_getUncleByBlockHashAndIndex", dependency(processingHeaderWire(t, u)))
			case "fee":
				method = methods.MethodFeeHistory
				params = []any{uint64(1), "latest", []float64{}}
				node.Return(method, json.RawMessage(`{"oldestBlock":"0x1","baseFeePerGas":["0xa","0xa"],"gasUsedRatio":[0.5],"reward":[[]]}`))
				node.Handle(methods.MethodGetBlockByHash, dependency(header))
			case "logs":
				method = methods.MethodGetLogs
				params = []any{map[string]any{"fromBlock": "0x1", "toBlock": "0x1"}}
				node.Handle(methods.MethodGetBlockByHash, dependency(header))
				node.Handle(method, dependency(json.RawMessage(`[]`)))
			}
			ref := rpc.ReferenceEvidence{Height: 1, Hash: head.Hash().Hex(), Status: rpc.Corroborated}
			if kind == "logs" {
				ref.Tag = "0x1"
				upper := ref
				ref.RangeEnd = &upper
			}
			stage := processingReference{gate: gate, ref: ref}
			a, _ := processingRead(t, node, method, gate, WithReferenceStage(stage))
			limits := declaredReadLimits()
			limits.DependencyResponseLimit = 4096
			capture := sourcecapture.NewControlled(sourcecapture.Config{BudgetBytes: 1 << 20}, true)
			ctx = sourcecapture.WithCapture(ctx, capture)
			limits.EvidenceCapture = capture
			// Exercise the ordinary singleton selection contract with bounded
			// reception; the typed strict entry additionally requires agreement.
			d, err := a.aggregate(ctx, rpc.Request{Method: method, Params: params}, false, limits)
			if err != nil || d.Status != rpc.Selected || len(d.Value) == 0 || deps.Load() == 0 || len(gate.permits) != 0 {
				t.Fatalf("D1 %s dependency failed: status=%s reason=%v bytes=%d err=%v deps=%d held=%d", kind, d.Status, d.Adjudication.Reason, len(d.Value), err, deps.Load(), len(gate.permits))
			}
			capturedDependency := false
			for _, item := range capture.Snapshot().Raw {
				capturedDependency = capturedDependency || item.Stage == "dependency"
			}
			if !capturedDependency {
				t.Fatal("D1 dependency did not retain source evidence")
			}
		})
	}
}

// processingHeaderWire renders a synthetic header with optional absent fork
// fields omitted. Production admission never repairs a provider's null fields.
func processingHeaderWire(t *testing.T, raw json.RawMessage) json.RawMessage {
	t.Helper()
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		t.Fatal(err)
	}
	for key, value := range fields {
		if string(value) == "null" {
			delete(fields, key)
		}
	}
	out, err := json.Marshal(fields)
	if err != nil {
		t.Fatal(err)
	}
	return out
}
