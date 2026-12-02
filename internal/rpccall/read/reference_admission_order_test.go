package read

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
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
			agg := New(p, mustMajorityRule(t), WithReferenceStage(stage), WithPlans(map[string]adjudication.ReadPlan{method: planFor(t, method)}))
			decision, err := agg.Aggregate(context.Background(), rpc.Request{Method: method, Params: []any{hash.Hex()}})
			if !errors.Is(err, rpc.ErrMalformedResponse) || len(decision.Value) != 0 {
				t.Fatalf("malformed candidate accepted: %+v err=%v", decision, err)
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

func TestCanceledMinorityBindingRecordsDecisionCompletion(t *testing.T) {
	const method = methods.MethodGetTransactionReceipt
	nodes, p := probeNodes(t, "0x1", 3)
	header, hash := frozenAdmissionBlock(t, "valid")
	entered := make(chan struct{})
	var once sync.Once
	for i, node := range nodes {
		node.ReturnRaw(method, json.RawMessage(`null`))
		node.Handle("eth_getBlockByNumber", func(call rpctest.Call) (any, error) {
			if i == 0 {
				once.Do(func() { close(entered) })
				<-call.Context.Done()
				return nil, call.Context.Err()
			}
			select {
			case <-entered:
				return header, nil
			case <-call.Context.Done():
				return nil, call.Context.Err()
			}
		})
	}
	stage := &scriptedStage{ref: rpc.ReferenceEvidence{Hash: hash.Hex(), Height: 1, Status: rpc.Corroborated}}
	agg := New(p, mustMajorityRule(t), WithReferenceStage(stage), WithPlans(map[string]adjudication.ReadPlan{method: planFor(t, method)}))
	capture := sourcecapture.NewCollector(sourcecapture.Config{BudgetBytes: 1 << 20})
	ctx, cancel := context.WithTimeout(sourcecapture.WithCollector(t.Context(), capture), 2*time.Second)
	defer cancel()
	decision, err := agg.Aggregate(ctx, rpc.Request{Method: method, Params: []any{hash.Hex()}})
	if err != nil || decision.Status != rpc.Corroborated || ctx.Err() != nil || len(decision.SourceFaults) != 0 {
		t.Fatalf("locally canceled minority changed decision: %+v err=%v ctx=%v", decision, err, ctx.Err())
	}
	stages := make(map[string]bool)
	for _, raw := range capture.Snapshot().Raw {
		if strings.Contains(raw.Error, context.Canceled.Error()) {
			t.Fatalf("normal completion looked like caller cancellation: %+v", raw)
		}
		if raw.Error == rpc.ErrDecisionComplete.Error() {
			stages[raw.Stage] = true
		}
	}
	if !stages["dependency"] || !stages["admission"] {
		t.Fatalf("missing local completion explanation in capture: %v", stages)
	}
}
