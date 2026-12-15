package adjudication

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/codermaybe/ethguard/internal/jsonsafe"
	"github.com/codermaybe/ethguard/rpc"
)

func TestCheckedStrictEvaluateDoesNotRepeatProcessing(t *testing.T) {
	processed := 0
	engine := NewCheckedStrictEngine(func(view jsonsafe.Value) (ProcessedValue, error) {
		processed++
		var value string
		if err := json.Unmarshal(view.Raw(), &value); err != nil {
			return ProcessedValue{}, err
		}
		canonical, err := json.Marshal(strings.ToLower(value))
		return ProcessedValue{Key: string(canonical), Canonical: canonical}, err
	}, RuleCompareObject)
	var saved []SlotObservation
	for _, raw := range []string{`"0xAA"`, `"0xaa"`, `"0xaA"`} {
		item := obs(raw)
		view, err := jsonsafe.Parse(item.Response.Answer.Result)
		if err != nil {
			t.Fatal(err)
		}
		slot := engine.Process(t.Context(), rpc.Request{}, item, view, nil)
		if slot.Value == nil {
			t.Fatalf("processing refused fixture: %+v", slot.Source)
		}
		saved = append(saved, slot)
	}
	if processed != len(saved) {
		t.Fatalf("processed %d of %d observed sources", processed, len(saved))
	}
	for range 4 {
		decision, err := engine.Evaluate(&Corroboration{Floor: 2}, saved)
		if err != nil || decision.Status != rpc.Corroborated || decision.Representative != saved[0].Source.Source || len(decision.Support) != 3 || decision.Value != nil || decision.Provenance != nil {
			t.Fatalf("saved evaluation: %+v %v", decision, err)
		}
		if processed != len(saved) {
			t.Fatalf("Evaluate ran the processor again: calls=%d", processed)
		}
	}
	outcome, err := Resolve(engine, &Corroboration{Floor: 2}, false, saved)
	if err != nil || string(outcome.Decision.Value) != `"0xaa"` || processed != len(saved) {
		t.Fatalf("final resolution replayed processing or changed value: %+v %v calls=%d", outcome, err, processed)
	}
	outcome.Decision.Value[1] = 'X'
	second, err := Resolve(engine, &Corroboration{Floor: 2}, false, saved)
	if err != nil || string(second.Decision.Value) != `"0xaa"` {
		t.Fatal("final delivery aliases saved input")
	}
}
