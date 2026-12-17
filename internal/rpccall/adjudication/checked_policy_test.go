package adjudication

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/codermaybe/ethguard/internal/jsonsafe"
	"github.com/codermaybe/ethguard/rpc"
	"github.com/codermaybe/ethguard/rpctest"
)

func checkedPolicyObservation(id, raw string) rpc.Observation {
	item := obs(raw)
	item.Source = rpc.SourceRef{ID: id, Name: id}
	return item
}

func TestCheckedStrictUsesCanonicalKeyAndStandaloneKernel(t *testing.T) {
	processed := 0
	policy := NewCheckedStrictEngine(func(view jsonsafe.Value) (ProcessedValue, error) {
		processed++
		return ProcessedValue{Key: "1", Canonical: bytes.Clone(view.Raw())}, nil
	}, RuleCompareQuantity)
	items := []rpc.Observation{checkedPolicyObservation("a", `"0x1"`), checkedPolicyObservation("b", `"0x2"`)}
	out, err := ResolveObservations(context.Background(), policy, nil, false, rpc.Request{}, items)
	if !errors.Is(err, rpc.ErrConflict) || out.Decision.Status != rpc.Unknown || len(out.Decision.Adjudication.Candidates) != 2 || processed != 2 {
		t.Fatalf("canonical bytes did not determine strict clusters: %+v, %v; processed=%d", out.Decision, err, processed)
	}
}

func TestCheckedStrictRequiresCanonicalDelivery(t *testing.T) {
	engine := NewCheckedStrictEngine(func(jsonsafe.Value) (ProcessedValue, error) {
		return ProcessedValue{Key: "1"}, nil
	}, RuleCompareQuantity)
	out, err := ResolveObservations(t.Context(), engine, nil, false, rpc.Request{}, []rpc.Observation{checkedPolicyObservation("a", `"0x1"`)})
	if !errors.Is(err, rpc.ErrInvalidCanonicalResult) || out.Decision.Status != rpc.Unknown || out.Decision.Value != nil || out.Decision.Adjudication.Reason != rpc.ReasonInternalFailure {
		t.Fatalf("missing canonical bytes delivered a representative: %+v, %v", out.Decision, err)
	}
}

func TestCheckedMedianKeepsDecimalOrderingAndSavedFacts(t *testing.T) {
	processed := 0
	policy := NewCheckedMedianEngine(func(view jsonsafe.Value) (ProcessedValue, error) {
		processed++
		key := "32"
		if string(view.Raw()) == `"0x1"` {
			key = "1"
		}
		return ProcessedValue{Key: key, Canonical: bytes.Clone(view.Raw())}, nil
	})
	items := processSlots([]rpc.Observation{checkedPolicyObservation("a", `"0x20"`), checkedPolicyObservation("b", `"0x1"`)}, policy)
	for range 2 {
		decision, err := policy.Evaluate(&Corroboration{}, items)
		if err != nil || decision.Status != rpc.Selected || decision.Value != nil || decision.Provenance != nil {
			t.Fatalf("saved median evaluation constructed delivery or failed: %+v, %v", decision, err)
		}
	}
	out, err := Resolve(policy, &Corroboration{}, false, items)
	if err != nil || string(out.Decision.Value) != `"0x1"` || out.Decision.Support[0].ID != "b" || processed != 2 {
		t.Fatalf("median lost numeric ordering or replayed processing: %+v, %v; processed=%d", out.Decision, err, processed)
	}
}

func TestCheckedMissingInputsAreInternalFailures(t *testing.T) {
	item := checkedPolicyObservation("a", `true`)
	view, err := jsonsafe.Parse(item.Response.Answer.Result)
	if err != nil {
		t.Fatal(err)
	}
	for _, policy := range []ReadEngine{NewCheckedStrictEngine(nil, ""), NewCheckedMedianEngine(nil), NewCheckedLocalEngine(nil, "")} {
		for _, candidate := range []jsonsafe.Value{jsonsafe.Value{}, view} {
			out := policy.Process(context.Background(), rpc.Request{}, item, candidate, nil)
			if callSlotValue(out) != nil || out.Source.Answer.Interpretation.State != rpc.InterpretationInternalFailure || !errors.Is(out.Source.Answer.Interpretation.Cause, rpc.ErrInvalidOutcome) {
				t.Fatalf("missing processor/view was not internal: %+v", out)
			}
		}
		missing := []SlotObservation{{Source: SourceFacts(item)}}
		out, err := Resolve(policy, &Corroboration{}, false, missing)
		if !errors.Is(err, rpc.ErrInvalidCanonicalResult) || out.Decision.Status != rpc.Unknown || out.Decision.Adjudication.Reason != rpc.ReasonInternalFailure {
			t.Fatalf("missing saved result lost its internal cause: %+v, %v", out, err)
		}
	}
}

