package adjudication

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/codermaybe/ethguard/internal/sources/transport"
	"github.com/codermaybe/ethguard/rpc"
	"github.com/codermaybe/ethguard/rpctest"
)

func resourceCallNormalize(raw json.RawMessage) (string, error) {
	var scalar string
	if json.Unmarshal(raw, &scalar) == nil {
		return "ok|" + strings.ToLower(scalar), nil
	}
	var envelope map[string]json.RawMessage
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return "", err
	}
	data, present := envelope["data"]
	if !present {
		return "reverted|missing", nil
	}
	key, err := rpc.CanonicalJSON(data)
	return "reverted|" + key, err
}

// x/y/e assert concrete revert data; -/n abstain (missing/null), S/T are
// distinct successes, L is a local cap, U an upstream fault and ? an absent slot.
func resourceCallObservations(pattern string) []rpc.Observation {
	items := resourceObservations(pattern)
	for i, kind := range pattern {
		item := &items[i]
		item.Evidence = json.RawMessage(fmt.Sprintf("%q", item.Source.ID))
		switch kind {
		case '?':
			*item = rpc.Observation{Source: item.Source}
		case 'L', 'U':
			continue
		case 'S', 'T':
			item.Response.Answer.Result = json.RawMessage(fmt.Sprintf(`"0x%02x"`, int(kind)))
		default:
			var data string
			switch kind {
			case 'x':
				data = `"0xaa"`
			case 'y':
				data = `"0xbb"`
			case 'e':
				data = `"0x"`
			case 'n':
				data = `null`
			}
			item.Response.Answer = rpc.ProtocolAnswer(rpctest.RPCErrorWithData(3, "revert-"+item.Source.ID, json.RawMessage(data), kind != '-'))
		}
	}
	return items
}

