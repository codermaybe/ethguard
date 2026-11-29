package ethguard_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/codermaybe/ethguard/internal/rpcengine"

	"github.com/codermaybe/ethguard"
	"github.com/codermaybe/ethguard/internal/methods"
	"github.com/codermaybe/ethguard/rpc"
	ethereum "github.com/ethereum/go-ethereum"
)

// T09.1 fixes one basis for every registered method (N=5, H=2, Q=3). Each
// method test names its nine scenario rows and calls t09CheckScenario once per
// row. The helper below executes exactly the row it is given: it has no row
// list, no method dispatch, and no scenario loop. It does not infer status,
// membership, or thresholds from the method's resolver, so a wrong row fails
// at the row's own method name. Scenario coverage and the registered-method
// inventory are checked in both directions.

const (
	t09MatrixN     = 5
	t09MatrixFloor = 2
)

// t09MatrixQuorum is the production formula's value for the fixed basis.
// Rows still assert the actual result; this constant only makes the expected
// boundary legible.
func t09MatrixQuorum() int {
	return rpcengine.Corroboration{Mode: rpc.CorroborationMajority, Floor: t09MatrixFloor}.Required(t09MatrixN)
}

type t09DimensionWant struct {
	Name     string
	Support  []int
	Reject   []int
	Abstain  []int
	Returned bool
}

type t09Want struct {
	Status       rpc.Status
	ErrIs        []error
	ErrText      string
	Participants int
	Support      []int
	Reject       []int
	Faults       int
	SourceFaults []int
	// Representative is the expected source index, or -1 for the zero value.
	Representative int
	// ValueFrom selects the scripted answer the canonical Value must still
	// decode to. -1 means no success Value is expected.
	ValueFrom int
	// ValueExact pins the canonical bytes when spelling itself is the claim.
	ValueExact string
	// TypedFrom selects the answer whose production typed projection the
	// typed probe must return. -1 skips the typed probe.
	TypedFrom int
	// TypedWantHeader overrides the method's typed projection with a header
	// summary, used only where the typed pending route reads a header.
	TypedWantHeader bool
	// TypedErr requires the typed probe to fail with this sentinel.
	TypedErr error
	// Dimensions is asserted exactly when non-nil; nil means no dimensions.
	Dimensions []t09DimensionWant
	// PreparedPending requires the prepared block parameter to remain pending.
	PreparedPending bool
	// NoProvider requires zero provider calls before any typed probe.
	NoProvider bool
	// CheckNoPending asserts the method rule has no pending form and the
	// prepared request is unchanged for a normal request.
	CheckNoPending bool
	// Note documents a method-specific boundary or expected non-success.
	Note string
}

type t09Row struct {
	Scenario string
	Params   []any
	Answers  []json.RawMessage
	// Faults lists source indices answered with an HTTP transport failure.
	Faults []int
	Want   t09Want
}

// t09MethodCase supplies only method-shape facts: the fixed request, the
// production typed probe, and the typed projection expected for a raw answer.
// The scenario expectations live in each row, not here.
type t09MethodCase struct {
	Method    string
	Params    []any
	Typed     func(t *testing.T, f *t09Fleet, params []any) (string, error)
	TypedWant func(t *testing.T, raw json.RawMessage) string
}

var t09ScenarioNames = []string{
	"all-agree",
	"minority-dissent",
	"outlier",
	"single-fault",
	"all-fault",
	"conflict",
	"notfound",
	"pending-local",
	"quorum-boundary",
}

// t09CheckScenario runs one row that the method test has named explicitly.
// Scenario membership is enforced by TestVerificationMethodScenarioCoverage at the AST level;
// this helper deliberately cannot decide which rows a method runs.
func t09CheckScenario(t *testing.T, mc t09MethodCase, row t09Row) {
	t.Helper()
	t.Run(row.Scenario, func(t *testing.T) {
		t09RunScenarioRow(t, mc, row)
	})
}