func TestCheckedCallOwnsRevertAndOrderedLocalSelection(t *testing.T) {
	processed := 0
	policy := NewCheckedCallEngine(func(view jsonsafe.Value) (ProcessedValue, error) {
		processed++
		return ProcessedValue{Key: "reverted|hex:0xaa"}, nil
	})
	item := checkedPolicyObservation("a", `null`)
	item.Response.Answer = rpc.ProtocolAnswer(rpctest.RPCErrorWithData(3, "execution reverted", json.RawMessage(`"0xAA"`), true))
	raw, err := item.Response.Candidate(true)
	if err != nil {
		t.Fatal(err)
	}
	view, err := jsonsafe.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	saved := policy.Process(context.Background(), rpc.Request{}, item, view, nil)
	if callSlotValue(saved) == nil {
		t.Fatalf("revert refused: %+v", saved.Source)
	}
	want := bytes.Clone(raw)
	for i := range raw {
		raw[i] = ' '
	}
	if !bytes.Equal(callSlotValue(saved).value, want) || string(callSlotValue(saved).dataRaw) != `"0xAA"` {
		t.Fatal("saved revert aliases the borrowed view or lost data spelling")
	}
	later := checkedPolicyObservation("b", `true`)
	later.Response.Answer.Interpretation = rpc.Interpretation{State: rpc.InterpretationInternalFailure, Cause: rpc.ErrInvalidOutcome}
	lateFailure := SlotObservation{Source: SourceFacts(later)}
	for _, forwarded := range []bool{false, true} {
		resolve := func(items []SlotObservation) (Outcome, error) {
			return resolveLocalCall(Corroboration{}, items, true, false, true)
		}
		wantStatus := rpc.Selected
		if forwarded {
			resolve = func(items []SlotObservation) (Outcome, error) {
				return resolveLocalCall(Corroboration{Mode: rpc.CorroborationForwarded}, items, false, true, true)
			}
			wantStatus = rpc.Forwarded
		}
		out, err := resolve([]SlotObservation{saved, lateFailure})
		if err != nil || out.Decision.Status != wantStatus || !bytes.Equal(out.Decision.Value, want) || out.Decision.Revert == nil || out.Decision.Revert.Code != 3 || out.Decision.Revert.Message != "execution reverted" {
			t.Fatalf("later failure changed ordered selection/context: %+v, %v", out.Decision, err)
		}
		out, err = resolve([]SlotObservation{lateFailure, saved})
		if !errors.Is(err, rpc.ErrInvalidOutcome) || out.Decision.Status != rpc.Unknown || out.Decision.Value != nil {
			t.Fatalf("earlier internal refusal was hidden: %+v, %v", out.Decision, err)
		}
		limited := checkedPolicyObservation("b", `true`)
		limited.Response.Answer.Interpretation = rpc.Interpretation{State: rpc.InterpretationRejected, Cause: rpc.ErrMemoryBudget}
		out, err = resolve([]SlotObservation{{Source: SourceFacts(limited)}, saved})
		if !errors.Is(err, rpc.ErrMemoryBudget) || out.Decision.Adjudication.Reason != rpc.ReasonResourceLimit || out.Decision.Value != nil {
			t.Fatalf("earlier resource refusal was hidden: %+v, %v", out.Decision, err)
		}
	}
	if processed != 1 {
		t.Fatalf("saved selection replayed processing %d times", processed)
	}
}

