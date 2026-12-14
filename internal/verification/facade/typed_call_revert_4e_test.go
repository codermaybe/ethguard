package ethguard_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/codermaybe/ethguard"
	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/internal/rpccall/methods"
	"github.com/codermaybe/ethguard/internal/verification/testkit/ethapitest"
	"github.com/codermaybe/ethguard/rpc"
	"github.com/codermaybe/ethguard/rpctest"
	"github.com/ethereum/go-ethereum"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
)

// TestCallRevertRule4eMatrix is the decision-0039 matrix for eth_call.
// Each row runs the method resolver and the real aggregator against the same
// httptest answers, then checks the typed CallContract gate. Missing and
// null abstain; they are not empty bytes. A short data cluster does not
// become ErrConflict and does not return those bytes.
func TestCallRevertRule4eMatrix(t *testing.T) {
	cases := []rule4eCase{
		{
			name: "N=2 withhold",
			answers: []revertAnswer{
				{name: "node-a", kind: "empty"},
				{name: "node-b", kind: "missing"},
			},
			wantStatus:          rpc.Corroborated,
			wantData:            dataAbsent,
			wantAbstain:         []string{"node-b"},
			wantDataRejectEmpty: true,
			wantDeleted:         []string{"data"},
		},
		{
			name: "N=3 empty quorum",
			answers: []revertAnswer{
				{name: "node-a", kind: "empty"},
				{name: "node-b", kind: "empty"},
				{name: "node-c", kind: "missing"},
			},
			wantStatus:          rpc.Corroborated,
			wantData:            dataEmpty,
			wantAbstain:         []string{"node-c"},
			wantDataRejectEmpty: true,
		},
		{
			name: "N=3 concrete conflict",
			answers: []revertAnswer{
				{name: "node-a", kind: "hex", data: `"0xdead"`},
				{name: "node-b", kind: "hex", data: `"0xbeef"`},
				{name: "node-c", kind: "missing"},
			},
			wantStatus:  rpc.Corroborated,
			wantData:    dataAbsent,
			wantAbstain: []string{"node-c"},
			wantDeleted: []string{"data"},
			absentBytes: []string{"0xdead", "0xbeef"},
			// Equal-sized data clusters rank by key, so "hex:0xbeef" wins
			// over "hex:0xdead". The representative is the first source of
			// that cluster, node-b, and only its data is withheld.
			withheldBytes: []string{"0xbeef"},
		},
		{
			name: "N=3 all abstain",
			answers: []revertAnswer{
				{name: "node-a", kind: "missing"},
				{name: "node-b", kind: "missing"},
				{name: "node-c", kind: "missing"},
			},
			wantStatus:           rpc.Corroborated,
			wantData:             dataAbsent,
			wantAbstain:          []string{"node-a", "node-b", "node-c"},
			wantDataSupportEmpty: true,
			wantDataRejectEmpty:  true,
		},
		{
			name: "N=3 one concrete",
			answers: []revertAnswer{
				{name: "node-a", kind: "missing"},
				{name: "node-b", kind: "missing"},
				{name: "node-c", kind: "hex", data: `"0xdead"`},
			},
			wantStatus:  rpc.Corroborated,
			wantData:    dataAbsent,
			wantAbstain: []string{"node-a", "node-b"},
			wantDeleted: []string{"data"},
			absentBytes: []string{"0xdead"},
		},
		{
			name: "N=4 short empty cluster",
			answers: []revertAnswer{
				{name: "node-a", kind: "empty"},
				{name: "node-b", kind: "empty"},
				{name: "node-c", kind: "missing"},
				{name: "node-d", kind: "missing"},
			},
			wantStatus:  rpc.Corroborated,
			wantData:    dataAbsent,
			wantAbstain: []string{"node-c", "node-d"},
			wantDeleted: []string{"data"},
		},
		{
			name: "concrete data quorum",
			answers: []revertAnswer{
				{name: "node-a", kind: "hex", data: `"0xdead"`},
				{name: "node-b", kind: "hex", data: `"0xdead"`},
				{name: "node-c", kind: "hex", data: `"0xbeef"`},
			},
			wantStatus:     rpc.Corroborated,
			wantData:       dataHex,
			wantHex:        "0xdead",
			wantDataReject: []string{"node-c"},
		},
		{
			name: "execution split",
			answers: []revertAnswer{
				{name: "node-a", kind: "ok", data: `"0x01"`},
				{name: "node-b", kind: "missing"},
			},
			wantErr:    rpc.ErrConflict,
			wantStatus: rpc.Unknown,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assertRule4e(t, tc)
		})
	}
}