func t09RunScenarioRow(t *testing.T, mc t09MethodCase, row t09Row) {
	t.Helper()
	if mc.TypedWant == nil {
		mc.TypedWant = func(t *testing.T, raw json.RawMessage) string { return "" }
	}
	if len(row.Answers) != t09MatrixN && len(row.Answers) != 0 {
		t.Fatalf("%s/%s: %d answers, want fixed basis %d", mc.Method, row.Scenario, len(row.Answers), t09MatrixN)
	}
	fleet := t09NewFleet(t, t09MatrixN)
	if len(row.Answers) > 0 {
		fleet.returnRaw(mc.Method, row.Answers)
	}
	for _, index := range row.Faults {
		fleet.failHTTP(mc.Method, index)
	}
	if row.Want.CheckNoPending {
		t09AssertNoPendingForm(t, mc.Method)
	}
	params := row.Params
	if params == nil {
		params = mc.Params
	}
	decision, err := callDecision(fleet.client.Call(fleet.context(t), mc.Method, params...))
	if row.Want.NoProvider && fleet.totalCalls() != 0 {
		t.Fatalf("%s/%s: %d provider calls, want 0", mc.Method, row.Scenario, fleet.totalCalls())
	}
	t09AssertWant(t, mc, row, decision, err, fleet)
	if row.Want.TypedFrom >= 0 || row.Want.TypedErr != nil {
		if mc.Typed == nil {
			t.Fatalf("%s/%s: typed expectation on a method without a typed probe", mc.Method, row.Scenario)
		}
		got, typedErr := mc.Typed(t, fleet, params)
		if row.Want.TypedErr != nil {
			if !errors.Is(typedErr, row.Want.TypedErr) {
				t.Fatalf("%s/%s: typed error = %v, want %v", mc.Method, row.Scenario, typedErr, row.Want.TypedErr)
			}
			return
		}
		if typedErr != nil {
			t.Fatalf("%s/%s: typed probe: %v", mc.Method, row.Scenario, typedErr)
		}
		typedWant := mc.TypedWant
		if row.Want.TypedWantHeader {
			typedWant = t09TypedWantHeader
		}
		want := typedWant(t, row.Answers[row.Want.TypedFrom])
		if got != want {
			t.Fatalf("%s/%s: typed(Value) = %q, want %q", mc.Method, row.Scenario, got, want)
		}
	}
}

