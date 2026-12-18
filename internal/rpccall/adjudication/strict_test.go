package adjudication

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/codermaybe/ethguard/internal/jsonsafe"
	"github.com/codermaybe/ethguard/rpc"
)

// src returns a distinct source identity without constructing real connections.
var sourceCounter atomic.Uint64

func src() rpc.SourceRef {
	n := sourceCounter.Add(1)
	return rpc.SourceRef{Name: fmt.Sprintf("source-%d", n), ID: fmt.Sprintf("id-%d", n)}
}

func obs(value string) rpc.Observation {
	return rpc.Observation{Attempted: true, Source: src(), Response: rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeCompleted}, Answer: rpc.Answer{Kind: rpc.AnswerResult, Result: json.RawMessage(value)}}}
}

func strictJSONEngine() ReadEngine {
	return NewCheckedStrictEngine(func(view jsonsafe.Value) (ProcessedValue, error) {
		canonical, err := jsonsafe.EncodeCanonicalJSON(view)
		return ProcessedValue{Canonical: canonical}, err
	}, RuleCompareObject)
}

func TestStrictUnanimousCorroborates(t *testing.T) {
	p := strictJSONEngine()
	decision, err := ResolveObservations(context.Background(), p, nil, false, rpc.Request{}, []rpc.Observation{
		obs(`{"a":1}`),
		obs(`{"a":1}`),
		obs(`{"a": 1}`), // key order and spacing must not matter
	})
	if err != nil {
		t.Fatal(err)
	}
	if decision.Decision.Status != rpc.Corroborated {
		t.Fatalf("expected corroborated, got %v", decision.Decision.Status)
	}
	if len(decision.Decision.Support) != 3 {
		t.Fatalf("expected three supporters, got %+v", decision)
	}
}

func TestStrictSingleResponseDowngradesToSelected(t *testing.T) {
	p := strictJSONEngine()
	decision, err := ResolveObservations(context.Background(), p, nil, false, rpc.Request{}, []rpc.Observation{
		{Attempted: true, Source: src(), Response: rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeStarted, Cause: errors.New("timeout")}}},
		obs(`true`),
	})
	if err != nil {
		t.Fatal(err)
	}
	if decision.Decision.Status != rpc.Selected {
		t.Fatalf("expected selected for uncorroborated response, got %v", decision.Decision.Status)
	}
}

func TestStrictDissentConflictsByDefault(t *testing.T) {
	p := strictJSONEngine()
	decision, err := ResolveObservations(context.Background(), p, nil, false, rpc.Request{}, []rpc.Observation{
		obs(`1`), obs(`1`), obs(`1`),
		obs(`2`),
	})
	if !errors.Is(err, rpc.ErrConflict) {
		t.Fatalf("expected conflict, got %v", err)
	}
	if len(decision.Decision.Support) != 3 || len(decision.Decision.Reject) != 1 {
		t.Fatalf("expected 3 support and 1 reject, got %+v", decision)
	}
	if string(decision.Decision.Value) != `1` {
		t.Fatalf("expected majority value to win evidence, got %s", decision.Decision.Value)
	}
}

func TestStrictTieBreakIsDeterministic(t *testing.T) {
	p := strictJSONEngine()
	for range 32 {
		decision, err := ResolveObservations(context.Background(), p, nil, false, rpc.Request{}, []rpc.Observation{
			obs(`2`), obs(`2`),
			obs(`1`), obs(`1`),
		})
		if !errors.Is(err, rpc.ErrConflict) {
			t.Fatalf("expected conflict on tie, got %v", err)
		}
		if string(decision.Decision.Value) != `1` {
			t.Fatalf("tie winner drifted: %s", decision.Decision.Value)
		}
	}
}

func TestQuorumRequiresFloorAndFleetMajority(t *testing.T) {
	fleet := func(values []string, failures int) []rpc.Observation {
		observers := make([]rpc.Observation, 0, len(values)+failures)
		for _, v := range values {
			observers = append(observers, obs(v))
		}
		for range failures {
			observers = append(observers, rpc.Observation{Attempted: true, Source: src(), Response: rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeStarted, Cause: errors.New("timeout")}}})
		}
		return observers
	}

	cases := []struct {
		name     string
		quorum   int
		values   []string
		failures int
		wantErr  bool
	}{
		{"floor and majority met", 3, []string{`1`, `1`, `1`, `2`}, 1, false}, // 3/5 attempted
		{"floor unmet despite unanimity among survivors", 3, []string{`1`, `1`}, 3, true},
		{"majority of fleet unmet", 2, []string{`1`, `1`}, 3, true}, // unanimous survivors but 2/5
		{"floor above top cluster", 4, []string{`1`, `1`, `1`, `2`, `2`}, 0, true},
		{"floor met with full fleet", 5, []string{`1`, `1`, `1`, `1`, `1`}, 0, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := strictJSONEngine()
			decision, err := ResolveObservations(context.Background(), p, &Corroboration{Floor: tc.quorum}, false, rpc.Request{}, fleet(tc.values, tc.failures))
			if tc.wantErr {
				want := rpc.ErrInsufficientSupport
				if tc.name == "floor above top cluster" {
					want = rpc.ErrConflict
				}
				if !errors.Is(err, want) {
					t.Fatalf("expected %v, got %v", want, err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if decision.Decision.Status != rpc.Corroborated {
				t.Fatalf("expected corroborated, got %v", decision.Decision.Status)
			}
		})
	}
}

func TestQuorumSingleSourceFleetStaysSelected(t *testing.T) {
	// Floor and majority both admit a lone response under quorum 1, but
	// one uncorroborated response stays Selected, never Corroborated.
	p := strictJSONEngine()
	decision, err := ResolveObservations(context.Background(), p, &Corroboration{Floor: 1}, false, rpc.Request{}, []rpc.Observation{obs(`1`)})
	if err != nil {
		t.Fatal(err)
	}
	if decision.Decision.Status != rpc.Selected {
		t.Fatalf("expected selected for a single uncorroborated response, got %v", decision.Decision.Status)
	}
}

func TestQuorumSingleSurvivorConflicts(t *testing.T) {
	// A multi-source fleet with one survivor fails the fleet majority even
	// under quorum 1: the participation defense is not bypassed by the
	// downgrade path.
	p := strictJSONEngine()
	_, err := ResolveObservations(context.Background(), p, &Corroboration{Floor: 1}, false, rpc.Request{}, []rpc.Observation{
		obs(`1`),
		{Attempted: true, Source: src(), Response: rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeStarted, Cause: errors.New("timeout")}}},
		{Attempted: true, Source: src(), Response: rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeStarted, Cause: errors.New("timeout")}}},
	})
	if !errors.Is(err, rpc.ErrInsufficientSupport) {
		t.Fatalf("expected conflict for a lone survivor of three, got %v", err)
	}
}