type dataExpect int

const (
	dataAbsent dataExpect = iota
	dataEmpty
	dataHex
)

type revertAnswer struct {
	name string
	kind string
	data string
}

type rule4eCase struct {
	name                 string
	answers              []revertAnswer
	wantStatus           rpc.Status
	wantErr              error
	wantData             dataExpect
	wantHex              string
	wantAbstain          []string
	wantDataReject       []string
	wantDataSupportEmpty bool
	wantDataRejectEmpty  bool
	wantDeleted          []string
	absentBytes          []string
	withheldBytes        []string
}

func assertRule4e(t *testing.T, tc rule4eCase) {
	t.Helper()
	snap := adjudication.Corroboration{Mode: rpc.CorroborationMajority, Floor: 2}
	adapter, nodes := fleet(t, len(tc.answers))
	headFixture(nodes)
	for i, answer := range tc.answers {
		scriptRevertAnswer(nodes[i], answer)
	}
	// The plan's resolver receives established evidence as a value: resolve
	// must never anchor.
	plan, planErr := methods.PlanFor(methods.MethodCall)
	if planErr != nil {
		t.Fatal(planErr)
	}
	if !plan.Corroborating() {
		t.Fatal("eth_call lost corroborating engine")
	}
	obs := make([]rpc.Observation, len(tc.answers))
	for i, answer := range tc.answers {
		obs[i] = observationFor(answer)
	}
	policyDecision, policyErr := adjudication.ResolveObservations(t.Context(), plan.Engine, &snap, false, rpc.Request{Method: methods.MethodCall}, obs)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	to := common.HexToAddress("0x1")
	arg := map[string]any{"to": to.Hex()}
	aggDecision, aggErr := callDecision(adapter.Call(ctx, methods.MethodCall, arg, "latest"))
	if policyDecision.Decision.Status != aggDecision.Status || !errors.Is(policyErr, tc.wantErr) || !errors.Is(aggErr, tc.wantErr) {
		t.Fatalf("policy %s/%v aggregator %s/%v, want %s/%v", policyDecision.Decision.Status, policyErr, aggDecision.Status, aggErr, tc.wantStatus, tc.wantErr)
	}
	if aggDecision.Status != tc.wantStatus {
		t.Fatalf("status = %s, want %s", aggDecision.Status, tc.wantStatus)
	}
	if !sameStringList(policyDecision.Decision.DeletedFields, tc.wantDeleted) {
		t.Fatalf("deleted policy %v want %v", policyDecision.Decision.DeletedFields, tc.wantDeleted)
	}
	if tc.wantErr != nil {
		return
	}
	assertDataDimension(t, policyDecision.Decision, tc)
	assertCompletedRule4e(t, plan.Engine, snap, tc, aggDecision)
	for _, needle := range tc.absentBytes {
		if bytes.Contains(policyDecision.Decision.Value, []byte(needle)) {
			t.Fatalf("value still contains %s: %s", needle, policyDecision.Decision.Value)
		}
	}
	kept := tc.withheldBytes
	if kept == nil {
		kept = tc.absentBytes
	}
	for _, needle := range kept {
		if !bytes.Contains(policyDecision.Decision.Provenance, []byte(needle)) {
			t.Fatalf("evidence lost %s: %s", needle, policyDecision.Decision.Provenance)
		}
	}
	for _, needle := range tc.absentBytes {
		withheld := false
		for _, keep := range kept {
			if keep == needle {
				withheld = true
			}
		}
		if !withheld && bytes.Contains(policyDecision.Decision.Provenance, []byte(needle)) {
			t.Fatalf("evidence spliced in %s from another source: %s", needle, policyDecision.Decision.Provenance)
		}
	}
	_, typedResult, err := adapter.CallContract(ctx, ethapitest.Call(ethereum.CallMsg{To: &to}), nil)
	var revert *ethguard.RevertError
	if !errors.As(err, &revert) {
		t.Fatalf("typed err = %v, want RevertError", err)
	}
	if typedResult.Decision == nil {
		t.Fatal("typed call lost decision")
	}
	assertCompletedRule4e(t, plan.Engine, snap, tc, *typedResult.Decision)
	var typedValue struct {
		Data *string `json:"data"`
	}
	if err := json.Unmarshal(typedResult.Decision.Value, &typedValue); err != nil {
		t.Fatal(err)
	}
	if typedValue.Data == nil {
		if revert.Data != nil || revert.ErrorData() != nil {
			t.Fatalf("typed data = %x raw %s", revert.Data, revert.DataRaw)
		}
	} else if revert.Data == nil || hexutil.Encode(revert.Data) != *typedValue.Data {
		t.Fatalf("typed data = %s, want %s", hexutil.Encode(revert.Data), *typedValue.Data)
	}
}

