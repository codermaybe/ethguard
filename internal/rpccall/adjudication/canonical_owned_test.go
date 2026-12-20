package adjudication

import (
	"bytes"
	"encoding/json"
	"errors"
	"testing"

	"github.com/codermaybe/ethguard/rpc"
)

func TestCanonicalResultOwnedKeepsJSONSafetyAndErrorClasses(t *testing.T) {
	for _, tc := range []struct {
		name, value, evidence string
	}{
		{"empty", "", "{"},
		{"invalid value", `{"a":`, `{`},
		{"suffix", `null true`, ``},
		{"invalid evidence", `{"v":1}`, `[`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			copied, want := NewCanonicalResult(json.RawMessage(tc.value), json.RawMessage(tc.evidence))
			owned, got := NewCanonicalResultOwned(json.RawMessage(tc.value), json.RawMessage(tc.evidence))
			if !errors.Is(got, rpc.ErrInvalidCanonicalResult) || !errors.Is(want, rpc.ErrInvalidCanonicalResult) || !copied.IsZero() || !owned.IsZero() {
				t.Fatalf("owned handoff changed rejection: copied=%v owned=%v", want, got)
			}
		})
	}
	for _, evidence := range []json.RawMessage{nil, json.RawMessage(`null`)} {
		result, err := NewCanonicalResultOwned(json.RawMessage(`null`), evidence)
		if err != nil || result.IsZero() || string(result.Value()) != "null" || !bytes.Equal(result.Evidence(), evidence) {
			t.Fatalf("root/evidence null changed: %s %s %v", result.Value(), result.Evidence(), err)
		}
	}
}

func TestCanonicalResultOwnedGettersAndInternedEvidenceStayIndependent(t *testing.T) {
	var table CandidateTable
	var observed []SlotObservation
	for _, id := range []string{"a", "b"} {
		evidence := json.RawMessage(`{"source":"` + id + `"}`)
		result, err := NewCanonicalResultOwned(json.RawMessage(`{"v":1}`), evidence)
		if err != nil {
			t.Fatal(err)
		}
		// Evidence retains the copying constructor's independent ownership;
		// only the canonical value has been exclusively transferred.
		evidence[0] = '['
		paired, err := NewCanonicalSlot(rpc.Observation{
			Source: rpc.SourceRef{ID: id}, Attempted: true,
			Response: rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeCompleted}, Answer: rpc.Answer{Kind: rpc.AnswerResult, Result: json.RawMessage(`{"v":1}`)}},
		}, result)
		if err != nil {
			t.Fatal(err)
		}
		paired, err = table.Retain(paired)
		if err != nil {
			t.Fatal(err)
		}
		valueCopy, evidenceCopy := result.Value(), result.Evidence()
		valueCopy[0], evidenceCopy[0] = '[', '['
		observed = append(observed, paired)
	}
	outcome, err := Resolve(NewCanonicalEngine(nil, "test"), &Corroboration{Floor: 2}, false, observed)
	if err != nil || string(outcome.Decision.Value) != `{"v":1}` || string(outcome.Decision.Provenance) != `{"source":"a"}` || len(outcome.Decision.Support) != 2 {
		t.Fatalf("owned candidates changed value, support or representative evidence: %+v %v", outcome.Decision, err)
	}
	outcome.Decision.Value[0], outcome.Decision.Provenance[0] = '[', '['
	for i, id := range []string{"a", "b"} {
		if string(canonicalSlotValue(observed[i]).Value()) != `{"v":1}` || string(canonicalSlotValue(observed[i]).Evidence()) != `{"source":"`+id+`"}` {
			t.Fatal("interning or delivery merged mutable body/evidence storage")
		}
	}
}