func TestQuorumTwoSupportersCorroborate(t *testing.T) {
	// Corroboration, floor, and fleet majority together corroborate as before.
	p := strictJSONEngine()
	decision, err := ResolveObservations(context.Background(), p, &Corroboration{Floor: 1}, false, rpc.Request{}, []rpc.Observation{obs(`1`), obs(`1`)})
	if err != nil {
		t.Fatal(err)
	}
	if decision.Decision.Status != rpc.Corroborated {
		t.Fatalf("expected corroborated with two supporters, got %v", decision.Decision.Status)
	}
}

// TestStrictProvenanceStaysTheFirstSupporter'sOwnEvidence pins the
// representative rule at the cluster seam: the winner's evidence is the first
// supporter's own, and a later supporter's evidence is never substituted
// when the first supporter has none.
func TestStrictProvenanceStaysTheFirstSupporterOwnEvidence(t *testing.T) {
	p := strictJSONEngine()
	first, later := src(), src()
	decision, err := ResolveObservations(context.Background(), p, nil, false, rpc.Request{}, []rpc.Observation{
		{Attempted: true, Source: first, Response: rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeCompleted}, Answer: rpc.Answer{Kind: rpc.AnswerResult, Result: json.RawMessage(`1`)}}},
		{Attempted: true, Source: later, Evidence: json.RawMessage(`"later-evidence"`), Response: rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeCompleted}, Answer: rpc.Answer{Kind: rpc.AnswerResult, Result: json.RawMessage(` 1 `)}}},
	})
	if err != nil || decision.Decision.Status != rpc.Corroborated {
		t.Fatalf("decision = %+v, %v, want a corroborated pair", decision.Decision.Status, err)
	}
	if decision.Decision.Representative != first {
		t.Fatalf("representative = %+v, want the first supporter", decision.Decision.Representative)
	}
	if len(decision.Decision.Provenance) != 0 {
		t.Fatalf("provenance = %s, want empty: a later supporter's evidence is never substituted", decision.Decision.Provenance)
	}
}

func TestNormalizeFailureBecomesFault(t *testing.T) {
	p := strictJSONEngine()
	decision, err := ResolveObservations(context.Background(), p, nil, false, rpc.Request{}, []rpc.Observation{
		obs(`1`),
		obs(`1`),
		{Attempted: true, Source: src(), Response: rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeCompleted}, Answer: rpc.Answer{Kind: rpc.AnswerResult, Result: json.RawMessage(`not-json`)}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(decision.Decision.Faults) != 1 {
		t.Fatalf("expected one normalize fault, got %+v", decision.Decision.Faults)
	}
	if decision.Decision.Status != rpc.Corroborated || len(decision.Decision.Support) != 2 {
		t.Fatalf("valid responses should still corroborate, got %+v", decision)
	}
}

func TestStrictClassifiesFleetWithoutValidResponses(t *testing.T) {
	p := strictJSONEngine()
	decision, err := ResolveObservations(context.Background(), p, nil, false, rpc.Request{}, []rpc.Observation{
		obs(`not-json`),
		{Attempted: true, Source: src(), Response: rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeStarted, Cause: errors.New("timeout")}}},
	})
	if !errors.Is(err, rpc.ErrNoValidResponse) {
		t.Fatalf("expected no-valid-response class, got %v", err)
	}
	if len(decision.Decision.Faults) != 2 {
		t.Fatalf("expected the normalize failure on faults, got %+v", decision.Decision.Faults)
	}
}

func TestForwardWithoutResponseIsNoValidResponse(t *testing.T) {
	p := strictJSONEngine()
	if _, err := ResolveObservations(context.Background(), p, &Corroboration{Mode: rpc.CorroborationForwarded}, false, rpc.Request{}, []rpc.Observation{{Attempted: true, Source: src(), Response: rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeStarted, Cause: errors.New("down")}}}}); !errors.Is(err, rpc.ErrNoValidResponse) {
		t.Fatalf("expected no-valid-response class, got %v", err)
	}
}

func TestCommitCanonicalRejectsDisagreement(t *testing.T) {
	got, err := CommitCanonical([]json.RawMessage{
		json.RawMessage(`"0x1"`),
		json.RawMessage(`"0x01"`),
	})
	if !errors.Is(err, rpc.ErrInvalidCanonicalResult) || !strings.Contains(err.Error(), "result encoding disagrees within cluster") {
		t.Fatalf("err = %v", err)
	}
	if got != nil {
		t.Fatalf("disagreement delivered %s", got)
	}
}