func TestCheckedCallStandaloneUsesCheckedKernel(t *testing.T) {
	processed := 0
	policy := NewCheckedCallEngine(func(view jsonsafe.Value) (ProcessedValue, error) {
		processed++
		return ProcessedValue{Key: "ok|0xaa", Canonical: bytes.Clone(view.Raw())}, nil
	})
	out, err := ResolveObservations(context.Background(), policy, nil, false, rpc.Request{}, []rpc.Observation{checkedPolicyObservation("a", `"0xaa"`)})
	if err != nil || out.Decision.Status != rpc.Selected || string(out.Decision.Value) != `"0xaa"` || processed != 1 {
		t.Fatalf("raw entry bypassed or replayed checked processing: %+v, %v; processed=%d", out.Decision, err, processed)
	}
	out, err = ResolveObservations(context.Background(), policy, nil, false, rpc.Request{}, []rpc.Observation{checkedPolicyObservation("a", `{"x":1,"x":2}`)})
	verdict, _ := out.VerdictFor("a")
	if !errors.Is(err, rpc.ErrNoValidResponse) || !errors.Is(verdict.Method.Cause, jsonsafe.ErrDuplicateKey) || processed != 1 {
		t.Fatalf("raw candidate escaped whole-value safety: %+v, %v; processed=%d", out, err, processed)
	}
}

func TestCheckedLocalStandaloneStopsBeforeLaterProcessing(t *testing.T) {
	processed := 0
	policy := NewCheckedLocalEngine(func(view jsonsafe.Value) (ProcessedValue, error) {
		processed++
		return ProcessedValue{Key: "local", Canonical: bytes.Clone(view.Raw())}, nil
	}, "")
	items := []rpc.Observation{checkedPolicyObservation("a", `true`), checkedPolicyObservation("b", `{"bad":1,"bad":2}`)}
	out, err := ResolveObservations(context.Background(), policy, nil, false, rpc.Request{}, items)
	if err != nil || out.Decision.Status != rpc.Selected || string(out.Decision.Value) != "true" || out.Decision.Adjudication.Basis != 2 || processed != 1 {
		t.Fatalf("local raw entry inspected later material or replayed processing: %+v, %v; processed=%d", out.Decision, err, processed)
	}
}

func TestCheckedCallMissingViewAndSavedResultAreInternal(t *testing.T) {
	policy := NewCheckedCallEngine(nil)
	item := checkedPolicyObservation("a", `true`)
	saved := policy.Process(context.Background(), rpc.Request{}, item, jsonsafe.Value{}, nil)
	if callSlotValue(saved) != nil || saved.Source.Answer.Interpretation.State != rpc.InterpretationInternalFailure || !errors.Is(saved.Source.Answer.Interpretation.Cause, rpc.ErrInvalidOutcome) {
		t.Fatalf("missing call view was not internal: %+v", saved)
	}
	out, err := resolveLocalCall(Corroboration{}, []SlotObservation{{Source: SourceFacts(item)}}, true, false, true)
	if !errors.Is(err, rpc.ErrInvalidCanonicalResult) || out.Decision.Adjudication.Reason != rpc.ReasonInternalFailure || out.Decision.Value != nil {
		t.Fatalf("missing saved call result was silently skipped: %+v, %v", out, err)
	}
}