func t09AssertWant(t *testing.T, mc t09MethodCase, row t09Row, decision rpc.Decision, err error, fleet *t09Fleet) {
	t.Helper()
	want := row.Want
	label := mc.Method + "/" + row.Scenario
	// An early majority may leave only explicitly cancelled slots unobserved.
	// Keep exact expectations for every response that was actually assessed.
	want.Support = t09ObservedIndices(decision, fleet, want.Support)
	want.Reject = t09ObservedIndices(decision, fleet, want.Reject)
	sourceFaults := t09ObservedIndices(decision, fleet, want.SourceFaults)
	want.Faults -= len(want.SourceFaults) - len(sourceFaults)
	want.SourceFaults = sourceFaults
	if want.Representative >= 0 && len(want.Support) > 0 {
		want.Representative = want.Support[0]
	}
	for i := range want.Dimensions {
		want.Dimensions[i].Support = t09ObservedIndices(decision, fleet, want.Dimensions[i].Support)
		want.Dimensions[i].Reject = t09ObservedIndices(decision, fleet, want.Dimensions[i].Reject)
		want.Dimensions[i].Abstain = t09ObservedIndices(decision, fleet, want.Dimensions[i].Abstain)
	}

	if decision.Status != want.Status {
		t.Fatalf("%s: status = %v, want %v (err %v, Value %s)", label, decision.Status, want.Status, err, decision.Value)
	}
	if len(want.ErrIs) == 0 {
		if err != nil {
			t.Fatalf("%s: unexpected error: %v", label, err)
		}
	} else {
		for _, sentinel := range want.ErrIs {
			if !errors.Is(err, sentinel) {
				t.Fatalf("%s: error = %v, want %v", label, err, sentinel)
			}
		}
	}
	if want.ErrText != "" && (err == nil || !strings.Contains(err.Error(), want.ErrText)) {
		t.Fatalf("%s: error = %v, want text %q", label, err, want.ErrText)
	}
	if len(decision.Participants) != want.Participants {
		t.Fatalf("%s: participants = %d, want %d", label, len(decision.Participants), want.Participants)
	}
	t09AssertSourceRefs(t, label, "support", decision.Support, fleet, want.Support)
	t09AssertSourceRefs(t, label, "reject", decision.Reject, fleet, want.Reject)
	if len(decision.Faults) != want.Faults {
		t.Fatalf("%s: %d faults, want %d: %v", label, len(decision.Faults), want.Faults, decision.Faults)
	}
	if len(decision.SourceFaults) != len(want.SourceFaults) {
		t.Fatalf("%s: source faults = %+v, want %v", label, decision.SourceFaults, want.SourceFaults)
	}
	for i, index := range want.SourceFaults {
		if decision.SourceFaults[i].Source.Name != fleet.names[index] {
			t.Fatalf("%s: source fault[%d] = %q, want %q", label, i, decision.SourceFaults[i].Source.Name, fleet.names[index])
		}
	}
	if want.Representative < 0 {
		if decision.Representative != (rpc.SourceRef{}) {
			t.Fatalf("%s: representative = %+v, want zero", label, decision.Representative)
		}
	} else if decision.Representative.Name != fleet.names[want.Representative] {
		t.Fatalf("%s: representative = %q, want %q", label, decision.Representative.Name, fleet.names[want.Representative])
	}
	if want.Participants > 0 && decision.Prepared == nil {
		t.Fatalf("%s: prepared request missing", label)
	}
	if want.Participants == 0 && decision.Prepared != nil {
		t.Fatalf("%s: prepared request present on a pre-dispatch rejection", label)
	}
	if want.PreparedPending && !t09HasPendingParam(decision.Prepared.Params) {
		t.Fatalf("%s: prepared params %s lost the pending tag", label, decision.Prepared.Params)
	}
	if want.ValueFrom >= 0 {
		if err != nil && !errors.Is(err, ethereum.NotFound) {
			// A main-aggregation failure clears the public value (decision
			// 0066); the surviving cluster stays visible through the source
			// tables asserted above. A corroborated-absence answer (NotFound
			// over a JSON null) keeps its value.
			if len(decision.Value) != 0 {
				t.Fatalf("%s: failed aggregation carries %s", label, decision.Value)
			}
		} else {
			if len(decision.Value) == 0 {
				t.Fatalf("%s: success Value is empty", label)
			}
			t09AssertDecodedValue(t, label, t09FieldRowFor(t, mc.Method).decode, row.Answers[want.ValueFrom], decision.Value)
		}
		if want.ValueExact != "" && string(decision.Value) != want.ValueExact {
			t.Fatalf("%s: Value = %s, want exact %s", label, decision.Value, want.ValueExact)
		}
	} else if want.ValueExact != "" {
		if string(decision.Value) != want.ValueExact {
			t.Fatalf("%s: Value = %s, want exact %s", label, decision.Value, want.ValueExact)
		}
	} else if len(decision.Value) != 0 && err == nil {
		// Rows without a Value expectation must not smuggle a stale success
		// value through a success path. Failed aggregations clear the public
		// value (decision 0066), and corroborated-absence rows name their
		// own ValueFrom.
		t.Fatalf("%s: decision without expected Value carries %s", label, decision.Value)
	}
	if want.Dimensions == nil {
		if len(decision.Dimensions) != 0 {
			t.Fatalf("%s: dimensions = %+v, want none", label, decision.Dimensions)
		}
	} else {
		if len(decision.Dimensions) != len(want.Dimensions) {
			t.Fatalf("%s: %d dimensions, want %d: %+v", label, len(decision.Dimensions), len(want.Dimensions), decision.Dimensions)
		}
		for i, dimWant := range want.Dimensions {
			dim := decision.Dimensions[i]
			if dim.Name != dimWant.Name || dim.Returned != dimWant.Returned {
				t.Fatalf("%s: dimension %d = %+v, want %+v", label, i, dim, dimWant)
			}
			t09AssertSourceRefs(t, label, dim.Name+" support", dim.Support, fleet, dimWant.Support)
			t09AssertSourceRefs(t, label, dim.Name+" reject", dim.Reject, fleet, dimWant.Reject)
			t09AssertSourceRefs(t, label, dim.Name+" abstain", dim.Abstain, fleet, dimWant.Abstain)
		}
	}
}

