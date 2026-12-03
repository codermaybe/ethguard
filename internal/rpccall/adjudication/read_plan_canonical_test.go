package adjudication

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/codermaybe/ethguard/rpc"
)

type pendingCanonicalResolverSpy struct{ calls int }

func (s *pendingCanonicalResolverSpy) ResolveCanonicalCorroborated(Corroboration, []CanonicalObservation) (Outcome, error) {
	s.calls++
	return Outcome{}, errors.New("pending invoked strict resolution")
}

func TestReadPlanCanonicalPendingExecutionContract(t *testing.T) {
	process := func(context.Context, rpc.Request, json.RawMessage, rpc.AdmissionCaller) (CanonicalResult, error) {
		t.Fatal("execution validation invoked the processor")
		return CanonicalResult{}, nil
	}
	plan := ReadPlan{Method: "pending", Pending: PendingSpec{Mode: PendingObserve}, Canonical: &CanonicalRead{Process: process, Resolver: CanonicalStrict(RuleCompareMethodSpecific)}}
	if err := plan.ValidateExecution(); err != nil {
		t.Fatalf("canonical pending requires no raw normalizer: %v", err)
	}
	for _, name := range []string{"raw-resolver", "missing-processor", "missing-resolver"} {
		t.Run(name, func(t *testing.T) {
			candidate := plan
			canonical := *plan.Canonical
			candidate.Canonical = &canonical
			switch name {
			case "raw-resolver":
				candidate.Resolver = Strict(func(raw json.RawMessage) (string, error) { return string(raw), nil })
			case "missing-processor":
				canonical.Process = nil
			case "missing-resolver":
				canonical.Resolver = nil
			}
			if err := candidate.ValidateExecution(); !errors.Is(err, rpc.ErrInvalidReadPlan) {
				t.Fatalf("mixed/incomplete contract = %v", err)
			}
		})
	}
}

func TestCanonicalPendingSelectsProcessedValueAndEvidenceOnce(t *testing.T) {
	processorCalls := 0
	resolver := &pendingCanonicalResolverSpy{}
	route := CanonicalRead{Process: func(context.Context, rpc.Request, json.RawMessage, rpc.AdmissionCaller) (CanonicalResult, error) {
		processorCalls++
		return CanonicalResult{}, errors.New("pending reprocessed a response")
	}, Resolver: resolver}
	a := canonicalObservation(t, "a", `{"raw":"a"}`, `{"value":1}`)
	b := canonicalObservation(t, "b", `{"raw":"b"}`, `{"value":1}`)
	for _, item := range []*CanonicalObservation{&a, &b} {
		item.observation.Evidence = json.RawMessage(`"unadmitted wire evidence"`)
		result, err := NewCanonicalResult(item.Result().Value(), json.RawMessage(`"proof-`+item.Observation().Source.ID+`"`))
		if err != nil {
			t.Fatal(err)
		}
		item.result = result
	}
	failed, err := NewCanonicalObservation(rpc.Observation{Attempted: true, Source: rpc.SourceRef{ID: "failed"}, Response: rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeStarted, Cause: errors.New("transport failed")}}}, CanonicalResult{})
	if err != nil {
		t.Fatal(err)
	}
	absent, err := NewCanonicalObservation(rpc.Observation{Source: rpc.SourceRef{ID: "absent"}}, CanonicalResult{})
	if err != nil {
		t.Fatal(err)
	}
	for _, ordered := range [][]CanonicalObservation{{a, b}, {b, a}} {
		inputs := []CanonicalObservation{failed, ordered[0], ordered[1], absent}
		observations := make([]rpc.Observation, len(inputs))
		for i, item := range inputs {
			observations[i] = item.Observation()
		}
		// Repeated evaluation must consume the stored result, never re-run processing.
		for range 2 {
			outcome, err := route.ResolvePending(inputs)
			if err != nil {
				t.Fatal(err)
			}
			d := outcome.Decision
			selected := ordered[0].Observation().Source
			if d.Status != rpc.Selected || d.Representative != (rpc.SourceRef{}) || len(d.Support) != 1 || d.Support[0] != selected || len(d.Reject) != 0 {
				t.Fatalf("pending changed source-local selection: %+v", d)
			}
			if d.Adjudication.Basis != 4 || d.Adjudication.Required != 1 || len(outcome.Verdicts) != 4 {
				t.Fatalf("pending lost frozen membership: %+v", outcome)
			}
			if !bytes.Equal(d.Value, ordered[0].Result().Value()) || !bytes.Equal(d.Provenance, ordered[0].Result().Evidence()) {
				t.Fatalf("pending borrowed raw value/evidence: %+v", d)
			}
			if outcome.Verdicts[0].Kind != rpc.VerdictUnusable || outcome.Verdicts[1].Kind != rpc.VerdictSupported || outcome.Verdicts[2].Kind != rpc.VerdictUnassessed || outcome.Verdicts[3].Kind != rpc.VerdictAbsent {
				t.Fatalf("pending assessed later sources or lost failure: %+v", outcome.Verdicts)
			}
			if err := outcome.Validate(observations); err != nil {
				t.Fatal(err)
			}
		}
	}
	if processorCalls != 0 || resolver.calls != 0 {
		t.Fatalf("pending re-entered processing/resolution: %d/%d", processorCalls, resolver.calls)
	}
}

func TestCanonicalPendingNoUsableResultAndNull(t *testing.T) {
	route := CanonicalRead{}
	refusal := errors.New("method admission rejected")
	rejected, err := NewCanonicalObservation(rpc.Observation{Attempted: true, Source: rpc.SourceRef{ID: "bad"}, Response: rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeCompleted}, Answer: rpc.Answer{Kind: rpc.AnswerResult, Result: json.RawMessage(`"raw"`), Interpretation: rpc.Interpretation{State: rpc.InterpretationRejected, Cause: refusal}}}}, CanonicalResult{})
	if err != nil {
		t.Fatal(err)
	}
	for _, inputs := range [][]CanonicalObservation{nil, {rejected}} {
		outcome, err := route.ResolvePending(inputs)
		if !errors.Is(err, rpc.ErrNoValidResponse) || outcome.Decision.Status != rpc.Unknown || outcome.Decision.Adjudication.Basis != len(inputs) || len(outcome.Verdicts) != len(inputs) {
			t.Fatalf("no candidate = %+v, %v", outcome, err)
		}
		if len(inputs) > 0 && !errors.Is(outcome.Verdicts[0].Cause(rejected.Observation().Response), refusal) {
			t.Fatalf("lost admission refusal: %+v", outcome.Verdicts)
		}
	}
	outcome, err := route.ResolvePending([]CanonicalObservation{rejected, canonicalObservation(t, "null", ` null `, `null`)})
	if err != nil || outcome.Decision.Status != rpc.Selected || string(outcome.Decision.Value) != "null" {
		t.Fatalf("legal null = %+v, %v", outcome, err)
	}
}

func TestCanonicalPendingRejectsBrokenPairingAfterUsableSource(t *testing.T) {
	first := canonicalObservation(t, "a", `"raw"`, `"canonical"`)
	broken := canonicalObservation(t, "b", `"raw"`, `"canonical"`)
	broken.result = CanonicalResult{}
	outcome, err := (CanonicalRead{}).ResolvePending([]CanonicalObservation{first, broken})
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