// The pure resolver above pins the complete-input matrix. A real invocation
// may cancel outstanding work once its execution majority is established, so
// replay only its explicitly completed observations while retaining every
// original voting slot. This never invents abstention or shrinks the quorum.
func assertCompletedRule4e(t *testing.T, engine adjudication.ReadEngine, snap adjudication.Corroboration, tc rule4eCase, actual rpc.Decision) {
	t.Helper()
	if len(actual.Sources) != len(tc.answers) || actual.Adjudication.Basis != len(tc.answers) || actual.Adjudication.Required != snap.Required(len(tc.answers)) {
		t.Fatalf("changed voting basis: sources=%d adjudication=%+v", len(actual.Sources), actual.Adjudication)
	}
	if len(actual.SourceFaults) != 0 || len(actual.Faults) != 0 {
		t.Fatalf("valid answers or local completion became faults: %v", actual.Faults)
	}
	obs := make([]rpc.Observation, len(tc.answers))
	for i, answer := range tc.answers {
		obs[i] = observationFor(answer)
		found := false
		for _, source := range actual.Sources {
			if source.Source.Name != answer.name {
				continue
			}
			found = true
			obs[i].Source = source.Source
			if errors.Is(source.Exchange.Cause, rpc.ErrDecisionComplete) || errors.Is(source.Answer.Interpretation.Cause, rpc.ErrDecisionComplete) {
				obs[i].Response = rpc.Response{Exchange: rpc.Exchange{Cause: rpc.ErrDecisionComplete}}
			}
			break
		}
		if !found {
			t.Fatalf("missing source slot %s", answer.name)
		}
	}
	expected, err := adjudication.ResolveObservations(t.Context(), engine, &snap, false, rpc.Request{Method: methods.MethodCall}, obs)
	if err != nil || expected.Decision.Status != actual.Status {
		t.Fatalf("completed-input oracle = %s/%v, actual %s", expected.Decision.Status, err, actual.Status)
	}
	want := expected.Decision
	if !bytes.Equal(actual.Value, want.Value) || !sameStringList(actual.DeletedFields, want.DeletedFields) || actual.Representative.ID != want.Representative.ID {
		t.Fatalf("projection = %s deleted %v representative %s; want %s deleted %v representative %s", actual.Value, actual.DeletedFields, actual.Representative.Name, want.Value, want.DeletedFields, want.Representative.Name)
	}
	if len(actual.Dimensions) != len(want.Dimensions) {
		t.Fatalf("dimensions = %v, want %v", actual.Dimensions, want.Dimensions)
	}
	for i, dimension := range want.Dimensions {
		got := actual.Dimensions[i]
		if got.Name != dimension.Name || got.Returned != dimension.Returned || !sameStringList(names(got.Support), names(dimension.Support)) || !sameStringList(names(got.Reject), names(dimension.Reject)) || !sameStringList(names(got.Abstain), names(dimension.Abstain)) {
			t.Fatalf("dimension = %+v, want %+v", got, dimension)
		}
	}
	if len(want.DeletedFields) > 0 && !bytes.Equal(actual.Provenance, want.Provenance) {
		t.Fatalf("withheld provenance = %s, want %s", actual.Provenance, want.Provenance)
	}
}

