package adjudication

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/codermaybe/ethguard/rpc"
)

// The key source is a declaration at assembly, and the two declarations have to
// keep meaning opposite things. A folding normalizer that returns one key for
// every payload is the worst case: it cannot tell two payloads apart. With
// WithCanonicalValue the encoder decides, so the payloads separate. With
// WithCanonicalObject the normalizer decides, so they land in one cluster, and
// the encoding guard then refuses to commit two different byte strings as one
// result. That second direction is what a block method relies on when its key
// is narrower than its body, so it is a live path to keep tested rather than a
// historical one.
func TestClusterKeySourceGuardrail(t *testing.T) {
	fold := func(json.RawMessage) (string, error) { return "one-key", nil }
	// An encoder that is a faithful function of its input: different payloads
	// give different bytes, equal payloads give equal bytes.
	encode := func(raw json.RawMessage) (json.RawMessage, error) {
		return append(json.RawMessage(nil), raw...), nil
	}
	first := rpc.Observation{Attempted: true, Source: src(), Response: rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeCompleted}, Answer: rpc.Answer{Kind: rpc.AnswerResult, Result: json.RawMessage(`{"n":1}`)}}}
	second := rpc.Observation{Attempted: true, Source: src(), Response: rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeCompleted}, Answer: rpc.Answer{Kind: rpc.AnswerResult, Result: json.RawMessage(`{"n":2}`)}}}

	t.Run("canonical-bytes separates", func(t *testing.T) {
		policy := Strict(fold, WithCanonicalValue(encode), WithQuorum(1))
		decision, err := policy.(CorroboratingResolver).ResolveCorroborated(Corroboration{Floor: 1}, []rpc.Observation{first, second})
		if !errors.Is(err, rpc.ErrConflict) || decision.Decision.Status != rpc.Unknown || len(decision.Decision.Support) != 1 || len(decision.Decision.Reject) != 1 || len(decision.Decision.Faults) != 0 {
			t.Fatalf("key came from the folding normalizer, not the encoder: %+v err %v", decision, err)
		}
		if rule := policy.(MethodRuleSource).MethodRule(); rule.KeySource != RuleKeyCanonicalBytes {
			t.Fatalf("key source = %q, want %q", rule.KeySource, RuleKeyCanonicalBytes)
		}
	})

	t.Run("narrow key clusters then refuses to commit", func(t *testing.T) {
		policy := Strict(fold, WithCanonicalObject(encode), WithQuorum(1))
		decision, err := policy.(CorroboratingResolver).ResolveCorroborated(Corroboration{Floor: 1}, []rpc.Observation{first, second})
		if !errors.Is(err, rpc.ErrInvalidCanonicalResult) || !strings.Contains(err.Error(), "result encoding disagrees within cluster") {
			t.Fatalf("narrow key did not reach the encoding guard: %+v err %v", decision, err)
		}
		if decision.Decision.Status != rpc.Unknown || len(decision.Decision.Value) != 0 {
			t.Fatalf("decision = %+v", decision)
		}
		// Both sources stayed in Support: the key clustered them, and the
		// guard refused the result without re-voting.
		if len(decision.Decision.Support) != 2 || len(decision.Decision.Reject) != 0 {
			t.Fatalf("guard changed membership: %+v", decision)
		}
		rule := policy.(MethodRuleSource).MethodRule()
		if rule.KeySource != RuleKeyNormalizer {
			t.Fatalf("key source = %q, want %q", rule.KeySource, RuleKeyNormalizer)
		}
		// A narrow key on a method that does have an encoder is the case where
		// Result=canonical and KeySource=normalizer appear together.
		if rule.Result != RuleResultCanonical {
			t.Fatalf("result = %q, want %q", rule.Result, RuleResultCanonical)
		}
	})

	// The third case, and the one the column used to get wrong: a method with
	// no encoder at all. Its key is still the normalizer's, so it declares
	// normalizer, and Result=raw is what tells it apart from the narrow-key
	// case above.
	t.Run("no encoder declares normalizer and raw", func(t *testing.T) {
		policy := Strict(fold, WithQuorum(1))
		rule := policy.(MethodRuleSource).MethodRule()
		if rule.KeySource != RuleKeyNormalizer {
			t.Fatalf("key source = %q, want %q", rule.KeySource, RuleKeyNormalizer)
		}
		if rule.Result != RuleResultRaw {
			t.Fatalf("result = %q, want %q", rule.Result, RuleResultRaw)
		}
		// Nothing to commit, so a single answer is Selected.
		decision, err := policy.(CorroboratingResolver).ResolveCorroborated(Corroboration{Floor: 1}, []rpc.Observation{first})
		if err != nil || decision.Decision.Status != rpc.Selected {
			t.Fatalf("decision = %+v err %v", decision, err)
		}
	})
}
