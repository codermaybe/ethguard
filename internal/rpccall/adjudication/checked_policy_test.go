package adjudication

import (
	"bytes"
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
	policy := Strict(func(json.RawMessage) (string, error) {
		t.Fatal("checked standalone resolution called the raw normalizer")
		return "", nil
	}, WithCanonicalValue(func(json.RawMessage) (json.RawMessage, error) {
		t.Fatal("checked standalone resolution called the raw encoder")
		return nil, nil
	}), WithCheckedProcessing(func(view jsonsafe.Value) (ProcessedValue, error) {
		processed++
		return ProcessedValue{Key: "1", Canonical: bytes.Clone(view.Raw())}, nil
	})).(strictFunc)
	items := []rpc.Observation{checkedPolicyObservation("a", `"0x1"`), checkedPolicyObservation("b", `"0x2"`)}
	out, err := policy.Resolve(items)
	if !errors.Is(err, rpc.ErrConflict) || out.Decision.Status != rpc.Unknown || len(out.Decision.Adjudication.Candidates) != 2 || processed != 2 {
		t.Fatalf("canonical bytes did not determine strict clusters: %+v, %v; processed=%d", out.Decision, err, processed)
	}
}

func TestCheckedMedianKeepsDecimalOrderingAndSavedFacts(t *testing.T) {
	processed := 0
	policy := Median(nil, WithMedianCheckedProcessing(func(view jsonsafe.Value) (ProcessedValue, error) {
		processed++
		key := "32"
		if string(view.Raw()) == `"0x1"` {
			key = "1"
		}
		return ProcessedValue{Key: key, Canonical: bytes.Clone(view.Raw())}, nil
	})).(medianFunc)
	items := rawCheckedObservations([]rpc.Observation{checkedPolicyObservation("a", `"0x20"`), checkedPolicyObservation("b", `"0x1"`)}, policy)
	for range 2 {
		decision, err := policy.EvaluateChecked(Corroboration{}, items)
		if err != nil || decision.Status != rpc.Selected || decision.Value != nil || decision.Provenance != nil {
			t.Fatalf("saved median evaluation constructed delivery or failed: %+v, %v", decision, err)
		}
	}
	out, err := policy.ResolveChecked(Corroboration{}, items)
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
	for _, policy := range []CheckedResolver{strictFunc{}, medianFunc{}, localFunc{}} {
		for _, candidate := range []jsonsafe.Value{jsonsafe.Value{}, view} {
			out := policy.ProcessChecked(item, candidate)
			if out.Result != nil || out.Source.Answer.Interpretation.State != rpc.InterpretationInternalFailure || !errors.Is(out.Source.Answer.Interpretation.Cause, rpc.ErrInvalidOutcome) {
				t.Fatalf("missing processor/view was not internal: %+v", out)
			}
		}
		missing := []CheckedObservation{{Source: SourceFacts(item)}}
		out, err := policy.ResolveChecked(Corroboration{}, missing)
		if !errors.Is(err, rpc.ErrInvalidCanonicalResult) || out.Decision.Status != rpc.Unknown || out.Decision.Adjudication.Reason != rpc.ReasonInternalFailure {
			t.Fatalf("missing saved result lost its internal cause: %+v, %v", out, err)
		}
	}
}

