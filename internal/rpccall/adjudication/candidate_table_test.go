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
	makeObservation := func(id, evidence string) SlotObservation {
		t.Helper()
		raw := json.RawMessage(`{ "v":1, "vendor":"` + id + `" }`)
		result, err := NewCanonicalResult(json.RawMessage(`{"v":1}`), json.RawMessage(evidence))
		if err != nil {
			t.Fatal(err)
		}
		original := rpc.Observation{Attempted: true, Source: rpc.SourceRef{ID: id}, Response: rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeCompleted}, Answer: rpc.Answer{Kind: rpc.AnswerResult, Result: raw}}}
		paired, err := NewCanonicalSlot(original, result)
		if err == nil {
			paired, err = table.Retain(paired)
		}
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Contains(original.Response.Answer.Result, []byte("vendor")) {
			t.Fatal("Retain mutated the caller's capture")
		}
		if string(canonicalSlotValue(paired).Value()) != `{"v":1}` || paired.Source.Answer.Kind != rpc.AnswerResult {
			t.Fatal("compact observation retained raw body/evidence")
		}
		return paired
	}
	first := makeObservation("a", `"from-a"`)
	second := makeObservation("b", `"from-b"`)
	if canonicalSlotValue(first).body != canonicalSlotValue(second).body || len(table.bodies) != 1 {
		t.Fatal("identical candidate bodies were retained separately")
	}
	if string(canonicalSlotValue(first).Evidence()) != `"from-a"` || string(canonicalSlotValue(second).Evidence()) != `"from-b"` {
		t.Fatal("interning merged provenance")
	}
	exposed := canonicalSlotValue(first).Value()
	exposed[0] = '['
	evidence := canonicalSlotValue(first).Evidence()
	evidence[0] = '['
	outcome, err := Resolve(NewCanonicalEngine(nil, "test"), &Corroboration{Floor: 2}, false, []SlotObservation{first, second})
	if err != nil || outcome.Decision.Representative.ID != "a" || string(outcome.Decision.Provenance) != `"from-a"` {
		t.Fatalf("representative provenance: %+v %v", outcome.Decision, err)
	}
	outcome.Decision.Value[0] = '['
	outcome.Decision.Provenance[0] = '['
	if string(canonicalSlotValue(first).Value()) != `{"v":1}` || string(canonicalSlotValue(first).Evidence()) != `"from-a"` {
		t.Fatal("mutable delivery reached saved candidate")
	}
}

func TestCandidateTableDigestCollisionDoesNotMergeVotes(t *testing.T) {
	var table CandidateTable
	a := canonicalObservation(t, "a", `"a"`, `"a"`)
	b := canonicalObservation(t, "b", `"b"`, `"b"`)
	// Force a same-length digest collision; exact equality remains authoritative.
	canonicalSlotValue(b).body.digest = canonicalSlotValue(a).body.digest
	var err error
	a, err = table.Retain(a)
	if err != nil {
		t.Fatal(err)
	}
	b, err = table.Retain(b)
	if err != nil {
		t.Fatal(err)
	}
	if canonicalSlotValue(a).body == canonicalSlotValue(b).body || len(table.bodies) != 1 {
		t.Fatal("collision bucket lost distinct candidate bodies")
	}
	outcome, err := Resolve(NewCanonicalEngine(nil, "test"), &Corroboration{Floor: 2}, false, []SlotObservation{a, b})
	if !errors.Is(err, rpc.ErrConflict) || len(outcome.Decision.Support) != 1 || len(outcome.Decision.Reject) != 1 {
		t.Fatalf("collision merged votes: %+v %v", outcome.Decision, err)
	}
}

func TestCanonicalEvaluateIsPureAndDoesNotMaterializeDelivery(t *testing.T) {
	var table CandidateTable
	var observations []SlotObservation
	for _, id := range []string{"a", "b", "c"} {
		item := canonicalObservation(t, id, `{"raw":1}`, `{"core":1}`)
		compact, err := table.Retain(item)
		if err != nil {
			t.Fatal(err)
		}
		observations = append(observations, compact)
	}
	body := canonicalSlotValue(observations[0]).body
	resolver := NewCanonicalEngine(nil, "test")
	evaluator := resolver
	for range 4 {
		decision, err := evaluator.Evaluate(&Corroboration{Floor: 2}, observations)
		if err != nil || decision.Status != rpc.Corroborated || len(decision.Support) != 3 || decision.Value != nil || decision.Provenance != nil {
			t.Fatalf("Evaluate materialized or changed result: %+v %v", decision, err)
		}
		decision.Support[0].ID = "changed"
		if observations[0].Source.Source.ID != "a" || canonicalSlotValue(observations[0]).body != body || len(table.bodies) != 1 {
			t.Fatal("Evaluate changed saved state")
		}
	}
	outcome, err := Resolve(resolver, &Corroboration{Floor: 2}, false, observations)
	if err != nil || string(outcome.Decision.Value) != `{"core":1}` || &outcome.Decision.Value[0] == &body.value[0] {
		t.Fatalf("final delivery did not get independent ownership: %v", err)
	}
}

func TestCompactFailedObservationPreservesItsRefusal(t *testing.T) {
	cause := rpc.ErrMalformedResponse
	failed := rpc.Observation{Attempted: true, Source: rpc.SourceRef{ID: "bad"}, Response: rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeCompleted, HTTPStatus: 200}, Answer: rpc.Answer{Kind: rpc.AnswerResult, Result: json.RawMessage(`"rejected"`), Interpretation: rpc.Interpretation{State: rpc.InterpretationRejected, Cause: cause}}}}
	bound, err := NewCanonicalSlot(failed, CanonicalResult{})
	if err != nil {
		t.Fatal(err)
	}
	outcome, err := Resolve(NewCanonicalEngine(nil, "test"), &Corroboration{Floor: 2}, false, []SlotObservation{canonicalObservation(t, "a", `1`, `1`), bound, canonicalObservation(t, "b", `1`, `1`)})
	if err != nil || len(outcome.Decision.SourceFaults) != 1 || !errors.Is(outcome.Decision.SourceFaults[0].Err, cause) {
		t.Fatalf("released body lost refusal: %+v %v", outcome.Decision, err)
	}
}
