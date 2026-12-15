package methods

import (
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/rpc"
)

func TestCallRevertForwardedPreservesSingleSourceOutcome(t *testing.T) {
	resolver := planResolver(t, MethodCall)
	for _, tc := range []struct {
		name    string
		data    string
		abstain bool
	}{
		{name: "missing", abstain: true},
		{name: "null", data: `null`, abstain: true},
		{name: "empty", data: `"0x"`},
		{name: "hex", data: `"0xDEAD"`},
		{name: "structured", data: `{"reason":"nope"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			first := rpcErrorObs("a", 3, "execution reverted", tc.data)
			obs := []rpc.Observation{
				first,
				{Source: rpc.SourceRef{ID: "b"}},
				{Source: rpc.SourceRef{ID: "c"}},
			}
			outcome, err := adjudication.ResolveObservations(t.Context(), resolver, &adjudication.Corroboration{Mode: rpc.CorroborationForwarded}, false, rpc.Request{}, obs)
			if err != nil {
				t.Fatalf("forwarded revert: %v", err)
			}
			if err := outcome.Validate(obs); err != nil {
				t.Fatal(err)
			}
			decision := outcome.Decision
			if decision.Status != rpc.Forwarded || decision.Adjudication.Basis != 3 || decision.Adjudication.Required != 1 || decision.Adjudication.Reason != rpc.ReasonAccepted {
				t.Fatalf("forwarded decision = %+v", decision)
			}
			// A forwarded revert preserves the selected source's envelope;
			// it makes no cross-source claim or data-quorum deletion.
			if string(decision.Value) != string(first.Response.Answer.RPCError.Raw()) || len(decision.DeletedFields) != 0 {
				t.Fatalf("value = %s, deleted = %v", decision.Value, decision.DeletedFields)
			}
			if decision.Revert == nil || decision.Revert.Code != 3 || decision.Revert.Message != "execution reverted" || decision.Representative != first.Source {
				t.Fatalf("revert context or representative changed: %+v", decision)
			}
			if !reflect.DeepEqual(decision.Support, []rpc.SourceRef{first.Source}) || len(decision.Reject) != 0 {
				t.Fatalf("support = %+v, reject = %+v", decision.Support, decision.Reject)
			}
			wantVerdicts := []adjudication.SourceVerdict{
				{Source: first.Source, Kind: rpc.VerdictSupported, Method: rpc.Interpretation{State: rpc.InterpretationValidated}},
				{Source: obs[1].Source, Kind: rpc.VerdictAbsent},
				{Source: obs[2].Source, Kind: rpc.VerdictAbsent},
			}
			if !reflect.DeepEqual(outcome.Verdicts, wantVerdicts) {
				t.Fatalf("verdicts = %+v, want %+v", outcome.Verdicts, wantVerdicts)
			}
			data := rpc.DimensionEvidence{Name: "data", Returned: !tc.abstain}
			if tc.abstain {
				data.Abstain = []rpc.SourceRef{first.Source}
			} else {
				data.Support = []rpc.SourceRef{first.Source}
			}
			wantDimensions := []rpc.DimensionEvidence{
				{Name: "execution", Support: []rpc.SourceRef{first.Source}, Returned: true},
				data,
			}
			if !reflect.DeepEqual(decision.Dimensions, wantDimensions) {
				t.Fatalf("dimensions = %+v, want %+v", decision.Dimensions, wantDimensions)
			}
		})
	}
}

func TestCallRevertOutcomeBySnapshot(t *testing.T) {
	engine := planResolver(t, MethodCall)
	success := []rpc.Observation{callSafetyResult("a", `"0x64"`), callSafetyResult("b", `"0x64"`)}
	reverted := []rpc.Observation{rpcErrorObs("a", 3, "execution reverted", `"0xdead"`), rpcErrorObs("b", -32000, "execution reverted", `"0xdead"`)}
	split := append(success, callSafetyResult("c", `"0x65"`))
	for _, tc := range []struct {
		name     string
		obs      []rpc.Observation
		snapshot *adjudication.Corroboration
		value    string
		cause    error
	}{
		{"success", success, nil, `"0x64"`, nil},
		{"reverted", reverted, nil, `{"data":"0xdead"}`, nil},
		{"corroborated-revert", reverted, &adjudication.Corroboration{Floor: 2}, `{"data":"0xdead"}`, nil},
		{"standalone-dissent", split, nil, `"0x64"`, rpc.ErrConflict},
		{"majority-dissent", split, &adjudication.Corroboration{}, `"0x64"`, nil},
		{"higher-floor", split, &adjudication.Corroboration{Floor: 3}, `"0x64"`, rpc.ErrConflict},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out, err := adjudication.ResolveObservations(t.Context(), engine, tc.snapshot, false, rpc.Request{Method: MethodCall}, tc.obs)
			wantStatus, wantReason := rpc.Corroborated, rpc.ReasonAccepted
			if tc.cause != nil {
				wantStatus, wantReason = rpc.Unknown, rpc.ReasonConflictingCandidates
			}
			d := out.Decision
			if !errors.Is(err, tc.cause) || d.Status != wantStatus || d.Adjudication.Reason != wantReason || string(d.Value) != tc.value {
				t.Fatalf("unexpected outcome %+v, %v", d, err)
			}
			if !reflect.DeepEqual(d.Support, []rpc.SourceRef{tc.obs[0].Source, tc.obs[1].Source}) || len(d.Reject) != len(tc.obs)-2 {
				t.Fatalf("wrong support or dissent: %+v", d)
			}
			for i, item := range tc.obs {
				want := rpc.VerdictSupported
				if i == 2 {
					want = rpc.VerdictDissented
				}
				verdict, ok := out.VerdictFor(item.Source.ID)
				if !ok || verdict.Kind != want || verdict.Method.State != rpc.InterpretationValidated {
					t.Fatalf("unexpected verdict for %s: %+v", item.Source.ID, verdict)
				}
			}
		})
	}
}

// TestCallRevertOutcomeClassifiesExecutionDimension pins the statement's
// dimension: the winning execution group supported, a losing group dissented,
// and an attempted but unusable source unusable with its own error. Verdicts
// cover every observation, ordered by source ID.
func TestCallRevertOutcomeClassifiesExecutionDimension(t *testing.T) {
	policy := planResolver(t, MethodCall)
	obs := []rpc.Observation{
		{Attempted: true, Source: rpc.SourceRef{Name: "c", ID: "c"}, Response: rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeCompleted}, Answer: rpc.Answer{Kind: rpc.AnswerResult, Result: json.RawMessage(`"0x64"`)}}},
		{Attempted: true, Source: rpc.SourceRef{Name: "a", ID: "a"}, Response: rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeCompleted}, Answer: rpc.Answer{Kind: rpc.AnswerResult, Result: json.RawMessage(`"0x64"`)}}},
		{Attempted: true, Source: rpc.SourceRef{Name: "b", ID: "b"}, Response: rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeCompleted}, Answer: rpc.Answer{Kind: rpc.AnswerResult, Result: json.RawMessage(`"0x65"`)}}},
		{Attempted: true, Source: rpc.SourceRef{Name: "d", ID: "d"}, Response: rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeStarted, Cause: errors.New("connection reset")}}},
	}
	outcome, resolveErr := adjudication.ResolveObservations(t.Context(), policy, nil, false, rpc.Request{Method: MethodCall}, obs)
	if !errors.Is(resolveErr, rpc.ErrConflict) {
		t.Fatalf("expected execution conflict, got %v", resolveErr)
	}
	want := []adjudication.SourceVerdict{
		{Source: rpc.SourceRef{Name: "a", ID: "a"}, Kind: rpc.VerdictSupported, Method: rpc.Interpretation{State: rpc.InterpretationValidated}},
		{Source: rpc.SourceRef{Name: "b", ID: "b"}, Kind: rpc.VerdictDissented, Method: rpc.Interpretation{State: rpc.InterpretationValidated}},
		{Source: rpc.SourceRef{Name: "c", ID: "c"}, Kind: rpc.VerdictSupported, Method: rpc.Interpretation{State: rpc.InterpretationValidated}},
		{Source: rpc.SourceRef{Name: "d", ID: "d"}, Kind: rpc.VerdictUnusable},
	}
	if !reflect.DeepEqual(outcome.Verdicts, want) {
		t.Fatalf("verdicts = %+v\nwant   %+v", outcome.Verdicts, want)
	}
}

// TestCallRevertOutcomeClassifiesDimensionOnConflict also holds when the
// execution groups disagree: the winner is still supported and the loser
// dissented, even though the resolution failed as a conflict.
func TestCallRevertOutcomeClassifiesDimensionOnConflict(t *testing.T) {
	policy := planResolver(t, MethodCall)
	obs := []rpc.Observation{
		{Attempted: true, Source: rpc.SourceRef{Name: "a", ID: "a"}, Response: rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeCompleted}, Answer: rpc.Answer{Kind: rpc.AnswerResult, Result: json.RawMessage(`"0x64"`)}}},
		{Attempted: true, Source: rpc.SourceRef{Name: "b", ID: "b"}, Response: rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeCompleted}, Answer: rpc.Answer{Kind: rpc.AnswerResult, Result: json.RawMessage(`"0x65"`)}}},
	}
	outcome, resolveErr := adjudication.ResolveObservations(t.Context(), policy, nil, false, rpc.Request{Method: MethodCall}, obs)
	if !errors.Is(resolveErr, rpc.ErrConflict) {
		t.Fatalf("expected execution conflict, got %v", resolveErr)
	}
	want := []adjudication.SourceVerdict{
		{Source: rpc.SourceRef{Name: "a", ID: "a"}, Kind: rpc.VerdictSupported, Method: rpc.Interpretation{State: rpc.InterpretationValidated}},
		{Source: rpc.SourceRef{Name: "b", ID: "b"}, Kind: rpc.VerdictDissented, Method: rpc.Interpretation{State: rpc.InterpretationValidated}},
	}
	if !reflect.DeepEqual(outcome.Verdicts, want) {
		t.Fatalf("verdicts = %+v\nwant   %+v", outcome.Verdicts, want)
	}
}

// TestCallRevertOutcomeKeepsDataAbstentionStates pins that the per-source
// statement does not erase the data dimension: a missing-data or null-data
// abstainer stays supported on execution and sits on the data dimension's
// abstain column, while concrete data keepers sit on its support column.
// Abstention is a usability fact about data only — it never demotes an
// execution answer — and missing/null stay distinct non-assertions.
func TestCallRevertOutcomeKeepsDataAbstentionStates(t *testing.T) {
	policy := planResolver(t, MethodCall)
	obs := []rpc.Observation{
		rpcErrorObs("a", 3, "execution reverted", `"0xdead"`),
		rpcErrorObs("b", -32000, "execution reverted", `"0xdead"`),
		rpcErrorObs("c", 3, "execution reverted", ``),
		rpcErrorObs("d", 3, "execution reverted", `null`),
	}
	outcome, err := adjudication.ResolveObservations(t.Context(), policy, nil, false, rpc.Request{Method: MethodCall}, obs)
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	for _, verdict := range outcome.Verdicts {
		if verdict.Kind != rpc.VerdictSupported {
			t.Fatalf("verdict for %s = %v, want supported: all four answers were execution-admissible", verdict.Source.ID, verdict.Kind)
		}
	}
	data, ok := callDataDimension(outcome.Decision)
	if !ok {
		t.Fatalf("no data dimension in %+v", outcome.Decision.Dimensions)
	}
	if !reflect.DeepEqual(dimensionIDs(data.Support), []string{"a", "b"}) {
		t.Fatalf("data asserters = %v, want a/b only", dimensionIDs(data.Support))
	}
	if !reflect.DeepEqual(dimensionIDs(data.Abstain), []string{"c", "d"}) {
		t.Fatalf("data abstainers = %v, want c/d only", dimensionIDs(data.Abstain))
	}
	// The data dimension stays in its returned state: the concrete cluster
	// holds the required floor of the four-voter basis.
	if !data.Returned {
		t.Fatal("data dimension did not return its concrete assertion")
	}
}

// TestCallRevertOutcomeWithheldDataStaysAbsent pins the other half: when the
// concrete data cluster misses quorum, the data stays withheld from Value,
// the abstainers remain on the data dimension's abstain column, and the
// execution verdicts keep every source supported — exactly as the
// corroborated revert with abstainers behaved before the outcome seam
// existed.
func TestCallRevertOutcomeWithheldDataStaysAbsent(t *testing.T) {
	policy := planResolver(t, MethodCall)
	obs := []rpc.Observation{
		rpcErrorObs("a", 3, "execution reverted", `"0xdead"`),
		rpcErrorObs("b", 3, "execution reverted", `"0xbeef"`),
		rpcErrorObs("c", 3, "execution reverted", ``),
	}
	outcome, err := adjudication.ResolveObservations(t.Context(), policy, nil, false, rpc.Request{Method: MethodCall}, obs)
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	if outcome.Decision.Status != rpc.Corroborated {
		t.Fatalf("status = %v, want a corroborated revert with withheld data", outcome.Decision.Status)
	}
	for _, verdict := range outcome.Verdicts {
		if verdict.Kind != rpc.VerdictSupported {
			t.Fatalf("verdict for %s = %v", verdict.Source.ID, verdict.Kind)
		}
	}
	value := string(outcome.Decision.Value)
	if strings.Contains(value, "0xdead") || strings.Contains(value, "0xbeef") {
		t.Fatalf("withheld data leaked into Value %s", value)
	}
	data, ok := callDataDimension(outcome.Decision)
	if !ok {
		t.Fatalf("no data dimension in %+v", outcome.Decision.Dimensions)
	}
	if data.Returned {
		t.Fatal("withheld data came back through the dimension statement")
	}
	if !reflect.DeepEqual(data.Abstain, []rpc.SourceRef{obs[2].Source}) {
		t.Fatalf("data abstainers = %+v, want %v", data.Abstain, obs[2].Source)
	}
}

func callDataDimension(decision rpc.Decision) (rpc.DimensionEvidence, bool) {
	for _, dim := range decision.Dimensions {
		if dim.Name == "data" {
			return dim, true
		}
	}
	return rpc.DimensionEvidence{}, false
}

func dimensionIDs(sources []rpc.SourceRef) []string {
	ids := make([]string, 0, len(sources))
	for _, source := range sources {
		ids = append(ids, source.ID)
	}
	return ids
}