func TestCheckedCallOwnsRevertAndOrderedLocalSelection(t *testing.T) {
	processed := 0
	policy := NewCallRevertResolver(func(json.RawMessage) (string, error) {
		t.Fatal("checked call replayed raw normalization")
		return "", nil
	}, WithRPCErrorBodies(), WithCheckedProcessing(func(view jsonsafe.Value) (ProcessedValue, error) {
		processed++
		return ProcessedValue{Key: "reverted|hex:0xaa"}, nil
	})).(callRevertFunc)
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
	saved := policy.ProcessCallChecked(item, view)
	if saved.Result == nil {
		t.Fatalf("revert refused: %+v", saved.Source)
	}
	want := bytes.Clone(raw)
	for i := range raw {
		raw[i] = ' '
	}
	if !bytes.Equal(saved.Result.value, want) || string(saved.Result.dataRaw) != `"0xAA"` {
		t.Fatal("saved revert aliases the borrowed view or lost data spelling")
	}
	later := checkedPolicyObservation("b", `true`)
	later.Response.Answer.Interpretation = rpc.Interpretation{State: rpc.InterpretationInternalFailure, Cause: rpc.ErrInvalidOutcome}
	lateFailure := CallObservation{Source: SourceFacts(later)}
	for _, forwarded := range []bool{false, true} {
		resolve := ResolvePendingCall
		wantStatus := rpc.Selected
		if forwarded {
			resolve, wantStatus = ResolveForwardedCall, rpc.Forwarded
		}
		out, err := resolve([]CallObservation{saved, lateFailure})
		if err != nil || out.Decision.Status != wantStatus || !bytes.Equal(out.Decision.Value, want) || out.Decision.Revert == nil || out.Decision.Revert.Code != 3 || out.Decision.Revert.Message != "execution reverted" {
			t.Fatalf("later failure changed ordered selection/context: %+v, %v", out.Decision, err)
		}
		out, err = resolve([]CallObservation{lateFailure, saved})
		if !errors.Is(err, rpc.ErrInvalidOutcome) || out.Decision.Status != rpc.Unknown || out.Decision.Value != nil {
			t.Fatalf("earlier internal refusal was hidden: %+v, %v", out.Decision, err)
		}
		limited := checkedPolicyObservation("b", `true`)
		limited.Response.Answer.Interpretation = rpc.Interpretation{State: rpc.InterpretationRejected, Cause: rpc.ErrMemoryBudget}
		out, err = resolve([]CallObservation{{Source: SourceFacts(limited)}, saved})
		if !errors.Is(err, rpc.ErrMemoryBudget) || out.Decision.Adjudication.Reason != rpc.ReasonResourceLimit || out.Decision.Value != nil {
			t.Fatalf("earlier resource refusal was hidden: %+v, %v", out.Decision, err)
		}
	}
	if processed != 1 {
		t.Fatalf("saved selection replayed processing %d times", processed)
	}
}

func TestCheckedStrictEvaluationRejectsInconsistentObjectEncoding(t *testing.T) {
	policy := Strict(nil, WithCanonicalObject(func(raw json.RawMessage) (json.RawMessage, error) { return raw, nil }), WithCheckedProcessing(func(view jsonsafe.Value) (ProcessedValue, error) {
		return ProcessedValue{Key: "same-object", Canonical: bytes.Clone(view.Raw())}, nil
	})).(strictFunc)
	items := rawCheckedObservations([]rpc.Observation{checkedPolicyObservation("a", `{"x":1}`), checkedPolicyObservation("b", `{"x":2}`)}, policy)
	decision, err := policy.EvaluateChecked(Corroboration{Floor: 2}, items)
	if !errors.Is(err, rpc.ErrInvalidCanonicalResult) || decision.Status != rpc.Unknown || decision.Adjudication.Reason != rpc.ReasonInternalFailure || decision.Value != nil || decision.Provenance != nil {
		t.Fatalf("early evaluation accepted inconsistent object delivery: %+v, %v", decision, err)
	}
}

func TestCheckedCallStandaloneUsesCheckedKernel(t *testing.T) {
	processed := 0
	policy := NewCallRevertResolver(func(json.RawMessage) (string, error) {
		t.Fatal("checked standalone call invoked legacy normalization")
		return "", nil
	}, WithCanonicalValue(func(json.RawMessage) (json.RawMessage, error) {
		t.Fatal("checked standalone call invoked legacy encoding")
		return nil, nil
	}), WithCheckedProcessing(func(view jsonsafe.Value) (ProcessedValue, error) {
		processed++
		return ProcessedValue{Key: "ok|0xaa", Canonical: bytes.Clone(view.Raw())}, nil
	})).(callRevertFunc)
	out, err := policy.Resolve([]rpc.Observation{checkedPolicyObservation("a", `"0xaa"`)})
	if err != nil || out.Decision.Status != rpc.Selected || string(out.Decision.Value) != `"0xaa"` || processed != 1 {
		t.Fatalf("raw entry bypassed or replayed checked processing: %+v, %v; processed=%d", out.Decision, err, processed)
	}
	out, err = policy.Resolve([]rpc.Observation{checkedPolicyObservation("a", `{"x":1,"x":2}`)})
	verdict, _ := out.VerdictFor("a")
	if !errors.Is(err, rpc.ErrNoValidResponse) || !errors.Is(verdict.Method.Cause, jsonsafe.ErrDuplicateKey) || processed != 1 {
		t.Fatalf("raw candidate escaped whole-value safety: %+v, %v; processed=%d", out, err, processed)
	}
}

func TestCheckedLocalStandaloneStopsBeforeLaterProcessing(t *testing.T) {
	processed := 0
	policy := Local(nil, WithLocalCheckedProcessing(func(view jsonsafe.Value) (ProcessedValue, error) {
		processed++
		return ProcessedValue{Key: "local"}, nil
	}))
	items := []rpc.Observation{checkedPolicyObservation("a", `true`), checkedPolicyObservation("b", `{"bad":1,"bad":2}`)}
	out, err := policy.Resolve(items)
	if err != nil || out.Decision.Status != rpc.Selected || string(out.Decision.Value) != "true" || out.Decision.Adjudication.Basis != 2 || processed != 1 {
		t.Fatalf("local raw entry inspected later material or replayed processing: %+v, %v; processed=%d", out.Decision, err, processed)
	}
}