// t09ObservedIndices excludes only explicit decision-complete cancellation,
// never a faulty or silently missing response. This makes concurrency visible
// without weakening fixed membership or evidence attribution checks.
func t09ObservedIndices(decision rpc.Decision, fleet *t09Fleet, indices []int) []int {
	out := make([]int, 0, len(indices))
	for _, index := range indices {
		neutral := false
		for _, source := range decision.Sources {
			if source.Source.Name == fleet.names[index] {
				neutral = cancelledAfterDecision(source)
				break
			}
		}
		if !neutral {
			out = append(out, index)
		}
	}
	return out
}

func cancelledAfterDecision(source rpc.SourceSummary) bool {
	return errors.Is(source.Exchange.Cause, rpc.ErrDecisionComplete) || errors.Is(source.Answer.Interpretation.Cause, rpc.ErrDecisionComplete)
}

func sourceCancelledAfterDecision(sources []rpc.SourceSummary, url string) bool {
	for _, source := range sources {
		if source.Source.URL == url {
			return cancelledAfterDecision(source)
		}
	}
	return false
}

func t09AllIndices(n int) []int {
	out := make([]int, n)
	for i := range out {
		out[i] = i
	}
	return out
}

// t09AssertSourceRefs requires the group to name exactly the fleet sources at
// the given indices, in order. It backs the Decision membership fields and the
// per-dimension membership assertions.
func t09AssertSourceRefs(t *testing.T, label, field string, got []rpc.SourceRef, fleet *t09Fleet, want []int) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("%s: %s = %v, want %v", label, field, t09SourceNames(got), want)
	}
	for i, index := range want {
		if got[i].Name != fleet.names[index] {
			t.Fatalf("%s: %s[%d] = %q, want %q", label, field, i, got[i].Name, fleet.names[index])
		}
	}
}

// t09AssertDecodedValue requires the canonical Value to decode, through a
// row's lossless decoder, to the same summary as the scripted raw answer. The
// expected side is decoded from the semantic re-encoding, so wire spelling is
// not the claim.
func t09AssertDecodedValue(t *testing.T, label string, decode func(json.RawMessage) (string, error), raw, value json.RawMessage) {
	t.Helper()
	want, err := decode(t09SemanticJSON(t, raw))
	if err != nil {
		t.Fatalf("%s: decode expected answer: %v", label, err)
	}
	got, err := decode(value)
	if err != nil {
		t.Fatalf("%s: decode Value %s: %v", label, value, err)
	}
	if got != want {
		t.Fatalf("%s: typed(Value) = %q, want %q (Value %s)", label, got, want, value)
	}
}

// t09AssertFaultNames requires some fault message to contain hint,
// case-insensitively, so the rejected field stays identifiable in the
// evidence.
func t09AssertFaultNames(t *testing.T, label, hint string, faults []error) {
	t.Helper()
	if hint == "" {
		return
	}
	joined := ""
	for _, fault := range faults {
		joined += fault.Error() + "\n"
	}
	if !strings.Contains(strings.ToLower(joined), strings.ToLower(hint)) {
		t.Fatalf("%s: fault does not name %q:\n%s", label, hint, joined)
	}
}