func TestCheckedPoliciesPreserveUnavailableSourceCauses(t *testing.T) {
	process := func(view jsonsafe.Value) (ProcessedValue, error) {
		return ProcessedValue{Key: "1", Canonical: bytes.Clone(view.Raw())}, nil
	}
	protocol := checkedPolicyObservation("protocol", `null`)
	protocol.Response.Answer = rpc.ProtocolAnswer(rpctest.RPCErrorWithData(-32000, "provider refusal", nil, false))
	exchange := checkedPolicyObservation("exchange", `null`)
	exchange.Response = rpc.Response{Exchange: rpc.Exchange{Cause: errors.New("connection failed")}}
	rejected := checkedPolicyObservation("rejected", `true`)
	rejected.Response.Answer.Interpretation = rpc.Interpretation{State: rpc.InterpretationRejected, Cause: rpc.ErrMalformedResponse}
	excluded := checkedPolicyObservation("excluded", `true`)
	excluded.Response.Answer.Interpretation = rpc.Interpretation{State: rpc.InterpretationExcluded, Cause: errors.New("outside candidate domain")}
	for _, tc := range []struct {
		name   string
		policy ReadEngine
	}{
		{"strict", NewCheckedStrictEngine(process, "")},
		{"median", NewCheckedMedianEngine(process)},
		{"local", NewCheckedLocalEngine(process, "")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			policy := tc.policy
			for _, mixed := range []bool{false, true} {
				observations := []rpc.Observation{protocol}
				if mixed {
					observations = append(observations, exchange, rejected, excluded)
				}
				// Admission need not invoke a method processor for a source
				// already unavailable at the response boundary.
				items := make([]SlotObservation, 0, len(observations)+5)
				for _, item := range observations {
					items = append(items, SlotObservation{Source: SourceFacts(item)})
				}
				out, err := Resolve(policy, &Corroboration{}, false, items)
				if !errors.Is(err, rpc.ErrNoValidResponse) || errors.Is(err, rpc.ErrInvalidCanonicalResult) || out.Decision.Status != rpc.Unknown || out.Decision.Value != nil || out.Decision.Adjudication.Reason != rpc.ReasonNoCandidate {
					t.Fatalf("mixed=%v: unavailable source became internal failure: %+v, %v", mixed, out.Decision, err)
				}
				if err := out.ValidateSources(sourceFactsFromSlots(items)); err != nil {
					t.Fatalf("mixed=%v: lost source facts: %v", mixed, err)
				}
				if _, err := policy.Evaluate(&Corroboration{}, items); !errors.Is(err, rpc.ErrNoValidResponse) {
					t.Fatalf("mixed=%v: evaluation changed refusal class: %v", mixed, err)
				}
				if _, err := ResolveObservations(context.Background(), tc.policy, nil, false, rpc.Request{}, observations); !errors.Is(err, rpc.ErrNoValidResponse) {
					t.Fatalf("mixed=%v: standalone entry changed refusal class: %v", mixed, err)
				}
				for _, id := range []string{"valid-a", "valid-b", "valid-c", "valid-d", "valid-e"} {
					item := checkedPolicyObservation(id, `"0x1"`)
					view, err := jsonsafe.Parse(item.Response.Answer.Result)
					if err != nil {
						t.Fatal(err)
					}
					items = append(items, policy.Process(context.Background(), rpc.Request{}, item, view, nil))
				}
				out, err = Resolve(policy, &Corroboration{}, false, items)
				if err != nil || string(out.Decision.Value) != `"0x1"` || out.Decision.Adjudication.Reason != rpc.ReasonAccepted {
					t.Fatalf("mixed=%v: unavailable sources hid usable candidates: %+v, %v", mixed, out.Decision, err)
				}
				if err := out.ValidateSources(sourceFactsFromSlots(items)); err != nil {
					t.Fatalf("mixed=%v: successful selection lost source facts: %v", mixed, err)
				}
			}
		})
	}
}

func TestCheckedStrictExcludesProtocolErrors(t *testing.T) {
	item := checkedPolicyObservation("protocol", `null`)
	item.Response.Answer = rpc.ProtocolAnswer(rpctest.RPCErrorWithData(-32000, "provider refusal", nil, false))
	other := item
	other.Source = src()
	processed := 0
	engine := NewCheckedStrictEngine(func(view jsonsafe.Value) (ProcessedValue, error) {
		processed++
		return ProcessedValue{Canonical: bytes.Clone(view.Raw())}, nil
	}, RuleCompareObject)
	items := processSlots([]rpc.Observation{item, other}, engine)
	if _, err := engine.Evaluate(nil, items); engine.AcceptsProtocolError() || !errors.Is(err, rpc.ErrNoValidResponse) || processed != 0 {
		t.Fatalf("protocol errors became candidates: processed=%d, err=%v", processed, err)
	}
	out, err := Resolve(engine, nil, false, items)
	if !errors.Is(err, rpc.ErrNoValidResponse) || out.Decision.Value != nil || len(out.Decision.Support) != 0 {
		t.Fatalf("matching protocol errors clustered: %+v, %v", out.Decision, err)
	}
	for _, slot := range items {
		verdict, ok := out.VerdictFor(slot.Source.Source.ID)
		var protocol rpc.ProtocolError
		if !ok || verdict.Kind != rpc.VerdictExcluded || !errors.As(verdict.Method.Cause, &protocol) || protocol.ErrorCode() != -32000 {
			t.Fatalf("lost protocol exclusion: %+v", verdict)
		}
	}
}
