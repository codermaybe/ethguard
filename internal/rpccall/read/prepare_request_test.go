package read

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/internal/rpccall/methods"
	"github.com/codermaybe/ethguard/rpc"
)

type mutateInputStage struct {
	scriptedStage
	mutate func()
}

func (s *mutateInputStage) Establish(ctx context.Context, invocation adjudication.Invocation, request rpc.ReferenceRequest, limits ReceiveLimits) (*rpc.ReferenceEvidence, error) {
	s.mutate()
	return s.scriptedStage.Establish(ctx, invocation, request, limits)
}

type changingSimulationInput struct{ calls int }

func (v *changingSimulationInput) MarshalJSON() ([]byte, error) {
	v.calls++
	if v.calls > 1 {
		return []byte(`{"blockStateCalls":null}`), nil
	}
	return []byte(`{"blockStateCalls":[],"vendor":{"n":9007199254740993}}`), nil
}

type changingSimulationReference struct{ calls int }

func (v *changingSimulationReference) MarshalJSON() ([]byte, error) {
	v.calls++
	if v.calls > 1 {
		return []byte(`"pending"`), nil
	}
	return []byte(`"latest"`), nil
}

func TestSimulatePreparationFreezesUserInputBeforeReference(t *testing.T) {
	for _, kind := range []string{"map", "raw", "custom-marshaler"} {
		t.Run(kind, func(t *testing.T) {
			nodes, p := probeNodes(t, "0x1", 2)
			for _, node := range nodes {
				node.ReturnRaw(methods.MethodSimulateV1, json.RawMessage(`[]`))
			}
			plan := planFor(t, methods.MethodSimulateV1)
			original := json.RawMessage(`{"blockStateCalls":[],"vendor":{"n":9007199254740993}}`)
			object := map[string]any{"blockStateCalls": []any{}, "vendor": map[string]any{"n": json.Number("9007199254740993")}}
			custom := &changingSimulationInput{}
			customBase := &changingSimulationReference{}
			var payload any
			var base any = "latest"
			var mutate func()
			switch kind {
			case "map":
				payload = object
				mutate = func() { object["blockStateCalls"] = nil; object["vendor"] = false }
			case "raw":
				payload = original
				mutate = func() {
					for i := range original {
						original[i] = ' '
					}
				}
			default:
				payload = custom
				base = customBase
				mutate = func() {}
			}
			pin := "0x" + strings.Repeat("ab", 32)
			stage := &mutateInputStage{scriptedStage: scriptedStage{ref: rpc.ReferenceEvidence{Hash: pin, Height: 16, Status: rpc.Corroborated}}, mutate: mutate}
			agg := New(p, mustMajorityRule(t), WithPlans(map[string]adjudication.ReadPlan{methods.MethodSimulateV1: plan}), WithReferenceStage(stage))
			decision, err := agg.Aggregate(context.Background(), rpc.Request{Method: methods.MethodSimulateV1, Params: []any{payload, base}}, TestReceiveLimits())
			if err != nil || decision.Status != rpc.Corroborated || decision.Prepared == nil {
				t.Fatalf("decision=%+v err=%v", decision, err)
			}
			if kind == "custom-marshaler" && custom.calls != 1 {
				t.Fatalf("user marshaler ran %d times", custom.calls)
			}
			if kind == "custom-marshaler" && customBase.calls != 1 {
				t.Fatalf("base marshaler ran %d times", customBase.calls)
			}
			if len(stage.rounds) != 1 {
				t.Fatalf("reference count=%d", len(stage.rounds))
			}
			var prepared []json.RawMessage
			if err := json.Unmarshal(decision.Prepared.Params, &prepared); err != nil {
				t.Fatal(err)
			}
			if len(prepared) != 2 || string(prepared[0]) != `{"blockStateCalls":[],"vendor":{"n":9007199254740993}}` || string(prepared[1]) != `{"blockHash":"`+pin+`"}` {
				t.Fatalf("input drift: %s", decision.Prepared.Params)
			}
			for _, node := range nodes {
				count := 0
				for _, call := range node.Calls() {
					if call.Method != methods.MethodSimulateV1 {
						continue
					}
					count++
					if len(call.Params) != 2 || string(call.Params[0]) != string(prepared[0]) || string(call.Params[1]) != string(prepared[1]) {
						t.Fatalf("wire/prepared drift: %s / %s", call.Params, decision.Prepared.Params)
					}
				}
				if count != 1 {
					t.Fatalf("business count=%d", count)
				}
			}
		})
	}
}

func TestValidationCannotChangeTheAllowedMethod(t *testing.T) {
	nodes, p := probeNodes(t, "0x1", 2)
	plan, err := methods.CompilePlan(probeSpec())
	if err != nil {
		t.Fatal(err)
	}
	plan.ValidateRequest = func(_ context.Context, view adjudication.RequestView) error {
		req := view.Request()
		_ = req
		req.Method = "eth_sendRawTransaction"
		return nil
	}
	stage := &scriptedStage{ref: rpc.ReferenceEvidence{Hash: "0xabc", Status: rpc.Corroborated}}
	agg := New(p, mustMajorityRule(t), WithPlans(map[string]adjudication.ReadPlan{probeMethod: plan}), WithReferenceStage(stage))
	decision, err := agg.Aggregate(context.Background(), rpc.Request{Method: probeMethod, Params: []any{"0x1", "latest"}}, TestReceiveLimits())
	if err != nil || decision.Prepared == nil || decision.Prepared.Method != probeMethod {
		t.Fatalf("validation changed method: %+v %v", decision, err)
	}
	for _, node := range nodes {
		for _, call := range node.Calls() {
			if call.Method == "eth_sendRawTransaction" {
				t.Fatal("validator substituted method")
			}
		}
	}
}

func TestRequestFactsOnlyRepeatAfterRewrite(t *testing.T) {
	for _, tc := range []struct {
		name, tag, hash string
		checks          int
	}{
		{"unchanged", "pending", "", 1},
		{"rewritten", "latest", "0x" + strings.Repeat("ab", 32), 2},
		{"empty pin", "latest", "", 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			plan := planFor(t, methods.MethodGetBalance)
			var checks int
			plan.RequestFacts = func(req rpc.Request) (adjudication.WorkloadFacts, error) {
				checks++
				if _, ok := req.Params[1].(map[string]any); ok {
					return adjudication.WorkloadFacts{Dependencies: 1}, nil
				}
				return adjudication.WorkloadFacts{}, nil
			}
			a, nodes, stage := ownedRequestFleet(t, plan, newReadProcessingGate(), `"0x1"`)
			stage.ref.Hash = tc.hash
			limits := declaredReadLimits()
			limits.Request.MaxDependencies = 0
			req := rpc.Request{Method: plan.Method, Params: []any{"0x" + strings.Repeat("01", 20), tc.tag}}
			d, err := a.Aggregate(t.Context(), req, limits)
			if checks != tc.checks {
				t.Fatalf("request facts checked %d times, want %d (err %v)", checks, tc.checks, err)
			}
			if tc.tag == "pending" {
				if err != nil || string(d.Value) != `"0x1"` {
					t.Fatalf("unchanged read = %s, %v", d.Value, err)
				}
				return
			}
			if !errors.Is(err, rpc.ErrMemoryBudget) || d.Value != nil {
				t.Fatalf("rewritten request escaped dependency cap: %+v, %v", d, err)
			}
			for _, node := range nodes {
				if len(node.Calls()) > 0 {
					t.Fatal("business I/O occurred after exceeding the dependency cap")
				}
			}
		})
	}
}