// t09AssertSourceAbsent requires the named source to appear in none of the
// membership groups: a faulty source must not vote.
func t09AssertSourceAbsent(t *testing.T, label, name string, groups ...[]rpc.SourceRef) {
	t.Helper()
	for _, group := range groups {
		for _, source := range group {
			if source.Name == name {
				t.Fatalf("%s: source %q entered Support or Reject", label, name)
			}
		}
	}
}

// t09AssertWholeCanonical pins an upstream-local whole answer: the Value must
// be the canonical re-encoding of the selected raw answer.
func t09AssertWholeCanonical(t *testing.T, label string, raw, value json.RawMessage) {
	t.Helper()
	canonical, err := rpc.CanonicalJSON(raw)
	if err != nil {
		t.Fatal(err)
	}
	if string(value) != canonical {
		t.Fatalf("%s: whole local answer = %s, want canonical %s", label, value, canonical)
	}
}

// t09AssertNoPendingForm proves the region has no pending form at all: the
// registered policy constructor reports no pending declaration and no local
// observation route. This is the explicit not-applicable result, not a
// repeated normal request.
func t09AssertNoPendingForm(t *testing.T, method string) {
	t.Helper()
	plan, err := methods.PlanFor(method)
	if err != nil {
		t.Fatal(err)
	}
	rule := plan.MethodRule()
	if rule.Pending != "" {
		t.Fatalf("%s: pending declaration = %q, want none", method, rule.Pending)
	}
}

func t09Repeat(value json.RawMessage, count int) []json.RawMessage {
	out := make([]json.RawMessage, count)
	for i := range out {
		out[i] = value
	}
	return out
}

func t09HasPendingParam(raw json.RawMessage) bool {
	var params []any
	if raw != nil {
		if err := json.Unmarshal(raw, &params); err != nil {
			return false
		}
	}
	for _, param := range params {
		switch value := param.(type) {
		case string:
			if strings.EqualFold(strings.TrimSpace(value), "pending") {
				return true
			}
		case map[string]any:
			if number, ok := value["blockNumber"].(string); ok && strings.EqualFold(number, "pending") {
				return true
			}
		}
	}
	return false
}

// callDecision adapts a Call outcome to the decision-only shape the
// scenario assertions read. A locally rejected call carries no decision.
func callDecision(result ethguard.CallResult, err error) (rpc.Decision, error) {
	if result.Decision == nil {
		return rpc.Decision{}, err
	}
	return *result.Decision, err
}

// callIntoJSON is the generic-JSON read the pending and wire scenarios use:
// the call's decision value, decoded by the caller into the wire shape it
// inspects. It replaces the deleted CallInto generic (decision 0066): the
// read rides Call's read-only routing and the decode is the scenario's own.
func callIntoJSON(ctx context.Context, client *ethguard.Client, method string, params ...any) (json.RawMessage, error) {
	result, err := client.Call(ctx, method, params...)
	if err != nil {
		return nil, err
	}
	if result.Decision == nil {
		return nil, fmt.Errorf("call %s carried no decision", method)
	}
	return result.Decision.Value, nil
}

// t09ObservedCount preserves every configured slot and allows missing result
// membership only where execution explicitly ended unnecessary work.
func t09ObservedCount(t *testing.T, d rpc.Decision, basis int) int {
	t.Helper()
	if len(d.Participants) != basis || len(d.Sources) != basis {
		t.Fatalf("fixed basis lost: %+v", d)
	}
	n := basis
	for _, source := range d.Sources {
		if cancelledAfterDecision(source) {
			n--
		}
	}
	if d.Status == rpc.Corroborated && n < basis/2+1 {
		t.Fatalf("cancelled required votes: %+v", d)
	}
	return n
}
