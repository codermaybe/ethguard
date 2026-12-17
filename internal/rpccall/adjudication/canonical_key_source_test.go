package adjudication

import (
	"bytes"
	"encoding/json"
	"errors"
	"slices"
	"testing"

	"github.com/codermaybe/ethguard/internal/jsonsafe"
	"github.com/codermaybe/ethguard/rpc"
)

func TestClusterKeySourceGuardrail(t *testing.T) {
	engine := NewCheckedStrictEngine(func(view jsonsafe.Value) (ProcessedValue, error) {
		canonical, err := jsonsafe.EncodeCanonicalJSON(view)
		return ProcessedValue{Key: string(view.Raw()), Canonical: canonical}, err
	}, RuleCompareObject)
	wantRule := MethodRule{Resolver: RuleResolverStrict, CompareKind: RuleCompareObject, KeySource: RuleKeyCanonicalBytes, Result: RuleResultCanonical}
	if rule := engine.MethodRule(); rule != wantRule {
		t.Fatalf("rule = %+v, want %+v", rule, wantRule)
	}
	first, second := obs(`"\u0030xa"`), obs(`"0xa"`)
	first.Evidence, second.Evidence = json.RawMessage(`{"from":1}`), json.RawMessage(`{"from":2}`)
	for _, observations := range [][]rpc.Observation{{first}, {first, second}, {second, first}} {
		want := rpc.Corroborated
		if len(observations) == 1 {
			want = rpc.Selected
		}
		outcome, err := ResolveObservations(t.Context(), engine, &Corroboration{Floor: len(observations)}, false, rpc.Request{}, observations)
		decision, representative := outcome.Decision, observations[0]
		if err != nil || decision.Status != want || decision.Representative != representative.Source ||
			string(decision.Value) != `"0xa"` || !bytes.Equal(decision.Provenance, representative.Evidence) {
			t.Fatalf("canonical delivery = %+v, err %v", decision, err)
		}
	}
}

func TestCheckedStrictCanonicalClustersIgnoreProcessorKey(t *testing.T) {
	processed := 0
	engine := NewCheckedStrictEngine(func(view jsonsafe.Value) (ProcessedValue, error) {
		processed++
		return ProcessedValue{Key: "same", Canonical: bytes.Clone(view.Raw())}, nil
	}, RuleCompareObject)
	observations := []rpc.Observation{obs(`"winner"`), obs(`"b"`), obs(`"winner"`), obs(`"a"`), obs(`"winner"`)}
	observations[0].Evidence = json.RawMessage(`{"from":1}`)
	items := processSlots(observations, engine)
	support := []rpc.SourceRef{observations[0].Source, observations[2].Source, observations[4].Source}
	reject := []rpc.SourceRef{observations[3].Source, observations[1].Source}
	for _, test := range []struct {
		name     string
		snapshot *Corroboration
		status   rpc.Status
		cause    error
	}{
		{"majority", &Corroboration{Floor: 3}, rpc.Corroborated, nil},
		{"unanimity", &Corroboration{Mode: rpc.CorroborationUnanimity, Floor: 3}, rpc.Unknown, rpc.ErrConflict},
		{"insufficient floor", &Corroboration{Floor: 4}, rpc.Unknown, rpc.ErrConflict},
		{"standalone", nil, rpc.Unknown, rpc.ErrConflict},
	} {
		t.Run(test.name, func(t *testing.T) {
			evaluation, evalErr := engine.Evaluate(test.snapshot, items)
			outcome, err := Resolve(engine, test.snapshot, false, items)
			if !errors.Is(evalErr, test.cause) || !errors.Is(err, test.cause) || processed != len(items) {
				t.Fatalf("evaluate=%v resolve=%v processed=%d", evalErr, err, processed)
			}
			for _, decision := range []rpc.Decision{evaluation, outcome.Decision} {
				if decision.Status != test.status || len(decision.Faults) != 0 || len(decision.Adjudication.Candidates) != 3 ||
					!slices.Equal(decision.Support, support) || !slices.Equal(decision.Reject, reject) || decision.Representative != support[0] {
					t.Fatalf("wrong canonical groups: %+v", decision)
				}
			}
			if evaluation.Value != nil || evaluation.Provenance != nil || string(outcome.Decision.Value) != `"winner"` || !bytes.Equal(outcome.Decision.Provenance, observations[0].Evidence) {
				t.Fatalf("evaluate=%+v resolve=%+v", evaluation, outcome.Decision)
			}
		})
	}
}
