package adjudication

import (
	"bytes"
	"encoding/json"
	"errors"
	"testing"

	"github.com/codermaybe/ethguard/rpc"
)

func TestCandidateTableInternsOnlyBodiesAndKeepsProvenance(t *testing.T) {
	var table CandidateTable
	makeObservation := func(id, evidence string) CanonicalObservation {
		t.Helper()
		raw := json.RawMessage(`{ "v":1, "vendor":"` + id + `" }`)
		result, err := NewCanonicalResult(json.RawMessage(`{"v":1}`), json.RawMessage(evidence))
		if err != nil {
			t.Fatal(err)
		}
		original := rpc.Observation{Attempted: true, Source: rpc.SourceRef{ID: id}, Response: rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeCompleted}, Answer: rpc.Answer{Kind: rpc.AnswerResult, Result: raw}}}
		paired, err := NewCanonicalObservation(original, result)
		if err == nil {
			paired, err = table.Retain(paired)
		}
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Contains(original.Response.Answer.Result, []byte("vendor")) {
			t.Fatal("Retain mutated the caller's capture")
		}
		if string(paired.Result().Value()) != `{"v":1}` || paired.Summary().Answer.Kind != rpc.AnswerResult {
			t.Fatal("compact observation retained raw body/evidence")
		}
		return paired
	}
	first := makeObservation("a", `"from-a"`)
	second := makeObservation("b", `"from-b"`)
	if first.result.body != second.result.body || len(table.bodies) != 1 {
		t.Fatal("identical candidate bodies were retained separately")
	}
	if string(first.Result().Evidence()) != `"from-a"` || string(second.Result().Evidence()) != `"from-b"` {
		t.Fatal("interning merged provenance")
	}
	exposed := first.Result().Value()
	exposed[0] = '['
	evidence := first.Result().Evidence()
	evidence[0] = '['
	outcome, err := CanonicalStrict("test").ResolveCanonicalCorroborated(Corroboration{Floor: 2}, []CanonicalObservation{first, second})
	if err != nil || outcome.Decision.Representative.ID != "a" || string(outcome.Decision.Provenance) != `"from-a"` {
		t.Fatalf("representative provenance: %+v %v", outcome.Decision, err)
	}
	outcome.Decision.Value[0] = '['
	outcome.Decision.Provenance[0] = '['
	if string(first.Result().Value()) != `{"v":1}` || string(first.Result().Evidence()) != `"from-a"` {
		t.Fatal("mutable delivery reached saved candidate")
	}
}

func TestCandidateTableDigestCollisionDoesNotMergeVotes(t *testing.T) {
	var table CandidateTable
	a := canonicalObservation(t, "a", `"a"`, `"a"`)
	b := canonicalObservation(t, "b", `"b"`, `"b"`)
	// Force a same-length digest collision; exact equality remains authoritative.
	b.result.body.digest = a.result.body.digest
	var err error
	a, err = table.Retain(a)
	if err != nil {
		t.Fatal(err)
	}
	b, err = table.Retain(b)
	if err != nil {
		t.Fatal(err)
	}
	if a.result.body == b.result.body || len(table.bodies) != 1 {
		t.Fatal("collision bucket lost distinct candidate bodies")
	}
	outcome, err := CanonicalStrict("test").ResolveCanonicalCorroborated(Corroboration{Floor: 2}, []CanonicalObservation{a, b})
	if !errors.Is(err, rpc.ErrConflict) || len(outcome.Decision.Support) != 1 || len(outcome.Decision.Reject) != 1 {
		t.Fatalf("collision merged votes: %+v %v", outcome.Decision, err)
	}
}

func TestCanonicalEvaluateIsPureAndDoesNotMaterializeDelivery(t *testing.T) {
	var table CandidateTable
	var observations []CanonicalObservation
	for _, id := range []string{"a", "b", "c"} {
		item := canonicalObservation(t, id, `{"raw":1}`, `{"core":1}`)
		compact, err := table.Retain(item)
		if err != nil {
			t.Fatal(err)
		}
		observations = append(observations, compact)
	}
	body := observations[0].result.body
	resolver := CanonicalStrict("test")
	evaluator := resolver.(CanonicalEvaluator)
	for range 4 {
		decision, err := evaluator.EvaluateCanonical(Corroboration{Floor: 2}, observations)
		if err != nil || decision.Status != rpc.Corroborated || len(decision.Support) != 3 || decision.Value != nil || decision.Provenance != nil {
			t.Fatalf("Evaluate materialized or changed result: %+v %v", decision, err)
		}
		decision.Support[0].ID = "changed"
		if observations[0].Summary().Source.ID != "a" || observations[0].result.body != body || len(table.bodies) != 1 {
			t.Fatal("Evaluate changed saved state")
		}
	}
	outcome, err := resolver.ResolveCanonicalCorroborated(Corroboration{Floor: 2}, observations)
	if err != nil || string(outcome.Decision.Value) != `{"core":1}` || &outcome.Decision.Value[0] == &body.value[0] {
		t.Fatalf("final delivery did not get independent ownership: %v", err)
	}
}

func TestCompactFailedObservationPreservesItsRefusal(t *testing.T) {
	cause := rpc.ErrMalformedResponse
	failed := rpc.Observation{Attempted: true, Source: rpc.SourceRef{ID: "bad"}, Response: rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeCompleted, HTTPStatus: 200}, Answer: rpc.Answer{Kind: rpc.AnswerResult, Result: json.RawMessage(`"rejected"`), Interpretation: rpc.Interpretation{State: rpc.InterpretationRejected, Cause: cause}}}}
	bound, err := NewCanonicalObservation(failed, CanonicalResult{})
	if err != nil {
		t.Fatal(err)
	}
	outcome, err := CanonicalStrict("test").ResolveCanonicalCorroborated(Corroboration{Floor: 2}, []CanonicalObservation{canonicalObservation(t, "a", `1`, `1`), bound, canonicalObservation(t, "b", `1`, `1`)})
	if err != nil || len(outcome.Decision.SourceFaults) != 1 || !errors.Is(outcome.Decision.SourceFaults[0].Err, cause) {
		t.Fatalf("released body lost refusal: %+v %v", outcome.Decision, err)
	}
}