func TestCallResourceMatrixRawSavedAndEvaluate(t *testing.T) {
	cases := []struct {
		pattern        string
		mode           rpc.CorroborationMode
		reason         rpc.DecisionReason
		dataReturned   bool
		value          string
		representative int
		execution      bool
	}{
		{"nyxS?", rpc.CorroborationMajority, rpc.ReasonAccepted, false, `{}`, 2, true},
		{"xx-UL", rpc.CorroborationMajority, rpc.ReasonResourceLimit, false, "", 0, true},
		{"xx-UU", rpc.CorroborationMajority, rpc.ReasonAccepted, false, `{}`, 0, true},
		{"xxxUL", rpc.CorroborationMajority, rpc.ReasonAccepted, true, `{"data":"0xaa"}`, 0, true},
		{"xy-UL", rpc.CorroborationMajority, rpc.ReasonAccepted, false, `{}`, 0, true},
		{"---LL", rpc.CorroborationMajority, rpc.ReasonAccepted, false, `{}`, 0, true},
		{"xxSLU", rpc.CorroborationMajority, rpc.ReasonResourceLimit, false, "", 0, false},
		{"xSLUU", rpc.CorroborationMajority, rpc.ReasonConflictingCandidates, false, "", 1, false},
		{"SSSxL", rpc.CorroborationMajority, rpc.ReasonAccepted, false, `"0x53"`, 0, true},
		{"eeenL", rpc.CorroborationMajority, rpc.ReasonAccepted, true, `{"data":"0x"}`, 0, true},
		{"-Lxxx", rpc.CorroborationMajority, rpc.ReasonAccepted, true, `{"data":"0xaa"}`, 2, true},
		{"-nyyL", rpc.CorroborationMajority, rpc.ReasonResourceLimit, false, "", 2, true},
		{"xxnnL", rpc.CorroborationMajority, rpc.ReasonResourceLimit, false, "", 0, true},
		{"xxxxL", rpc.CorroborationUnanimity, rpc.ReasonResourceLimit, false, "", 0, false},
		{"xxxSL", rpc.CorroborationUnanimity, rpc.ReasonConflictingCandidates, false, "", 0, false},
		{"xxxyU", rpc.CorroborationUnanimity, rpc.ReasonAccepted, false, `{}`, 0, true},
		{"xxxyL", rpc.CorroborationUnanimity, rpc.ReasonResourceLimit, false, "", 0, false},
		{"LUUUU", rpc.CorroborationMajority, rpc.ReasonResourceLimit, false, "", -1, false},
		{"LLLLL", rpc.CorroborationMajority, rpc.ReasonResourceLimit, false, "", -1, false},
		{"xxx-LUU", rpc.CorroborationMajority, rpc.ReasonResourceLimit, false, "", 0, true},
		{"xxxxLUU", rpc.CorroborationMajority, rpc.ReasonAccepted, true, `{"data":"0xaa"}`, 0, true},
	}
	for _, tc := range cases {
		t.Run(fmt.Sprintf("%s/%d", tc.pattern, tc.mode), func(t *testing.T) {
			normalized, encoded := 0, 0
			resolver := NewCallRevertEngine(func(raw json.RawMessage) (string, error) { normalized++; return resourceCallNormalize(raw) }, WithRPCErrorBodies(), WithCanonicalValue(func(raw json.RawMessage) (json.RawMessage, error) {
				encoded++
				var scalar string
				if json.Unmarshal(raw, &scalar) != nil {
					return nil, rpc.ErrNotCanonicalScalar
				}
				return json.Marshal(strings.ToLower(scalar))
			}))
			items := resourceCallObservations(tc.pattern)
			savedResolver := resolver.(callRevertFunc)
			saved := make([]SlotObservation, len(items))
			for i, item := range items {
				saved[i] = processCall(savedResolver, item)
			}
			beforeNormalize, beforeEncode := normalized, encoded
			c := Corroboration{Mode: tc.mode, Floor: 2}
			var evaluated rpc.Decision
			for range 3 {
				var err error
				evaluated, err = savedResolver.Evaluate(&c, saved)
				checkCallResourceDecision(t, tc.reason, tc.dataReturned, tc.execution, evaluated, err)
				if evaluated.Value != nil || evaluated.Provenance != nil || evaluated.Revert != nil || len(evaluated.DeletedFields) != 0 {
					t.Fatalf("evaluation constructed material: %+v", evaluated)
				}
			}
			judged, judgeErr := savedResolver.Judge(&c, false, saved)
			checkCallResourceDecision(t, tc.reason, tc.dataReturned, tc.execution, judged.Decision, judgeErr)
			vote := judged.Decision
			vote.Value, vote.Provenance, vote.Revert, vote.DeletedFields = nil, nil, nil, nil
			if !reflect.DeepEqual(evaluated, vote) {
				t.Fatalf("evaluation and judgment disagree: %+v / %+v", evaluated, vote)
			}
			if tc.pattern == "nyxS?" {
				for i, kind := range []rpc.VerdictKind{rpc.VerdictSupported, rpc.VerdictSupported, rpc.VerdictSupported, rpc.VerdictDissented, rpc.VerdictAbsent} {
					if v, ok := judged.VerdictFor(items[i].Source.ID); !ok || v.Kind != kind {
						t.Fatalf("source %d: got %+v, want %v", i, v, kind)
					}
				}
			}
			final, finalErr := Resolve(savedResolver, &c, false, saved)
			if normalized != beforeNormalize || encoded != beforeEncode {
				t.Fatal("saved query replayed processing hooks")
			}
			raw, rawErr := ResolveObservations(context.Background(), resolver, &c, false, rpc.Request{}, items)
			for _, run := range []struct {
				name    string
				outcome Outcome
				err     error
			}{{"raw", raw, rawErr}, {"saved", final, finalErr}} {
				d := run.outcome.Decision
				checkCallResourceDecision(t, tc.reason, tc.dataReturned, tc.execution, d, run.err)
				if string(d.Value) != tc.value || d.Adjudication.Basis != len(items) || d.Adjudication.Required != len(items)/2+1 || !reflect.DeepEqual(d.Dimensions, evaluated.Dimensions) {
					t.Fatalf("%s: projection or frozen threshold changed: %+v", run.name, d)
				}
				if tc.representative >= 0 && d.Representative != items[tc.representative].Source {
					t.Fatalf("%s: changed representative: %+v", run.name, d)
				}
				if tc.reason == rpc.ReasonAccepted {
					if d.Revert != nil && d.Revert.Message != "revert-"+d.Representative.ID {
						t.Fatal("revert context borrowed another source")
					}
					if tc.dataReturned && string(d.Provenance) != fmt.Sprintf("%q", d.Representative.ID) {
						t.Fatal("published data spliced provenance")
					}
				}
				if err := run.outcome.ValidateSources(sourceFacts(items)); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}

func checkCallResourceDecision(t *testing.T, reason rpc.DecisionReason, dataReturned, execution bool, d rpc.Decision, err error) {
	t.Helper()
	if d.Adjudication.Reason != reason || errors.Is(err, rpc.ErrMemoryBudget) != (reason == rpc.ReasonResourceLimit) || errors.Is(err, rpc.ErrConflict) != (reason == rpc.ReasonConflictingCandidates) || (err == nil) != (reason == rpc.ReasonAccepted) {
		t.Fatalf("decision/error: %+v %v want=%v", d, err, reason)
	}
	if reason != rpc.ReasonAccepted && (d.Status != rpc.Unknown || d.Value != nil) {
		t.Fatal("resource-sensitive failure committed business material")
	}
	if reason == rpc.ReasonResourceLimit {
		var limit *transport.BodyLimitError
		if !errors.As(err, &limit) || !errors.Is(err, transport.ErrBodyTooLarge) || limit.Source != transport.LocalMethodCap {
			t.Fatalf("original local error lost: %v", err)
		}
	}
	if execution {
		if len(d.Dimensions) < 1 || !d.Dimensions[0].Returned {
			t.Fatalf("stable execution facts lost: %+v", d.Dimensions)
		}
	} else if len(d.Dimensions) > 0 && d.Dimensions[0].Returned {
		t.Fatal("unknown execution was published")
	}
	if len(d.Dimensions) > 1 && d.Dimensions[1].Returned != dataReturned {
		t.Fatalf("data publication changed: %+v", d.Dimensions)
	}
}

func TestCallResourceDirectAndForwardedKeepOriginalRules(t *testing.T) {
	for _, tc := range []struct {
		pattern string
		forward bool
		reason  rpc.DecisionReason
	}{{"xLUUU", false, rpc.ReasonResourceLimit}, {"xx--L", false, rpc.ReasonResourceLimit}, {"xSLUU", false, rpc.ReasonConflictingCandidates}, {"xUUUU", false, rpc.ReasonAccepted}, {"xLUUU", true, rpc.ReasonAccepted}, {"LUUUU", true, rpc.ReasonResourceLimit}} {
		t.Run(fmt.Sprintf("%s/%t", tc.pattern, tc.forward), func(t *testing.T) {
			p := NewCallRevertEngine(resourceCallNormalize, WithRPCErrorBodies())
			items := resourceCallObservations(tc.pattern)
			var o Outcome
			var err error
			if tc.forward {
				o, err = ResolveObservations(context.Background(), p, &Corroboration{Mode: rpc.CorroborationForwarded}, false, rpc.Request{}, items)
			} else {
				o, err = ResolveObservations(context.Background(), p, nil, false, rpc.Request{}, items)
			}
			if o.Decision.Adjudication.Required != 1 || o.Decision.Adjudication.Reason != tc.reason || errors.Is(err, rpc.ErrMemoryBudget) != (tc.reason == rpc.ReasonResourceLimit) {
				t.Fatalf("original rule changed: %+v %v", o, err)
			}
			if tc.reason != rpc.ReasonAccepted && o.Decision.Value != nil {
				t.Fatal("rejection material copied")
			}
			if tc.forward && tc.reason == rpc.ReasonAccepted && (o.Decision.Status != rpc.Forwarded || len(o.Decision.Dimensions) != 2 || !o.Decision.Dimensions[1].Returned) {
				t.Fatal("single-source forwarded data projection changed")
			}
		})
	}
}

func TestCallResourceDataSensitivityUsesThresholdAndKnownSplits(t *testing.T) {
	// This checks the pure data boundary; whole-call execution may already have
	// rejected these hypothetical unknown counts before reaching data projection.
	group := func(n int) []callAnswer { return make([]callAnswer, n) }
	for _, tc := range []struct {
		mode                   rpc.CorroborationMode
		n, known, other, local int
		want                   bool
	}{
		{rpc.CorroborationMajority, 7, 3, 0, 1, true},
		{rpc.CorroborationMajority, 7, 4, 0, 1, false},
		{rpc.CorroborationMajority, 7, 0, 0, 4, true},
		{rpc.CorroborationMajority, 7, 1, 1, 2, false},
		{rpc.CorroborationUnanimity, 5, 3, 1, 1, false},
		{rpc.CorroborationUnanimity, 5, 3, 0, 1, true},
	} {
		var ranked [][]callAnswer
		if tc.known > 0 {
			ranked = append(ranked, group(tc.known))
		}
		if tc.other > 0 {
			ranked = append(ranked, group(tc.other))
		}
		if got := revertDataResourceSensitive(Corroboration{Mode: tc.mode, Floor: 2}, false, tc.n, ranked, tc.local); got != tc.want {
			t.Fatalf("case %+v got=%t", tc, got)
		}
	}
}

func TestCallResourceNoLocalEmptyAndIdentityKeepLegacyRequired(t *testing.T) {
	for _, forward := range []bool{false, true} {
		for _, identityError := range []bool{false, true} {
			items := resourceCallObservations("UUUUU")
			if identityError {
				items[0].Source.ID = ""
			}
			resolver := NewCallRevertEngine(resourceCallNormalize, WithRPCErrorBodies())
			var o Outcome
			var err error
			if forward {
				o, err = ResolveObservations(context.Background(), resolver, &Corroboration{Mode: rpc.CorroborationForwarded}, false, rpc.Request{}, items)
			} else {
				o, err = ResolveObservations(context.Background(), resolver, nil, false, rpc.Request{}, items)
			}
			if err == nil || o.Decision.Adjudication.Required != 3 || errors.Is(err, rpc.ErrMemoryBudget) {
				t.Fatalf("legacy empty/identity facts changed: forward=%t identity=%t %+v %v", forward, identityError, o, err)
			}
		}
	}
}

func TestCallResourceProcessingRefusalsAndInternalPriority(t *testing.T) {
	for _, internal := range []bool{false, true} {
		local := &transport.BodyLimitError{Limit: 64, Source: transport.LocalMethodCap}
		processingErr := error(local)
		if internal {
			processingErr = errors.Join(rpc.ErrInvalidOutcome, local)
		}
		items := resourceCallObservations("xxxxS")
		resolver := NewCallRevertEngine(func(raw json.RawMessage) (string, error) {
			if string(raw) == `"0x53"` {
				return "", processingErr
			}
			return resourceCallNormalize(raw)
		}, WithRPCErrorBodies())
		c := Corroboration{Mode: rpc.CorroborationUnanimity, Floor: 2}
		raw, rawErr := ResolveObservations(context.Background(), resolver, &c, false, rpc.Request{}, items)
		savedResolver := resolver.(callRevertFunc)
		saved := make([]SlotObservation, len(items))
		for i, item := range items {
			saved[i] = processCall(savedResolver, item)
		}
		evaluated, evalErr := savedResolver.Evaluate(&c, saved)
		judged, judgeErr := savedResolver.Judge(&c, false, saved)
		if !reflect.DeepEqual(evaluated, judged.Decision) || !errors.Is(evalErr, processingErr) || !errors.Is(judgeErr, processingErr) {
			t.Fatalf("refusal changed between evaluation and judgment: %+v %v / %+v %v", evaluated, evalErr, judged.Decision, judgeErr)
		}
		final, finalErr := Resolve(savedResolver, &c, false, saved)
		for _, run := range []struct {
			outcome Outcome
			err     error
		}{{raw, rawErr}, {final, finalErr}} {
			reason := rpc.ReasonResourceLimit
			if internal {
				reason = rpc.ReasonInternalFailure
			}
			if run.outcome.Decision.Adjudication.Reason != reason || run.outcome.Decision.Value != nil || !errors.Is(run.err, processingErr) || errors.Is(run.err, rpc.ErrInvalidOutcome) != internal {
				t.Fatalf("processing refusal: %+v %v", run.outcome, run.err)
			}
		}
	}
}
