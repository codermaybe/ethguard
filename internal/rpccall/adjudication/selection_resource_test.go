package adjudication

import (
	"context"
	"encoding/json"
	"errors"
	"math/big"
	"testing"

	"github.com/codermaybe/ethguard/internal/sources/transport"
	"github.com/codermaybe/ethguard/rpc"
	"github.com/codermaybe/ethguard/rpctest"
)

func selectionResourceObservations(values ...string) []rpc.Observation {
	items := make([]rpc.Observation, len(values))
	for i, value := range values {
		raw, _ := json.Marshal(value)
		items[i] = obs(string(raw))
		items[i].Evidence = json.RawMessage(`"first-hand evidence"`)
		switch value {
		case "L":
			items[i].Response = rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeResponded, HTTPStatus: 200, Cause: &transport.BodyLimitError{Limit: 64, Source: transport.LocalMethodCap}}}
		case "U":
			items[i].Response = rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeStarted, Cause: errors.New("upstream failure")}}
		}
	}
	return items
}

func TestMedianResourcePossibleInterval(t *testing.T) {
	cases := []struct {
		name   string
		values []string
		reason rpc.DecisionReason
		value  string
	}{
		{"odd-low-duplicate", []string{"1", "1", "9", "L"}, rpc.ReasonAccepted, `"1"`},
		{"odd-high-duplicate", []string{"1", "9", "9", "L"}, rpc.ReasonResourceLimit, ""},
		{"even-equal", []string{"7", "7", "L"}, rpc.ReasonAccepted, `"7"`},
		{"even-distinct", []string{"1", "9", "L"}, rpc.ReasonResourceLimit, ""},
		{"even-fixed-center", []string{"1", "7", "7", "9", "L"}, rpc.ReasonAccepted, `"7"`},
		{"odd-distinct", []string{"1", "2", "3", "L"}, rpc.ReasonResourceLimit, ""},
		{"even-four-distinct", []string{"1", "2", "3", "4", "L"}, rpc.ReasonResourceLimit, ""},
		{"all-equal", []string{"2", "2", "2", "L"}, rpc.ReasonAccepted, `"2"`},
		{"different-minimum", []string{"1", "2", "2", "2", "L"}, rpc.ReasonAccepted, `"2"`},
		{"multiple-local-stable", []string{"L", "L", "7", "7", "7"}, rpc.ReasonAccepted, `"7"`},
		{"multiple-local-unstable", []string{"L", "L", "1", "7", "7"}, rpc.ReasonResourceLimit, ""},
		{"more-local-than-known", []string{"7", "L", "L"}, rpc.ReasonResourceLimit, ""},
		{"equal-local-and-known", []string{"7", "L"}, rpc.ReasonResourceLimit, ""},
		{"no-known", []string{"L", "U"}, rpc.ReasonResourceLimit, ""},
		{"all-local", []string{"L", "L"}, rpc.ReasonResourceLimit, ""},
		{"upstream-no-vote", []string{"7", "U", "junk"}, rpc.ReasonAccepted, `"7"`},
		{"upstream-only", []string{"U", "junk"}, rpc.ReasonNoCandidate, ""},
		{"negative-fixed", []string{"-5", "-5", "4", "L"}, rpc.ReasonAccepted, `"-5"`},
		{"negative-shifting", []string{"-5", "4", "4", "L"}, rpc.ReasonResourceLimit, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			items := selectionResourceObservations(tc.values...)
			o, err := ResolveObservations(context.Background(), NewMedianEngine(decimal), nil, false, rpc.Request{}, items)
			d := o.Decision
			if d.Adjudication.Reason != tc.reason || d.Adjudication.Basis != len(items) || d.Adjudication.Required != 1 || string(d.Value) != tc.value || errors.Is(err, rpc.ErrMemoryBudget) != (tc.reason == rpc.ReasonResourceLimit) || (err == nil) != (tc.reason == rpc.ReasonAccepted) {
				t.Fatalf("interval decision: %+v %v", o, err)
			}
			if tc.reason == rpc.ReasonAccepted && d.Status != rpc.Selected || tc.reason != rpc.ReasonAccepted && (d.Status != rpc.Unknown || d.Value != nil) {
				t.Fatal("selection status or rejected value changed")
			}
			if tc.reason == rpc.ReasonResourceLimit {
				var limit *transport.BodyLimitError
				if !errors.As(err, &limit) || !errors.Is(err, transport.ErrBodyTooLarge) || d.Provenance != nil {
					t.Fatalf("resource cause/material: %+v %v", d, err)
				}
			}
			if err := o.Validate(items); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestMedianResourceKeepsActualRepresentativeAndProcessingCauses(t *testing.T) {
	items := selectionResourceObservations("L", "+007", "7", "7")
	items[1].Evidence = json.RawMessage(`"actual-first"`)
	o, err := ResolveObservations(context.Background(), NewMedianEngine(decimal), nil, false, rpc.Request{}, items)
	if err != nil || o.Decision.Status != rpc.Selected || string(o.Decision.Value) != `"+007"` || string(o.Decision.Provenance) != `"actual-first"` || o.Decision.Representative != items[1].Source {
		t.Fatalf("representative invented from local: %+v %v", o, err)
	}
	for _, stage := range []string{"normalize", "encode"} {
		t.Run(stage, func(t *testing.T) {
			local := &transport.BodyLimitError{Limit: 64, Source: transport.LocalMethodCap}
			normalize := func(raw json.RawMessage) (string, error) {
				key, err := decimal(raw)
				if stage == "normalize" && key == "large" {
					return "", local
				}
				return key, err
			}
			var options []MedianOption
			if stage == "encode" {
				options = append(options, WithMedianCanonical(func(raw json.RawMessage) (json.RawMessage, error) {
					key, err := decimal(raw)
					if err != nil {
						return nil, err
					}
					if key == "large" {
						return nil, local
					}
					return raw, nil
				}))
			}
			items := selectionResourceObservations("1", "2", "3", "large")
			o, err := ResolveObservations(context.Background(), NewMedianEngine(normalize, options...), nil, false, rpc.Request{}, items)
			if !errors.Is(err, local) || o.Decision.Adjudication.Reason != rpc.ReasonResourceLimit || o.Decision.Value != nil || o.Decision.Sources[3].Answer.Interpretation.State != rpc.InterpretationRejected {
				t.Fatalf("processing resource refusal lost: %+v %v", o, err)
			}
		})
	}
	canonical := func(raw json.RawMessage) (json.RawMessage, error) {
		key, err := decimal(raw)
		if err != nil {
			return nil, err
		}
		value, _ := new(big.Int).SetString(key, 10)
		return json.Marshal(value.String())
	}
	o, err = ResolveObservations(context.Background(), NewMedianEngine(decimal, WithMedianCanonical(canonical)), nil, false, rpc.Request{}, items)
	if err != nil || string(o.Decision.Value) != `"7"` || o.Decision.Representative != items[1].Source || string(o.Decision.Provenance) != `"actual-first"` {
		t.Fatalf("canonical selected evidence changed: %+v %v", o, err)
	}
}

func TestMedianResourceInternalPrecedesUnknownInterval(t *testing.T) {
	for _, processing := range []bool{false, true} {
		items := selectionResourceObservations("7", "07", "L")
		normalize := decimal
		var options []MedianOption
		if processing {
			normalize = func(raw json.RawMessage) (string, error) {
				key, err := decimal(raw)
				if key == "07" {
					return "", errors.Join(rpc.ErrInvalidOutcome, rpc.ErrMemoryBudget)
				}
				return key, err
			}
		} else {
			options = append(options, WithMedianCanonical(func(raw json.RawMessage) (json.RawMessage, error) { return raw, nil }))
		}
		o, err := ResolveObservations(context.Background(), NewMedianEngine(normalize, options...), nil, false, rpc.Request{}, items)
		if o.Decision.Adjudication.Reason != rpc.ReasonInternalFailure || o.Decision.Value != nil || !(errors.Is(err, rpc.ErrInvalidOutcome) || errors.Is(err, rpc.ErrInvalidCanonicalResult)) {
			t.Fatalf("internal failure lost: %+v %v", o, err)
		}
	}
}

func TestLocalResourceFirstUsableSelection(t *testing.T) {
	for _, pending := range []bool{false, true} {
		for _, tc := range []struct {
			values   []string
			reason   rpc.DecisionReason
			selected int
		}{
			{[]string{"L", "7"}, rpc.ReasonResourceLimit, -1},
			{[]string{"U", "L", "7"}, rpc.ReasonResourceLimit, -1},
			{[]string{"7", "L"}, rpc.ReasonAccepted, 0},
			{[]string{"U", "7", "L"}, rpc.ReasonAccepted, 1},
			{[]string{"L", "U"}, rpc.ReasonResourceLimit, -1},
			{[]string{"U", "junk"}, rpc.ReasonNoCandidate, -1},
		} {
			t.Run(tc.values[0]+"/"+tc.values[len(tc.values)-1]+map[bool]string{true: "/pending", false: "/local"}[pending], func(t *testing.T) {
				items := selectionResourceObservations(tc.values...)
				calls := 0
				normalize := func(raw json.RawMessage) (string, error) { calls++; return quantity(raw) }
				policy := NewLocalEngine(normalize)
				var o Outcome
				var err error
				if pending {
					o, err = ResolveObservations(t.Context(), policy, &Corroboration{}, true, rpc.Request{}, items)
				} else {
					o, err = ResolveObservations(context.Background(), policy, nil, false, rpc.Request{}, items)
				}
				if o.Decision.Adjudication.Reason != tc.reason || o.Decision.Adjudication.Basis != len(items) || o.Decision.Adjudication.Required != 1 || errors.Is(err, rpc.ErrMemoryBudget) != (tc.reason == rpc.ReasonResourceLimit) {
					t.Fatalf("first usable: %+v %v", o, err)
				}
				if tc.selected >= 0 {
					if o.Decision.Status != rpc.Selected || len(o.Decision.Support) != 1 || o.Decision.Support[0] != items[tc.selected].Source || string(o.Decision.Value) != `"7"` || calls != 1 {
						t.Fatalf("selection changed: %+v calls=%d", o, calls)
					}
				} else if o.Decision.Status != rpc.Unknown || o.Decision.Value != nil || len(o.Decision.Support) != 0 || tc.reason == rpc.ReasonResourceLimit && calls != 0 {
					t.Fatalf("front local processed later material: %+v calls=%d", o, calls)
				}
			})
		}
	}
}

func TestLocalResourceProcessingAndLegacyEncodeFailure(t *testing.T) {
	for _, stage := range []string{"normalize", "encode"} {
		for _, kind := range []string{"local", "internal", "ordinary"} {
			t.Run(stage+"/"+kind, func(t *testing.T) {
				cause := error(&transport.BodyLimitError{Limit: 64, Source: transport.LocalMethodCap})
				switch kind {
				case "internal":
					cause = errors.Join(rpc.ErrInvalidOutcome, cause)
				case "ordinary":
					cause = errors.New("ordinary failure")
				}
				processed := 0
				normalize := func(raw json.RawMessage) (string, error) {
					processed++
					key, err := decimal(raw)
					if stage == "normalize" && key == "large" {
						return "", cause
					}
					return key, err
				}
				encode := func(raw json.RawMessage) (json.RawMessage, error) {
					key, err := decimal(raw)
					if err != nil {
						return nil, err
					}
					if stage == "encode" && key == "large" {
						return nil, cause
					}
					return raw, nil
				}
				o, err := ResolveObservations(context.Background(), NewLocalEngine(normalize, WithLocalCanonical(encode)), nil, false, rpc.Request{}, selectionResourceObservations("large", "7"))
				if kind == "ordinary" && stage == "normalize" {
					if err != nil || processed != 2 || string(o.Decision.Value) != `"7"` {
						t.Fatal("ordinary normalize no longer skips")
					}
					return
				}
				if !errors.Is(err, cause) || processed != 1 || o.Decision.Value != nil || o.Decision.Status != rpc.Unknown || len(o.Decision.Support) != 0 {
					t.Fatalf("processing failure changed: %+v %v calls=%d", o, err, processed)
				}
				reason := rpc.ReasonResourceLimit
				if kind == "internal" {
					reason = rpc.ReasonInternalFailure
				}
				if kind == "ordinary" {
					reason = rpc.ReasonNoCandidate
				}
				if o.Decision.Adjudication.Reason != reason {
					t.Fatalf("wrong failure reason: %+v", o)
				}
			})
		}
	}
	// A pending revert still uses the method's raw single-source surface.
	protocol := selectionResourceObservations("U")
	protocol[0].Response = rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeCompleted}, Answer: rpc.ProtocolAnswer(rpctest.RPCErrorWithData(3, "execution reverted", json.RawMessage(`"0xaa"`), true))}
	policy := NewCallRevertEngine(resourceCallNormalize, WithRPCErrorBodies())
	o, err := ResolveObservations(t.Context(), policy, &Corroboration{}, true, rpc.Request{}, protocol)
	var body map[string]json.RawMessage
	if err != nil || o.Decision.Status != rpc.Selected || json.Unmarshal(o.Decision.Value, &body) != nil || body["code"] == nil || body["message"] == nil || body["data"] == nil {
		t.Fatalf("pending revert surface changed: %+v %v", o, err)
	}
}

func TestSelectionResourceDoesNotPromoteExcludedProtocolCause(t *testing.T) {
	for _, wrapped := range []error{rpc.ErrMemoryBudget, rpc.ErrInvalidOutcome} {
		for _, median := range []bool{false, true} {
			items := selectionResourceObservations("7", "7")
			items[0].Response = rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeCompleted}, Answer: rpc.ProtocolAnswer(resourceProtocolError{wrapped})}
			resolver := NewLocalEngine(quantity)
			if median {
				resolver = NewMedianEngine(decimal)
			}
			o, err := ResolveObservations(context.Background(), resolver, nil, false, rpc.Request{}, items)
			if err != nil || o.Decision.Status != rpc.Selected || string(o.Decision.Value) != `"7"` || o.Decision.Adjudication.Reason != rpc.ReasonAccepted || len(o.Decision.Support) != 1 || o.Decision.Support[0] != items[1].Source {
				t.Fatalf("excluded upstream protocol cause became local: median=%t %+v %v", median, o, err)
			}
		}
	}
}

