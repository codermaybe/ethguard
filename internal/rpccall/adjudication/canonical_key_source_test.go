package adjudication

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/codermaybe/ethguard/internal/jsonsafe"
	"github.com/codermaybe/ethguard/rpc"
)

func TestClusterKeySourceGuardrail(t *testing.T) {
	fold := func(view jsonsafe.Value) (ProcessedValue, error) {
		return ProcessedValue{Key: "one-key", Canonical: bytes.Clone(view.Raw())}, nil
	}
	first := rpc.Observation{Attempted: true, Source: src(), Response: rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeCompleted}, Answer: rpc.Answer{Kind: rpc.AnswerResult, Result: json.RawMessage(`{"n":1}`)}}}
	second := rpc.Observation{Attempted: true, Source: src(), Response: rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeCompleted}, Answer: rpc.Answer{Kind: rpc.AnswerResult, Result: json.RawMessage(`{"n":2}`)}}}

	t.Run("canonical-bytes separates", func(t *testing.T) {
		policy := NewCheckedStrictEngine(fold, RuleCompareObject)
		decision, err := ResolveObservations(context.Background(), policy, &Corroboration{Floor: 1}, false, rpc.Request{}, []rpc.Observation{first, second})
		if !errors.Is(err, rpc.ErrConflict) || decision.Decision.Status != rpc.Unknown || len(decision.Decision.Support) != 1 || len(decision.Decision.Reject) != 1 || len(decision.Decision.Faults) != 0 {
			t.Fatalf("key came from the folding normalizer, not the encoder: %+v err %v", decision, err)
		}
		if rule := policy.MethodRule(); rule.KeySource != RuleKeyCanonicalBytes {
			t.Fatalf("key source = %q, want %q", rule.KeySource, RuleKeyCanonicalBytes)
		}
	})

	t.Run("checked key groups and guards delivery", func(t *testing.T) {
		engine := NewCheckedStrictEngine(fold, RuleCompareObject, WithCheckedKey())
		snapshot := &Corroboration{Floor: 1}
		items := processSlots([]rpc.Observation{first, second}, engine)
		evaluation, err := engine.Evaluate(snapshot, items)
		if !errors.Is(err, rpc.ErrInvalidCanonicalResult) || evaluation.Status != rpc.Unknown || evaluation.Adjudication.Reason != rpc.ReasonInternalFailure {
			t.Fatalf("evaluation would stop on inconsistent delivery: %+v, %v", evaluation, err)
		}
		outcome, err := engine.Resolve(snapshot, false, items)
		d := outcome.Decision
		if !errors.Is(err, rpc.ErrInvalidCanonicalResult) || d.Status != rpc.Unknown || len(d.Support) != 2 || d.Value != nil || len(d.Faults) != 1 {
			t.Fatalf("one checked-key cluster delivered inconsistent bytes: %+v, %v", d, err)
		}
		if rule := engine.MethodRule(); rule.KeySource != RuleKeyNormalizer || rule.Result != RuleResultCanonical {
			t.Fatalf("wrong key/result rule: %+v", rule)
		}
	})

	t.Run("representative result keeps original bytes", func(t *testing.T) {
		policy := NewCheckedStrictEngine(func(jsonsafe.Value) (ProcessedValue, error) {
			return ProcessedValue{Key: "one-key"}, nil
		}, RuleCompareObject, WithRepresentativeResult())
		rule := policy.MethodRule()
		if rule.KeySource != RuleKeyNormalizer {
			t.Fatalf("key source = %q, want %q", rule.KeySource, RuleKeyNormalizer)
		}
		if rule.Result != RuleResultRaw {
			t.Fatalf("result = %q, want %q", rule.Result, RuleResultRaw)
		}
		// Nothing to commit, so a single answer is Selected.
		decision, err := ResolveObservations(context.Background(), policy, &Corroboration{Floor: 1}, false, rpc.Request{}, []rpc.Observation{first})
		if err != nil || decision.Decision.Status != rpc.Selected {
			t.Fatalf("decision = %+v err %v", decision, err)
		}
	})
}

