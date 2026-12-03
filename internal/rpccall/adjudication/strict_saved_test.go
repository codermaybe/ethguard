package adjudication

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/codermaybe/ethguard/rpc"
)

func TestCanonicalReadForEvaluateDoesNotReplayHooks(t *testing.T) {
	normalized, encoded := 0, 0
	resolver := Strict(func(json.RawMessage) (string, error) {
		normalized++
		return "normalizer-must-not-run", nil
	}, WithCanonicalValue(func(raw json.RawMessage) (json.RawMessage, error) {
		encoded++
		var value string
		if err := json.Unmarshal(raw, &value); err != nil {
			return nil, err
		}
		return json.Marshal(strings.ToLower(value))
	}))
	plan := CanonicalReadFor(resolver)
	if plan == nil {
		t.Fatal("canonical-bytes strict has no saved route")
	}
	var saved []CanonicalObservation
	for _, raw := range []string{`"0xAA"`, `"0xaa"`, `"0xaA"`} {
		item := obs(raw)
		result, err := plan.Process(t.Context(), rpc.Request{}, item.Response.Answer.Result, nil)
		if err != nil {
			t.Fatal(err)
		}
		paired, err := CompactCanonicalObservation(item, result)
		if err != nil {
			t.Fatal(err)
		}
		saved = append(saved, paired)
	}
	if normalized != 0 || encoded != len(saved) {
		t.Fatalf("processing hooks: normalize=%d encode=%d", normalized, encoded)
	}
	evaluator := plan.Resolver.(CanonicalEvaluator)
	for range 4 {
		decision, err := evaluator.EvaluateCanonical(Corroboration{Floor: 2}, saved)
		if err != nil || decision.Status != rpc.Corroborated || decision.Representative != saved[0].Observation().Source || len(decision.Support) != 3 || decision.Value != nil || decision.Provenance != nil {
			t.Fatalf("saved evaluation: %+v %v", decision, err)
		}
		if normalized != 0 || encoded != len(saved) {
			t.Fatalf("Evaluate replayed hooks: normalize=%d encode=%d", normalized, encoded)
		}
	}
	outcome, err := plan.Resolver.ResolveCanonicalCorroborated(Corroboration{Floor: 2}, saved)
	if err != nil || string(outcome.Decision.Value) != `"0xaa"` || normalized != 0 || encoded != len(saved) {
		t.Fatalf("final resolution replayed hooks or changed value: %+v %v hooks=%d/%d", outcome, err, normalized, encoded)
	}
	outcome.Decision.Value[1] = 'X'
	if string(saved[0].Result().Value()) != `"0xaa"` {
		t.Fatal("final delivery aliases saved input")
	}
}
