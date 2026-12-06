package adjudication

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/codermaybe/ethguard/internal/jsonsafe"
	"github.com/codermaybe/ethguard/rpc"
)

func TestCanonicalReadForEvaluateDoesNotReplayHooks(t *testing.T) {
	normalized, encoded, processed := 0, 0, 0
	resolver := Strict(func(json.RawMessage) (string, error) {
		normalized++
		return "normalizer-must-not-run", nil
	}, WithCanonicalValue(func(raw json.RawMessage) (json.RawMessage, error) {
		encoded++
		return nil, errors.New("raw encoder must not run on the checked route")
	}), WithCheckedProcessing(func(view jsonsafe.Value) (ProcessedValue, error) {
		processed++
		var value string
		if err := json.Unmarshal(view.Raw(), &value); err != nil {
			return ProcessedValue{}, err
		}
		canonical, err := json.Marshal(strings.ToLower(value))
		return ProcessedValue{Key: string(canonical), Canonical: canonical}, err
	}))
	plan := CanonicalReadFor(resolver)
	if plan == nil {
		t.Fatal("canonical-bytes strict has no saved route")
	}
	var saved []CanonicalObservation
	for _, raw := range []string{`"0xAA"`, `"0xaa"`, `"0xaA"`} {
		item := obs(raw)
		view, err := jsonsafe.Parse(item.Response.Answer.Result)
		if err != nil {
			t.Fatal(err)
		}
		result, err := plan.Process(t.Context(), rpc.Request{}, view, nil)
		if err != nil {
			t.Fatal(err)
		}
		paired, err := NewCanonicalObservation(item, result)
		if err != nil {
			t.Fatal(err)
		}
		saved = append(saved, paired)
	}
	if normalized != 0 || encoded != 0 || processed != len(saved) {
		t.Fatalf("processing hooks: normalize=%d encode=%d checked=%d", normalized, encoded, processed)
	}
	evaluator := plan.Resolver.(CanonicalEvaluator)
	for range 4 {
		decision, err := evaluator.EvaluateCanonical(Corroboration{Floor: 2}, saved)
		if err != nil || decision.Status != rpc.Corroborated || decision.Representative != saved[0].Summary().Source || len(decision.Support) != 3 || decision.Value != nil || decision.Provenance != nil {
			t.Fatalf("saved evaluation: %+v %v", decision, err)
		}
		if normalized != 0 || encoded != 0 || processed != len(saved) {
			t.Fatalf("Evaluate replayed hooks: normalize=%d encode=%d checked=%d", normalized, encoded, processed)
		}
	}
	outcome, err := plan.Resolver.ResolveCanonicalCorroborated(Corroboration{Floor: 2}, saved)
	if err != nil || string(outcome.Decision.Value) != `"0xaa"` || normalized != 0 || encoded != 0 || processed != len(saved) {
		t.Fatalf("final resolution replayed hooks or changed value: %+v %v hooks=%d/%d/%d", outcome, err, normalized, encoded, processed)
	}
	outcome.Decision.Value[1] = 'X'
	if string(saved[0].Result().Value()) != `"0xaa"` {
		t.Fatal("final delivery aliases saved input")
	}
}