func TestCheckedStrictClusterDiagnostics(t *testing.T) {
	for _, tc := range []struct {
		name      string
		snapshot  *Corroboration
		winnerBad bool
		loserBad  bool
		status    rpc.Status
		cause     error
	}{
		{name: "ignored loser", snapshot: &Corroboration{Floor: 3}, loserBad: true, status: rpc.Corroborated},
		{name: "consistent loser", snapshot: &Corroboration{Floor: 3}, status: rpc.Corroborated},
		{name: "unanimity", snapshot: &Corroboration{Mode: rpc.CorroborationUnanimity, Floor: 3}, loserBad: true, cause: rpc.ErrConflict},
		{name: "insufficient floor", snapshot: &Corroboration{Floor: 4}, loserBad: true, cause: rpc.ErrConflict},
		{name: "standalone", loserBad: true, cause: rpc.ErrConflict},
		{name: "inconsistent winner and loser", snapshot: &Corroboration{Floor: 3}, winnerBad: true, loserBad: true, cause: rpc.ErrInvalidCanonicalResult},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			engine := NewCheckedStrictEngine(func(view jsonsafe.Value) (ProcessedValue, error) {
				calls++
				var x struct {
					Key   string          `json:"key"`
					Value json.RawMessage `json:"value"`
				}
				err := json.Unmarshal(view.Raw(), &x)
				return ProcessedValue{Key: x.Key, Canonical: x.Value}, err
			}, RuleCompareObject, WithCheckedKey())
			values := []string{`"winner-payload"`, `"winner-payload"`, `"winner-payload"`, `"loser-payload"`, `"loser-payload"`}
			if tc.winnerBad {
				values[2] = `"different-winner-payload"`
			}
			if tc.loserBad {
				values[4] = `"different-loser-payload"`
			}
			sources := make([]rpc.SourceRef, len(values))
			observations := make([]rpc.Observation, len(values))
			for i, payload := range values {
				key := "winner-key"
				if i >= 3 {
					key = "loser-key"
				}
				item := checkedPolicyObservation(fmt.Sprintf("source %q", string(rune('a'+i))), fmt.Sprintf(`{"key":%q,"value":%s}`, key, payload))
				sources[i], observations[i] = item.Source, item
			}
			items := processSlots(observations, engine)
			out, err := engine.Resolve(tc.snapshot, false, items)
			d := out.Decision
			if !errors.Is(err, tc.cause) || d.Status != tc.status || calls != len(values) || !slices.Equal(d.Support, sources[:3]) || !slices.Equal(d.Reject, sources[3:]) {
				t.Fatalf("adjudication or processing changed: %+v, %v; calls=%d", d, err, calls)
			}
			var expected [][]int
			if tc.loserBad {
				expected = append(expected, []int{3, 4})
			}
			if tc.winnerBad {
				expected = append(expected, []int{0, 1, 2})
				if d.Value != nil {
					t.Fatalf("inconsistent winner delivered %s", d.Value)
				}
			} else if string(d.Value) != values[0] {
				t.Fatalf("wrong winning value: %s", d.Value)
			}
			if len(d.Faults) != len(expected) {
				t.Fatalf("faults = %v, want %d", d.Faults, len(expected))
			}
			for i, indices := range expected {
				fault := d.Faults[i]
				if !errors.Is(fault, rpc.ErrInvalidCanonicalResult) || strings.HasPrefix(fault.Error(), "rejected cluster:") != (indices[0] == 3) {
					t.Fatalf("fault %d = %v", i, fault)
				}
				for _, j := range indices {
					fragment := fmt.Sprintf("source %q canonical length %d sha256 %x", sources[j].ID, len(values[j]), sha256.Sum256([]byte(values[j])))
					if !strings.Contains(fault.Error(), fragment) {
						t.Fatalf("fault %d missing %s: %v", i, fragment, fault)
					}
				}
				for _, payload := range values {
					if strings.Contains(fault.Error(), strings.Trim(payload, "\"")) || strings.Contains(fault.Error(), "-key") {
						t.Fatalf("fault leaked material: %v", fault)
					}
				}
			}
		})
	}
}