func assertDataDimension(t *testing.T, decision rpc.Decision, tc rule4eCase) {
	t.Helper()
	var data *rpc.DimensionEvidence
	var execution *rpc.DimensionEvidence
	for i := range decision.Dimensions {
		switch decision.Dimensions[i].Name {
		case "data":
			data = &decision.Dimensions[i]
		case "execution":
			execution = &decision.Dimensions[i]
		}
	}
	if execution == nil || !execution.Returned {
		t.Fatalf("execution dimension = %+v", decision.Dimensions)
	}
	if data == nil {
		t.Fatal("missing data dimension")
	}
	if !sameStringList(names(data.Abstain), tc.wantAbstain) {
		t.Fatalf("abstain = %v, want %v", names(data.Abstain), tc.wantAbstain)
	}
	if tc.wantDataRejectEmpty && len(data.Reject) != 0 {
		t.Fatalf("data reject = %v, want empty", names(data.Reject))
	}
	if tc.wantDataSupportEmpty && len(data.Support) != 0 {
		t.Fatalf("data support = %v, want empty", names(data.Support))
	}
	if tc.wantDataReject != nil && !sameStringList(names(data.Reject), tc.wantDataReject) {
		t.Fatalf("data reject = %v, want %v", names(data.Reject), tc.wantDataReject)
	}
	for _, abstainer := range names(data.Abstain) {
		if containsName(data.Reject, abstainer) {
			t.Fatalf("abstainer %s is in data reject", abstainer)
		}
	}
	returned := tc.wantData != dataAbsent
	if data.Returned != returned {
		t.Fatalf("data returned = %v, want %v", data.Returned, returned)
	}
	var value struct {
		Data *string `json:"data"`
	}
	if err := json.Unmarshal(decision.Value, &value); err != nil {
		t.Fatal(err)
	}
	switch tc.wantData {
	case dataAbsent:
		if value.Data != nil {
			t.Fatalf("returned uncorroborated data %s", *value.Data)
		}
	case dataEmpty:
		if value.Data == nil || *value.Data != "0x" {
			t.Fatalf("expected empty data in %s", decision.Value)
		}
	case dataHex:
		if value.Data == nil || *value.Data != tc.wantHex {
			t.Fatalf("data in %s, want %s", decision.Value, tc.wantHex)
		}
	}
}

func scriptRevertAnswer(node *rpctest.Node, answer revertAnswer) {
	switch answer.kind {
	case "ok":
		node.ReturnRaw(methods.MethodCall, json.RawMessage(answer.data))
	case "missing":
		node.FailWithData(methods.MethodCall, 3, "execution reverted", nil, false)
	case "empty":
		node.FailWithData(methods.MethodCall, 3, "execution reverted", json.RawMessage(`"0x"`), true)
	case "hex":
		node.FailWithData(methods.MethodCall, 3, "execution reverted", json.RawMessage(answer.data), true)
	default:
		panic(answer.kind)
	}
}

func observationFor(answer revertAnswer) rpc.Observation {
	source := rpc.SourceRef{Name: answer.name, ID: answer.name}
	if answer.kind == "ok" {
		return rpc.Observation{Attempted: true, Source: source, Response: rpc.Response{
			Exchange: rpc.Exchange{Progress: rpc.ExchangeCompleted},
			Answer:   rpc.Answer{Kind: rpc.AnswerResult, Result: json.RawMessage(answer.data)},
		},
		}
	}
	body := &rpc.RPCError{Code: 3, Message: "execution reverted"}
	switch answer.kind {
	case "empty":
		body.Data = json.RawMessage(`"0x"`)
	case "hex":
		body.Data = json.RawMessage(answer.data)
	}
	return rpc.Observation{Attempted: true, Source: source, Response: rpc.Response{
		Exchange: rpc.Exchange{Progress: rpc.ExchangeCompleted},
		Answer:   rpc.Answer{Kind: rpc.AnswerProtocolError, RPCError: body, Cause: rpctest.RPCError(3, "execution reverted")},
	},
	}
}

func names(refs []rpc.SourceRef) []string {
	out := make([]string, len(refs))
	for i, ref := range refs {
		out[i] = ref.Name
	}
	return out
}

func containsName(refs []rpc.SourceRef, name string) bool {
	for _, ref := range refs {
		if ref.Name == name {
			return true
		}
	}
	return false
}

func sameStringList(left, right []string) bool {
	if len(left) == 0 && len(right) == 0 {
		return true
	}
	return strings.Join(left, ",") == strings.Join(right, ",")
}