func TestPendingResourceSavedInternalPrecedesFirstSelection(t *testing.T) {
	for _, firstLocal := range []bool{false, true} {
		items := selectionResourceObservations("7", "7")
		if firstLocal {
			items[0] = selectionResourceObservations("L")[0]
		}
		items[1].Response.Answer.Interpretation = rpc.Interpretation{State: rpc.InterpretationInternalFailure, Cause: rpc.ErrInvalidCanonicalResult}
		saved := make([]SlotObservation, len(items))
		for i, item := range items {
			var result CanonicalResult
			if i == 0 && !firstLocal {
				var err error
				result, err = NewCanonicalResult(item.Response.Answer.Result, item.Evidence)
				if err != nil {
					t.Fatal(err)
				}
			}
			var err error
			saved[i], err = NewCanonicalSlot(item, result)
			if err != nil {
				t.Fatal(err)
			}
		}
		o, err := resolveLocalCanonical(Corroboration{}, true, saved)
		if !errors.Is(err, rpc.ErrInvalidCanonicalResult) || errors.Is(err, rpc.ErrMemoryBudget) || o.Decision.Adjudication.Reason != rpc.ReasonInternalFailure || o.Decision.Value != nil || o.Decision.Status != rpc.Unknown {
			t.Fatalf("saved internal failure was hidden: %+v %v", o, err)
		}
	}
}

func TestMedianResourceNoLocalCanonicalFailureKeepsEvidence(t *testing.T) {
	items := selectionResourceObservations("7", "07")
	items[0].Evidence = json.RawMessage(`"original witness"`)
	o, err := ResolveObservations(context.Background(), NewMedianEngine(decimal, WithMedianCanonical(func(raw json.RawMessage) (json.RawMessage, error) { return raw, nil })), nil, false, rpc.Request{}, items)
	if !errors.Is(err, rpc.ErrInvalidCanonicalResult) || errors.Is(err, rpc.ErrMemoryBudget) || o.Decision.Status != rpc.Unknown || o.Decision.Value != nil || o.Decision.Representative != items[0].Source || string(o.Decision.Provenance) != `"original witness"` {
		t.Fatalf("ordinary canonical failure facts changed: %+v %v", o, err)
	}
	o.Decision.Provenance[1] = 'X'
	if string(items[0].Evidence) != `"original witness"` {
		t.Fatal("failed decision evidence aliases observation")
	}
}
