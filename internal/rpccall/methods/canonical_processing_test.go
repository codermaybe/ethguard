package methods

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/codermaybe/ethguard/internal/jsonsafe"
	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/rpc"
)

func processingSpec(method string, mutate func(*MethodSpec)) MethodSpec {
	spec := MethodSpec{Method: method}
	if mutate != nil {
		mutate(&spec)
	}
	return spec
}

func TestCompilePlanDoesNotRequireOfflineNormalize(t *testing.T) {
	spec := MethodSpec{Method: "canonical", Engine: adjudication.NewCanonicalEngine(func(context.Context, rpc.Request, jsonsafe.Value, rpc.AdmissionCaller) (adjudication.CanonicalResult, error) {
		t.Fatal("compile invoked processor")
		return adjudication.CanonicalResult{}, nil
	}, adjudication.RuleCompareObject)}
	if _, err := CompilePlan(spec); err != nil {
		t.Fatal(err)
	}
}

func TestCompilePlanCanonicalContractHasIndependentNormalize(t *testing.T) {
	calls, normalizeCalls := 0, 0
	spec := processingSpec("test_processor_valid", func(s *MethodSpec) {
		s.Pending = PendingSpec{Mode: PendingObserve, Pos: 0}
		s.Normalize = func(raw json.RawMessage) (string, error) {
			normalizeCalls++
			return string(raw), nil
		}
		s.Engine = adjudication.NewCanonicalEngine(func(_ context.Context, _ rpc.Request, view jsonsafe.Value, _ rpc.AdmissionCaller) (adjudication.CanonicalResult, error) {
			calls++
			return adjudication.NewCanonicalResult(view.Raw(), nil)
		}, adjudication.RuleCompareMethodSpecific)
	})
	plan, err := CompilePlan(spec)
	if err != nil {
		t.Fatal(err)
	}
	if plan.Engine == nil {
		t.Fatalf("absent execution: %+v", plan)
	}
	raw := json.RawMessage(`"probe"`)
	if key, err := plan.Normalize(raw); err != nil || key != string(raw) || calls != 0 {
		t.Fatalf("standalone normalization = %q, %v; processing calls %d", key, err, calls)
	}
	view, err := jsonsafe.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	obs := rpc.Observation{Attempted: true, Source: rpc.SourceRef{ID: "a"}, Response: rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeCompleted}, Answer: rpc.Answer{Kind: rpc.AnswerResult, Result: raw}}}
	slot := plan.Engine.Process(context.Background(), rpc.Request{Method: plan.Method}, obs, view, nil)
	if slot.Value == nil {
		t.Fatalf("processing failed: %+v", slot.Source)
	}
	outcome, err := adjudication.Resolve(plan.Engine, &adjudication.Corroboration{Floor: 1}, false, []adjudication.SlotObservation{slot})
	if err != nil || string(outcome.Decision.Value) != string(raw) || calls != 1 {
		t.Fatalf("canonical resolution = %+v, %v; calls=%d", outcome, err, calls)
	}
	pending, err := adjudication.Resolve(plan.Engine, &adjudication.Corroboration{}, true, []adjudication.SlotObservation{slot})
	if err != nil || pending.Decision.Status != rpc.Selected || plan.Pending != spec.Pending || calls != 1 || normalizeCalls != 1 {
		t.Fatalf("pending lost its declaration or repeated processing: %+v, %v; process=%d normalize=%d", pending, err, calls, normalizeCalls)
	}
}

func TestRegisteredSpecsOwnCompleteEngines(t *testing.T) {
	for _, spec := range Specs() {
		if spec.Engine == nil {
			t.Fatalf("%s missing engine", spec.Method)
		}
		owned := &assignedEngine{ReadEngine: spec.Engine}
		spec.Engine = owned
		plan, err := CompilePlan(spec)
		if err != nil {
			t.Fatal(err)
		}
		if plan.Engine != owned {
			t.Fatalf("%s compiler replaced the method engine", spec.Method)
		}
	}
}

type assignedEngine struct{ adjudication.ReadEngine }
