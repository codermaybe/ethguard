package read

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/codermaybe/ethguard/internal/rpccall/methods"
	"github.com/codermaybe/ethguard/internal/rpccall/sourcecapture"
	"github.com/codermaybe/ethguard/rpc"
	"github.com/codermaybe/ethguard/rpctest"
)

func TestMalformedCandidateCannotStartReferenceDependencies(t *testing.T) {
	for _, method := range []string{methods.MethodGetTransactionByHash, methods.MethodGetTransactionReceipt} {
		t.Run(method, func(t *testing.T) {
			nodes, p := probeNodes(t, "0x1", 2)
			for _, node := range nodes {
				// The apparent inclusion would trigger a header lookup if
				// binding ran before required fields and signatures were checked.
				node.ReturnRaw(method, json.RawMessage(`{"blockHash":"0x1111111111111111111111111111111111111111111111111111111111111111","blockNumber":"0x1"}`))
			}
			_, hash := frozenAdmissionBlock(t, "valid")
			stage := &scriptedStage{ref: rpc.ReferenceEvidence{Hash: hash.Hex(), Height: 1, Status: rpc.Corroborated}}
			plan := planFor(t, method)
			agg := New(p, mustMajorityRule(t), WithReferenceStage(stage))
			decision, err := agg.ExecutePlan(context.Background(), rpc.Request{Method: method, Params: []any{hash.Hex()}}, plan, false, receiveLimitsForTests())
			if !errors.Is(err, rpc.ErrNoValidResponse) || len(decision.Value) != 0 || len(decision.SourceFaults) != len(nodes) {
				t.Fatalf("malformed candidate attribution: %+v err=%v", decision, err)
			}
			for _, fault := range decision.SourceFaults {
				if !errors.Is(fault.Err, rpc.ErrMalformedResponse) {
					t.Fatalf("malformed source cause was lost: %+v", fault)
				}
			}
			for _, node := range nodes {
				for _, call := range node.Calls() {
					if call.Method == "eth_getBlockByNumber" || call.Method == "eth_getBlockByHash" {
						t.Fatalf("malformed candidate triggered dependency %s", call.Method)
					}
				}
			}
		})
	}
}

// With D=1 an active binding owns processing until it exits. Cancellation must
// release that dependency and join it before the incomplete result is returned.
func TestSerialBindingCallerCancellationJoinsDependency(t *testing.T) {
	const method = methods.MethodGetTransactionReceipt
	nodes, p := probeNodes(t, "0x1", 3)
	_, hash := frozenAdmissionBlock(t, "valid")
	capture := sourcecapture.New(sourcecapture.Config{BudgetBytes: 1 << 20})
	ctx, cancel := context.WithCancel(sourcecapture.WithCapture(t.Context(), capture))
	defer cancel()
	var started, exited atomic.Int32
	for _, node := range nodes {
		node.ReturnRaw(method, json.RawMessage(`null`))
		node.Handle("eth_getBlockByNumber", func(call rpctest.Call) (any, error) {
			started.Add(1)
			defer exited.Add(1)
			cancel()
			<-call.Context.Done()
			return nil, call.Context.Err()
		})
	}
	stage := &scriptedStage{ref: rpc.ReferenceEvidence{Hash: hash.Hex(), Height: 1, Status: rpc.Corroborated}}
	plan := planFor(t, method)
	agg := New(p, mustMajorityRule(t), WithReferenceStage(stage))
	decision, err := agg.ExecutePlan(ctx, rpc.Request{Method: method, Params: []any{hash.Hex()}}, plan, false, receiveLimitsForTests())
	if err == nil || ctx.Err() == nil || len(decision.Value) != 0 || len(decision.Support) != 0 {
		t.Fatalf("incomplete binding published a candidate: %+v err=%v ctx=%v", decision, err, ctx.Err())
	}
	// The client joins its dependency call; the server independently observes
	// its canceled request. Closing nodes joins their handlers before checking.
	for _, node := range nodes {
		node.Close()
	}
	if started.Load() != 1 || exited.Load() != 1 {
		t.Fatalf("dependency work did not exit once: %d/%d", started.Load(), exited.Load())
	}
	stages := make(map[string]bool)
	for _, raw := range capture.Snapshot().Raw {
		if raw.Error == rpc.ErrDecisionComplete.Error() {
			t.Fatalf("caller cancellation became early completion: %+v", raw)
		}
		if strings.Contains(raw.Error, context.Canceled.Error()) {
			stages[raw.Stage] = true
		}
	}
	if !stages["dependency"] || !stages["admission"] {
		t.Fatalf("missing dependency/admission cancellation: %v", stages)
	}
}
