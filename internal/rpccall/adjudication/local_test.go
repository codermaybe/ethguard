package adjudication

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"testing"

	"github.com/codermaybe/ethguard/internal/jsonsafe"
	"github.com/codermaybe/ethguard/rpc"
)

// quantity mirrors what real local policies hand to resolution: a
// normalizer that rejects payloads outside its value domain.
func quantity(v json.RawMessage) (string, error) {
	var s string
	if err := json.Unmarshal(v, &s); err != nil {
		return "", err
	}
	if _, ok := new(big.Int).SetString(s, 10); !ok {
		return "", fmt.Errorf("not an integer quantity")
	}
	return s, nil
}

func TestLocalSelectsFirstValidInPoolOrder(t *testing.T) {
	p := localTestEngine(quantity)
	first := src()
	decision, err := ResolveObservations(context.Background(), p, nil, false, rpc.Request{}, []rpc.Observation{
		{Attempted: true, Source: first, Response: rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeCompleted}, Answer: rpc.Answer{Kind: rpc.AnswerResult, Result: json.RawMessage(`"3"`)}}},
		obs(`"9"`),
	})
	if err != nil {
		t.Fatal(err)
	}
	if decision.Decision.Status != rpc.Selected {
		t.Fatalf("local results must stay selected, got %v", decision.Decision.Status)
	}
	if string(decision.Decision.Value) != `"3"` {
		t.Fatalf("expected the first source's answer to stand, got %s", decision.Decision.Value)
	}
	if len(decision.Decision.Support) != 1 || decision.Decision.Support[0] != first || len(decision.Decision.Reject) != 0 {
		t.Fatalf("only the consulted source belongs in evidence, got %+v", decision)
	}
}

func TestLocalSkipsBrokenSourcesToNextValid(t *testing.T) {
	p := localTestEngine(quantity)
	second := src()
	decision, err := ResolveObservations(context.Background(), p, nil, false, rpc.Request{}, []rpc.Observation{
		obs(`"junk"`),
		{Attempted: true, Source: src(), Response: rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeStarted, Cause: errors.New("timeout")}}},
		{Attempted: true, Source: second, Response: rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeCompleted}, Answer: rpc.Answer{Kind: rpc.AnswerResult, Result: json.RawMessage(`"4"`)}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if string(decision.Decision.Value) != `"4"` || decision.Decision.Support[0] != second {
		t.Fatalf("expected the next healthy source to answer, got %s %+v", decision.Decision.Value, decision)
	}
	if len(decision.Decision.Faults) != 2 {
		t.Fatalf("expected the unparseable payload as a fault, got %+v", decision.Decision.Faults)
	}
}

func TestLocalAllInvalidIsNoValidResponse(t *testing.T) {
	p := localTestEngine(quantity)
	_, err := ResolveObservations(context.Background(), p, nil, false, rpc.Request{}, []rpc.Observation{obs(`"junk"`), {Attempted: true, Source: src(), Response: rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeStarted, Cause: errors.New("down")}}}})
	if !errors.Is(err, rpc.ErrNoValidResponse) {
		t.Fatalf("expected no-valid-response class, got %v", err)
	}
}

func TestLocalMissingCanonicalValueStopsReplay(t *testing.T) {
	calls := 0
	engine := NewCheckedLocalEngine(func(view jsonsafe.Value) (ProcessedValue, error) {
		calls++
		if calls == 1 {
			return ProcessedValue{Key: "bad"}, nil
		}
		return ProcessedValue{Key: "ok", Canonical: bytes.Clone(view.Raw())}, nil
	}, RuleCompareObject)
	items := selectionResourceObservations("bad", "ok")
	out, err := ResolveObservations(t.Context(), engine, nil, false, rpc.Request{}, items)
	d := out.Decision
	if !errors.Is(err, rpc.ErrInvalidCanonicalResult) || errors.Is(err, rpc.ErrInvalidOutcome) || d.Adjudication.Reason != rpc.ReasonInternalFailure || calls != 1 {
		t.Fatalf("unexpected replay result %+v, %v, calls=%d", out, err, calls)
	}
	if len(d.SourceFaults) != 0 {
		t.Fatalf("internal encoding failure attributed to a source: %+v", d.SourceFaults)
	}
	if d.Status != rpc.Unknown || d.Value != nil || len(d.Support) != 0 || d.Representative != (rpc.SourceRef{}) {
		t.Fatalf("selected another source: %+v", d)
	}
	verdict, ok := out.VerdictFor(items[0].Source.ID)
	if !ok || verdict.Method.State != rpc.InterpretationInternalFailure || !errors.Is(verdict.Method.Cause, rpc.ErrInvalidCanonicalResult) {
		t.Fatalf("missing internal failure verdict: %+v", verdict)
	}
}
