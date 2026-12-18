package methods

import (
	"encoding/json"
	"testing"

	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/rpc"
)

// The eth_feeHistory plan seam. The registered plan is the only assembly: its
// canonical resolver owns the full outcome capability, and the tests below
// verify the plan's behavior directly.
func feeHistoryPlan(t *testing.T) adjudication.ReadPlan {
	t.Helper()
	return registeredPlan(t, MethodFeeHistory)
}

func feeHistoryObservations() []rpc.Observation {
	payload := feeHistory("0x1", "0.5", "0x3")
	return []rpc.Observation{
		{Attempted: true, Source: rpc.SourceRef{Name: "a", ID: "a"}, Response: rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeCompleted}, Answer: rpc.Answer{Kind: rpc.AnswerResult, Result: json.RawMessage(payload)}}},
		{Attempted: true, Source: rpc.SourceRef{Name: "b", ID: "b"}, Response: rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeCompleted}, Answer: rpc.Answer{Kind: rpc.AnswerResult, Result: json.RawMessage(payload)}}},
	}
}

// The plan carries only canonical processing. Every outcome keeps all source
// slots and repeated resolution consumes the already processed values.
func TestFeeHistoryPlanPathOwnsTheFullOutcome(t *testing.T) {
	plan := feeHistoryPlan(t)
	if plan.Engine == nil {
		t.Fatal("feeHistory has no engine")
	}
	req := rpc.Request{Method: MethodFeeHistory, Params: []any{uint64(1), "latest", []float64{50}}}
	obs := feeHistoryObservations()
	for range 2 {
		outcome, err := adjudication.ResolveObservations(t.Context(), plan.Engine, &adjudication.Corroboration{Mode: rpc.CorroborationMajority, Floor: 2}, false, req, obs)
		if err != nil || outcome.Decision.Status != rpc.Corroborated || len(outcome.Decision.Support) != 2 || len(outcome.Verdicts) != 2 {
			t.Fatalf("canonical outcome=%+v error=%v", outcome, err)
		}
		if err := outcome.Validate(obs); err != nil {
			t.Fatal(err)
		}
	}
	pending, err := adjudication.ResolveObservations(t.Context(), plan.Engine, nil, true, req, obs)
	if err != nil || pending.Decision.Status != rpc.Selected || len(pending.Decision.Support) != 1 || len(pending.Verdicts) != 2 {
		t.Fatalf("pending outcome=%+v error=%v", pending, err)
	}
}

func TestFeeHistoryPlanResolvesAgreement(t *testing.T) {
	req := rpc.Request{Method: MethodFeeHistory, Params: []any{uint64(1), "latest", []float64{50}}}
	outcome, err := resolveCanonical(t, req, adjudication.Corroboration{Mode: rpc.CorroborationMajority, Floor: 2}, feeHistoryObservations())
	if err != nil || outcome.Decision.Status != rpc.Corroborated || len(outcome.Decision.Support) != 2 || len(outcome.Verdicts) != 2 {
		t.Fatalf("canonical agreement=%+v error=%v", outcome, err)
	}
}