func TestCheckedCallMissingViewAndSavedResultAreInternal(t *testing.T) {
	policy := NewCallRevertResolver(nil).(callRevertFunc)
	item := checkedPolicyObservation("a", `true`)
	saved := policy.ProcessCallChecked(item, jsonsafe.Value{})
	if saved.Result != nil || saved.Source.Answer.Interpretation.State != rpc.InterpretationInternalFailure || !errors.Is(saved.Source.Answer.Interpretation.Cause, rpc.ErrInvalidOutcome) {
		t.Fatalf("missing call view was not internal: %+v", saved)
	}
	out, err := ResolvePendingCall([]CallObservation{{Source: SourceFacts(item)}})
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
		policy Resolver
	}{
		{"strict", Strict(nil, WithCheckedProcessing(process))},
		{"median", Median(nil, WithMedianCheckedProcessing(process))},
		{"local", Local(nil, WithLocalCheckedProcessing(process))},
	} {
		t.Run(tc.name, func(t *testing.T) {
			policy := CheckedResolverFor(tc.policy)
			for _, mixed := range []bool{false, true} {
				observations := []rpc.Observation{protocol}
				if mixed {
					observations = append(observations, exchange, rejected, excluded)
				}
				// Admission need not invoke a method processor for a source
				// already unavailable at the response boundary.
				items := make([]CheckedObservation, 0, len(observations)+5)
				for _, item := range observations {
					items = append(items, CheckedObservation{Source: SourceFacts(item)})
				}
				out, err := policy.ResolveChecked(Corroboration{}, items)
				if !errors.Is(err, rpc.ErrNoValidResponse) || errors.Is(err, rpc.ErrInvalidCanonicalResult) || out.Decision.Status != rpc.Unknown || out.Decision.Value != nil || out.Decision.Adjudication.Reason != rpc.ReasonNoCandidate {
					t.Fatalf("mixed=%v: unavailable source became internal failure: %+v, %v", mixed, out.Decision, err)
				}
				if err := out.ValidateSources(checkedSources(items)); err != nil {
					t.Fatalf("mixed=%v: lost source facts: %v", mixed, err)
				}
				if _, err := policy.EvaluateChecked(Corroboration{}, items); !errors.Is(err, rpc.ErrNoValidResponse) {
					t.Fatalf("mixed=%v: evaluation changed refusal class: %v", mixed, err)
				}
				if _, err := tc.policy.Resolve(observations); !errors.Is(err, rpc.ErrNoValidResponse) {
					t.Fatalf("mixed=%v: standalone entry changed refusal class: %v", mixed, err)
				}
				for _, id := range []string{"valid-a", "valid-b", "valid-c", "valid-d", "valid-e"} {
					item := checkedPolicyObservation(id, `"0x1"`)
					view, err := jsonsafe.Parse(item.Response.Answer.Result)
					if err != nil {
						t.Fatal(err)
					}
					items = append(items, policy.ProcessChecked(item, view))
				}
				out, err = policy.ResolveChecked(Corroboration{}, items)
				if err != nil || string(out.Decision.Value) != `"0x1"` || out.Decision.Adjudication.Reason != rpc.ReasonAccepted {
					t.Fatalf("mixed=%v: unavailable sources hid usable candidates: %+v, %v", mixed, out.Decision, err)
				}
				if err := out.ValidateSources(checkedSources(items)); err != nil {
					t.Fatalf("mixed=%v: successful selection lost source facts: %v", mixed, err)
				}
			}
		})
	}
}

func TestCheckedStrictIncludesProtocolOnlyWhenDeclared(t *testing.T) {
	item := checkedPolicyObservation("protocol", `null`)
	item.Response.Answer = rpc.ProtocolAnswer(rpctest.RPCErrorWithData(-32000, "provider refusal", nil, false))
	policy := Strict(nil, WithRPCErrorBodies(), WithCheckedProcessing(func(view jsonsafe.Value) (ProcessedValue, error) {
		return ProcessedValue{Key: "protocol", Canonical: bytes.Clone(view.Raw())}, nil
	}))
	out, err := policy.Resolve([]rpc.Observation{item})
	if err != nil || out.Decision.Status != rpc.Selected || len(out.Decision.Support) != 1 || !bytes.Contains(out.Decision.Value, []byte(`"message":"provider refusal"`)) {
		t.Fatalf("declared protocol candidate refused: %+v, %v", out.Decision, err)
	}
}
