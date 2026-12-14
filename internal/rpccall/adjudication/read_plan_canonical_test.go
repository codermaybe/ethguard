package adjudication

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/codermaybe/ethguard/internal/jsonsafe"
	"github.com/codermaybe/ethguard/rpc"
)

func TestReadPlanCanonicalPendingExecutionContract(t *testing.T) {
	process := func(context.Context, rpc.Request, jsonsafe.Value, rpc.AdmissionCaller) (CanonicalResult, error) {
		t.Fatal("execution validation invoked the processor")
		return CanonicalResult{}, nil
	}
	plan := ReadPlan{Method: "pending", Pending: PendingSpec{Mode: PendingObserve}, Engine: NewCanonicalEngine(process, RuleCompareMethodSpecific)}
	if err := plan.ValidateExecution(); err != nil {
		t.Fatalf("canonical pending requires no raw normalizer: %v", err)
	}
	candidate := plan
	candidate.Engine = nil
	if err := candidate.ValidateExecution(); !errors.Is(err, rpc.ErrInvalidReadPlan) {
		t.Fatalf("missing engine = %v", err)
	}
}

func TestCanonicalPendingSelectsProcessedValueAndEvidenceOnce(t *testing.T) {
	a := canonicalObservation(t, "a", `{"raw":"a"}`, `{"value":1}`)
	b := canonicalObservation(t, "b", `{"raw":"b"}`, `{"value":1}`)
	for _, item := range []*SlotObservation{&a, &b} {
		result, err := NewCanonicalResult(canonicalSlotValue(*item).Value(), json.RawMessage(`"proof-`+item.Source.Source.ID+`"`))
		if err != nil {
			t.Fatal(err)
		}
		item.Value = canonicalSlot{result: result}
	}
	failed, err := NewCanonicalSlot(rpc.Observation{Attempted: true, Source: rpc.SourceRef{ID: "failed"}, Response: rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeStarted, Cause: errors.New("transport failed")}}}, CanonicalResult{})
	if err != nil {
		t.Fatal(err)
	}
	absent, err := NewCanonicalSlot(rpc.Observation{Source: rpc.SourceRef{ID: "absent"}}, CanonicalResult{})
	if err != nil {
		t.Fatal(err)
	}
	for _, ordered := range [][]SlotObservation{{a, b}, {b, a}} {
		inputs := []SlotObservation{failed, ordered[0], ordered[1], absent}
		observations := make([]rpc.SourceSummary, len(inputs))
		for i, item := range inputs {
			observations[i] = item.Source
		}
		// Repeated evaluation must consume the stored result, never re-run processing.
		for range 2 {
			outcome, err := resolveLocalCanonical(Corroboration{}, true, inputs)
			if err != nil {
				t.Fatal(err)
			}
			d := outcome.Decision
			selected := ordered[0].Source.Source
			if d.Status != rpc.Selected || d.Representative != (rpc.SourceRef{}) || len(d.Support) != 1 || d.Support[0] != selected || len(d.Reject) != 0 {
				t.Fatalf("pending changed source-local selection: %+v", d)
			}
			if d.Adjudication.Basis != 4 || d.Adjudication.Required != 1 || len(outcome.Verdicts) != 4 {
				t.Fatalf("pending lost frozen membership: %+v", outcome)
			}
			if !bytes.Equal(d.Value, canonicalSlotValue(ordered[0]).Value()) || !bytes.Equal(d.Provenance, canonicalSlotValue(ordered[0]).Evidence()) {
				t.Fatalf("pending borrowed raw value/evidence: %+v", d)
			}
			if outcome.Verdicts[0].Kind != rpc.VerdictUnusable || outcome.Verdicts[1].Kind != rpc.VerdictSupported || outcome.Verdicts[2].Kind != rpc.VerdictUnassessed || outcome.Verdicts[3].Kind != rpc.VerdictAbsent {
				t.Fatalf("pending assessed later sources or lost failure: %+v", outcome.Verdicts)
			}
			if err := outcome.ValidateSources(observations); err != nil {
				t.Fatal(err)
			}
		}
	}
}

func TestCanonicalPendingNoUsableResultAndNull(t *testing.T) {
	refusal := errors.New("method admission rejected")
	rejected, err := NewCanonicalSlot(rpc.Observation{Attempted: true, Source: rpc.SourceRef{ID: "bad"}, Response: rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeCompleted}, Answer: rpc.Answer{Kind: rpc.AnswerResult, Result: json.RawMessage(`"raw"`), Interpretation: rpc.Interpretation{State: rpc.InterpretationRejected, Cause: refusal}}}}, CanonicalResult{})
	if err != nil {
		t.Fatal(err)
	}
	for _, inputs := range [][]SlotObservation{nil, {rejected}} {
		outcome, err := resolveLocalCanonical(Corroboration{}, true, inputs)
		if !errors.Is(err, rpc.ErrNoValidResponse) || outcome.Decision.Status != rpc.Unknown || outcome.Decision.Adjudication.Basis != len(inputs) || len(outcome.Verdicts) != len(inputs) {
			t.Fatalf("no candidate = %+v, %v", outcome, err)
		}
		if len(inputs) > 0 && !errors.Is(SourceCause(rejected.Source, false), refusal) {
			t.Fatalf("lost admission refusal: %+v", outcome.Verdicts)
		}
	}
	outcome, err := resolveLocalCanonical(Corroboration{}, true, []SlotObservation{rejected, canonicalObservation(t, "null", ` null `, `null`)})
	if err != nil || outcome.Decision.Status != rpc.Selected || string(outcome.Decision.Value) != "null" {
		t.Fatalf("legal null = %+v, %v", outcome, err)
	}
}

func TestCanonicalPendingRejectsBrokenPairingAfterUsableSource(t *testing.T) {
	first := canonicalObservation(t, "a", `"raw"`, `"canonical"`)
	broken := canonicalObservation(t, "b", `"raw"`, `"canonical"`)
	broken.Value = nil
	outcome, err := resolveLocalCanonical(Corroboration{}, true, []SlotObservation{first, broken})
	if !errors.Is(err, rpc.ErrInvalidCanonicalResult) || outcome.Decision.Status != rpc.Unknown || outcome.Decision.Adjudication.Reason != rpc.ReasonInternalFailure {
		t.Fatalf("pairing defect = %+v, %v", outcome, err)
	}
	if len(outcome.Decision.Support) != 0 || len(outcome.Decision.Reject) != 0 || len(outcome.Decision.SourceFaults) != 0 {
		t.Fatalf("internal defect blamed a provider: %+v", outcome.Decision)
	}
	for _, verdict := range outcome.Verdicts {
		if verdict.Method.State != rpc.InterpretationUnassessed || verdict.Kind != rpc.VerdictUnassessed {
			t.Fatalf("pairing defect assessed provider bytes: %+v", verdict)
		}
	}
}
