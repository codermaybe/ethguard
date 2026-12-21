package methods

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/internal/rpcschema/codec"
	"github.com/codermaybe/ethguard/rpc"
)

// The plan behavior matrix: for every registered method, the registered plan
// is verified directly against the business expectations — the method-rule
// projection names the declared facts, the capability projection follows the
// resolver class, and the prepare phase rewrites exactly the declared
// moving-tag shapes with the established reference and records the pin.
// There is no second assembly to compare against: the plan is what runs.

// planPrepareCase is one prepare-phase expectation: the request parameters,
// the expected prepared parameters after the declared rewrite, the expected
// pin, whether the request declares a reference need, and the expected local
// failure class.
type planPrepareCase struct {
	name      string
	params    []any
	want      []any
	pin       string
	establish bool
	wantErr   error
}

// fixtureObjectRewrite is the EIP-1898 object rewrite the fixture reference
// produces: the moving blockNumber becomes the established blockHash, and a
// requireCanonical flag rides along.
func fixtureObjectRewrite(canon bool) map[string]any {
	obj := map[string]any{"blockHash": fixtureHash}
	if canon {
		obj["requireCanonical"] = true
	}
	return obj
}

// planPrepareCases is the prepare-phase matrix: one entry per registered
// method, covering the moving-tag shapes its spec declares plus the shapes
// that must pass through untouched.
func planPrepareCases(method string) []planPrepareCase {
	// hashAnchor is the default-block state read with the EIP-1898 object
	// form at position 1: a string tag rewrites to the established hash, an
	// object tag rewrites to a hash object, explicit references and pending
	// pass through, and pending needs no establishment.
	hashAnchor := func(prefix []any, pos int) []planPrepareCase {
		prefixAt := func(ref any) []any {
			params := append([]any(nil), prefix...)
			for len(params) <= pos {
				params = append(params, nil)
			}
			params[pos] = ref
			return params
		}
		return []planPrepareCase{
			{name: "latest string rewrites to the established hash", params: prefixAt("latest"),
				want: prefixAt(fixtureObjectRewrite(false)), pin: fixtureHash, establish: true},
			{name: "safe object rewrites to a hash object", params: prefixAt(map[string]any{"blockNumber": "safe", "requireCanonical": true}),
				want: prefixAt(fixtureObjectRewrite(true)), pin: fixtureHash, establish: true},
			{name: "explicit number resolves identity", params: prefixAt("0x10"),
				want: prefixAt(fixtureObjectRewrite(false)), pin: fixtureHash, establish: true},
			{name: "explicit hash object passes through", params: prefixAt(map[string]any{"blockHash": "0x" + repeatAB(32), "requireCanonical": false}),
				want: prefixAt(map[string]any{"blockHash": "0x" + repeatAB(32), "requireCanonical": false})},
			{name: "pending passes through without establishment", params: prefixAt("pending"),
				want: prefixAt("pending")},
		}
	}
	switch method {
	case MethodChainID:
		return []planPrepareCase{
			{name: "chain identity has no parameters or reference", params: nil, want: nil},
			{name: "chain identity rejects parameters", params: []any{"0x1"}, wantErr: rpc.ErrInvalidRequest},
		}
	case MethodGetBalance:
		return hashAnchor([]any{"0x1"}, 1)
	case MethodGetTransactionCount:
		return hashAnchor([]any{"0x1"}, 1)
	case MethodGetCode:
		return hashAnchor([]any{"0x1"}, 1)
	case MethodGetStorageAt:
		return hashAnchor([]any{"0x1", "0x0"}, 2)
	case MethodSimulateV1:
		payload := map[string]any{"blockStateCalls": []any{}}
		explicitHash := "0x1111111111111111111111111111111111111111111111111111111111111111"
		return []planPrepareCase{
			{name: "omitted base defaults to latest and pins the hash", params: []any{payload},
				want: []any{payload, fixtureObjectRewrite(false)}, pin: fixtureHash, establish: true},
			{name: "nil base defaults to latest and pins the hash", params: []any{payload, nil},
				want: []any{payload, fixtureObjectRewrite(false)}, pin: fixtureHash, establish: true},
			{name: "safe base pins the hash", params: []any{payload, "safe"},
				want: []any{payload, fixtureObjectRewrite(false)}, pin: fixtureHash, establish: true},
			{name: "explicit number resolves identity", params: []any{payload, "0x10"}, want: []any{payload, fixtureObjectRewrite(false)}, pin: fixtureHash, establish: true},
			{name: "explicit hash passes through", params: []any{payload, explicitHash},
				want: []any{payload, explicitHash}},
			{name: "pending stays a local observation", params: []any{payload, "pending"},
				want: []any{payload, "pending"}},
			{name: "invalid EIP-1898 hash rejected locally", params: []any{payload, fixtureObjectRewrite(true)},
				wantErr: rpc.ErrInvalidRequest},
		}
	case MethodCall:
		return hashAnchor([]any{map[string]any{"to": "0x1"}}, 1)
	case MethodCreateAccessList:
		return hashAnchor([]any{map[string]any{"to": "0x1"}}, 1)
	case MethodEstimateGas:
		return hashAnchor([]any{map[string]any{"to": "0x1"}}, 1)
	case MethodGetBlockReceipts:
		return []planPrepareCase{
			{name: "latest string rewrites to the established hash", params: []any{"latest"},
				want: []any{fixtureObjectRewrite(false)}, pin: fixtureHash, establish: true},
			{name: "explicit hash passes through", params: []any{"0x" + repeatAB(32)},
				want: []any{"0x" + repeatAB(32)}},
			{name: "pending is refused locally", params: []any{"pending"},
				wantErr: rpc.ErrInvalidRequest},
		}
	case MethodGetLogs:
		return []planPrepareCase{
			{name: "moving range fields rewrite to the established height", params: []any{map[string]any{"fromBlock": "latest", "toBlock": "latest"}},
				want: []any{map[string]any{"fromBlock": "0x10", "toBlock": "0x10"}}, pin: "0x10", establish: true},
			{name: "absent range fields default to the established height", params: []any{map[string]any{"address": "0x1"}},
				want: []any{map[string]any{"address": "0x1", "fromBlock": "0x10", "toBlock": "0x10"}}, pin: "0x10", establish: true},
			{name: "a blockHash pin passes through", params: []any{map[string]any{"blockHash": "0x" + repeatAB(32)}},
				want: []any{map[string]any{"blockHash": "0x" + repeatAB(32)}}},
			{name: "blockHash and range fields are contradictory", params: []any{map[string]any{"blockHash": "0x" + repeatAB(32), "fromBlock": "latest"}},
				wantErr: rpc.ErrInvalidRequest},
			{name: "pending range is refused locally", params: []any{map[string]any{"fromBlock": "pending", "toBlock": "pending"}},
				wantErr: rpc.ErrInvalidRequest},
		}
	case MethodFeeHistory:
		return []planPrepareCase{
			{name: "latest rewrites to the established height", params: []any{uint64(4), "latest", []any{}},
				want: []any{json.Number("4"), "0x10", []any{}}, pin: "0x10", establish: true},
			{name: "explicit height resolves identity", params: []any{uint64(4), "0x10", []any{}},
				want: []any{json.Number("4"), "0x10", []any{}}, pin: "0x10", establish: true},
			{name: "integer above float precision resolves its exact height", params: []any{1, json.Number("9007199254740993"), nil},
				want: []any{json.Number("1"), "0x20000000000001", nil}, pin: "0x20000000000001", establish: true},
			{name: "maximum unsigned height", params: []any{1, json.RawMessage(`18446744073709551615`), nil},
				want: []any{json.Number("1"), "0xffffffffffffffff", nil}, pin: "0xffffffffffffffff", establish: true},
			{name: "pending passes through without establishment", params: []any{uint64(4), "pending", []any{}},
				want: []any{json.Number("4"), "pending", []any{}}},
		}
	case MethodBlockNumber:
		return []planPrepareCase{{name: "head height requires a shared latest reference", params: nil, want: nil, establish: true}}
	case MethodGetBlockByNumber:
		return []planPrepareCase{
			{name: "latest block uses the selected hash", params: []any{"latest", true}, want: []any{fixtureHash, true}, pin: fixtureHash, establish: true},
			{name: "explicit height selects its block identity", params: []any{"0x10", false}, want: []any{fixtureHash, false}, pin: fixtureHash, establish: true},
			{name: "pending remains local", params: []any{"pending", false}, want: []any{"pending", false}},
		}
	case MethodGetTransactionByHash, MethodGetTransactionReceipt:
		return []planPrepareCase{
			{name: "transaction identity keeps its hash while inclusion uses a reference", params: []any{"0x" + repeatAB(32)}, want: []any{"0x" + repeatAB(32)}, establish: true},
		}
	case MethodGetBlockTransactionCountByNumber:
		return []planPrepareCase{
			{name: "latest rewrites to the established height", params: []any{"latest"},
				want: []any{fixtureHash}, pin: fixtureHash, establish: true},
			{name: "explicit height resolves identity", params: []any{"0x10"},
				want: []any{fixtureHash}, pin: fixtureHash, establish: true},
			{name: "pending passes through without establishment", params: []any{"pending"},
				want: []any{"pending"}},
		}
	default:
		// Methods without a declared reference: every request rides the
		// fan-out untouched and records no pin.
		return []planPrepareCase{
			{name: "no declared reference keeps the request untouched", params: []any{"0x1"},
				want: []any{"0x1"}},
		}
	}
}

func repeatAB(n int) string {
	out := ""
	for range n {
		out += "ab"
	}
	return out
}

// TestPlansDriveTheBehaviorMatrix verifies the registered plans directly: the
// rule projection, the capability projection, and the prepare phase over the
// per-method fixtures above.
func TestPlansDriveTheBehaviorMatrix(t *testing.T) {
	for _, spec := range Specs() {
		t.Run(spec.Method, func(t *testing.T) {
			plan := spec
			err := plan.ValidateExecution()
			if err != nil {
				t.Fatalf("validate plan: %v", err)
			}

			// The rule projection names exactly the declared facts.
			rule := plan.MethodRule()
			switch spec.Reference.Kind {
			case ReferenceShapeHashAt:
				if rule.Anchor != "hash@"+joinPositions(spec.Reference.Positions) {
					t.Fatalf("rule anchor = %q, want the declared hash positions", rule.Anchor)
				}
			case ReferenceShapeHeightAt:
				if rule.Anchor != "height@"+joinPositions(spec.Reference.Positions) {
					t.Fatalf("rule anchor = %q, want the declared height positions", rule.Anchor)
				}
			case ReferenceShapeHeightFieldsAt:
				if rule.Anchor == "" {
					t.Fatal("rule anchor empty for a field-anchored method")
				}
			default:
				if rule.Anchor != "" {
					t.Fatalf("rule anchor = %q, want none for an unanchored method", rule.Anchor)
				}
			}
			if spec.Reference.EIP1898 != (rule.BlockRef == adjudication.RuleBlockRefEIP1898) {
				t.Fatalf("rule blockRef = %q, want the EIP-1898 declaration %v", rule.BlockRef, spec.Reference.EIP1898)
			}
			wantPending := ""
			switch spec.Pending.Mode {
			case PendingObserve:
				wantPending = adjudication.RulePendingLocalObservation
			case PendingRefuse:
				wantPending = adjudication.RulePendingLocalReject
			}
			if rule.Pending != wantPending {
				t.Fatalf("rule pending = %q, want %q", rule.Pending, wantPending)
			}

			// The capability projection follows the resolver class and the
			// declared hooks.
			if plan.Corroborating() != spec.Engine.Corroborating() {
				t.Fatalf("corroborating = %v for resolver class %q", plan.Corroborating(), spec.Engine.MethodRule().Resolver)
			}
			if (plan.Pending.Mode == PendingObserve) != (spec.Pending.Mode == PendingObserve) {
				t.Fatalf("pending observation declaration drifted")
			}

			// The prepare phase executes the declared shapes.
			for _, tc := range planPrepareCases(spec.Method) {
				t.Run(tc.name, func(t *testing.T) {
					req := rpc.Request{Method: spec.Method, Params: tc.params}
					prepared, pin, err := preparePlanRequest(t, plan, req)
					if tc.wantErr != nil {
						if !errors.Is(err, tc.wantErr) {
							t.Fatalf("err = %v, want %v", err, tc.wantErr)
						}
						return
					}
					if err != nil {
						t.Fatal(err)
					}
					if len(prepared.Params) != len(tc.want) {
						t.Fatalf("prepared = %#v, want %#v", prepared.Params, tc.want)
					}
					for i := range tc.want {
						if !prepareParamsEqual(prepared.Params[i], tc.want[i]) {
							t.Fatalf("prepared[%d] = %#v, want %#v", i, prepared.Params[i], tc.want[i])
						}
					}
					if pin != tc.pin {
						t.Fatalf("pin = %q, want %q", pin, tc.pin)
					}
					// A request that declares no reference need must never
					// demand establishment.
					frozen, err := freezePlanRequest(plan, req)
					if err != nil {
						t.Fatal(err)
					}
					if need, err := plan.ReferenceRequirement(frozen.Request()); err != nil || (need.Kind != "") != tc.establish {
						t.Fatalf("reference requirement = %v, %v, want establishment=%v", need, err, tc.establish)
					}
				})
			}
		})
	}
}

// prepareParamsEqual compares one prepared parameter position: maps compare
// by their full contents, slices element-wise, everything else by identity
// of value.
func prepareParamsEqual(got, want any) bool {
	if raw, ok := got.(json.RawMessage); ok {
		wantRaw, ok := want.(json.RawMessage)
		return ok && string(raw) == string(wantRaw)
	}
	if gotMap, ok := got.(map[string]any); ok {
		wantMap, ok := want.(map[string]any)
		if !ok || len(gotMap) != len(wantMap) {
			return false
		}
		for key, value := range wantMap {
			other, present := gotMap[key]
			if !present || !prepareParamsEqual(value, other) {
				return false
			}
		}
		return true
	}
	if gotSlice, ok := got.([]any); ok {
		wantSlice, ok := want.([]any)
		if !ok || len(gotSlice) != len(wantSlice) {
			return false
		}
		for i := range wantSlice {
			if !prepareParamsEqual(gotSlice[i], wantSlice[i]) {
				return false
			}
		}
		return true
	}
	return got == want
}

func joinPositions(positions []int) string {
	out := ""
	for i, pos := range positions {
		if i > 0 {
			out += ","
		}
		out += string(rune('0' + pos))
	}
	return out
}

// TestReadPlanValidationRejectsImpossibleDeclarations checks invalid
// declaration combinations before execution.
func TestReadPlanValidationRejectsImpossibleDeclarations(t *testing.T) {
	base := func() adjudication.ReadPlan {
		return adjudication.ReadPlan{Method: "eth_broken", Engine: adjudication.NewCheckedStrictEngine(standardQuantityProcessing(MethodChainID), adjudication.RuleCompareQuantity)}
	}
	cases := []struct {
		name   string
		mutate func(*adjudication.ReadPlan)
	}{
		{"missing method", func(s *adjudication.ReadPlan) { s.Method = "" }},
		{"missing engine", func(s *adjudication.ReadPlan) { s.Engine = nil }},
		{"hash without positions", func(s *adjudication.ReadPlan) { s.Reference = ReferenceSpec{Kind: ReferenceShapeHashAt} }},
		{"height fields without fields", func(s *adjudication.ReadPlan) { s.Reference = ReferenceSpec{Kind: ReferenceShapeHeightFieldsAt} }},
		{"eip1898 multiple positions", func(s *adjudication.ReadPlan) {
			s.Reference = ReferenceSpec{Kind: ReferenceShapeHashAt, Positions: []int{1, 2}, EIP1898: true}
		}},
		{"eip1898 height", func(s *adjudication.ReadPlan) {
			s.Reference = ReferenceSpec{Kind: ReferenceShapeHeightAt, Positions: []int{1}, EIP1898: true}
		}},
		{"unknown pending", func(s *adjudication.ReadPlan) { s.Pending = PendingSpec{Mode: "elsewhere"} }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			spec := base()
			tc.mutate(&spec)
			if err := spec.ValidateExecution(); err == nil {
				t.Fatal("invalid composition accepted")
			}
		})
	}
}

// The EIP-1898 inconsistency is a named declaration error: a plan that declares
// the object form without exactly one anchored position cannot register.
func TestReadPlanValidationReportsInconsistentEIP1898Declaration(t *testing.T) {
	err := (adjudication.ReadPlan{
		Method:    "eth_broken",
		Engine:    adjudication.NewCheckedStrictEngine(standardQuantityProcessing(MethodChainID), adjudication.RuleCompareQuantity),
		Normalize: codec.NormalizeWireQuantity,
		Reference: ReferenceSpec{Kind: ReferenceShapeHashAt, EIP1898: true},
	}).ValidateExecution()
	if err == nil {
		t.Fatal("an EIP-1898 declaration without positions accepted")
	}
}

// TestPlansServeTheDeclaredTag pins the establishment contract at the plan
// boundary: a rewrite consumes only corroborated evidence that serves the
// request's tag — each level keeps its meaning, and uncorroborated evidence
// never rewrites a request.
func TestPlansServeTheDeclaredTag(t *testing.T) {
	for _, spec := range Specs() {
		if spec.Reference.Kind == ReferenceShapeNone && !spec.Reference.EIP1898 {
			continue
		}
		t.Run(spec.Method, func(t *testing.T) {
			plan := spec
			err := plan.ValidateExecution()
			if err != nil {
				t.Fatalf("validate plan: %v", err)
			}
			params := planPrepareCases(spec.Method)[0].params
			req := rpc.Request{Method: spec.Method, Params: params}
			frozen, err := freezePlanRequest(plan, req)
			if err != nil {
				t.Fatal(err)
			}
			request, err := plan.ReferenceRequirement(frozen.Request())
			if err != nil || request.Kind == "" {
				t.Fatal("the moving-tag fixture declared no reference need")
			}
			tag := request.Spelling()

			// Evidence for a different level does not serve the request.
			wrong := fixtureReference(tag)
			if tag == string(rpc.ReferenceLatest) {
				wrong.Tag = string(rpc.ReferenceSafe)
			} else {
				wrong.Tag = ""
			}
			if _, _, err := prepareReferenceForTest(plan, req, wrong, true, planTestBasis()); !errors.Is(err, rpc.ErrReferenceRequired) {
				t.Fatalf("mismatched tag: err = %v, want ErrReferenceRequired", err)
			}
			// Uncorroborated evidence never rewrites a request.
			unconfirmed := fixtureReference(tag)
			unconfirmed.Status = rpc.Selected
			if _, _, err := prepareReferenceForTest(plan, req, unconfirmed, true, planTestBasis()); !errors.Is(err, rpc.ErrGuaranteeNotMet) {
				t.Fatalf("uncorroborated: err = %v, want ErrGuaranteeNotMet", err)
			}
			// Serving evidence rewrites and records the pin.
			_, pin, err := prepareReferenceForTest(plan, req, fixtureReference(tag), true, planTestBasis())
			if err != nil {
				t.Fatalf("serving evidence failed: %v", err)
			}
			if pin == "" {
				t.Fatal("serving evidence recorded no pin")
			}
		})
	}
}

// fixtureReference is the fixture reference tagged for one request kind.
func fixtureReference(tag string) rpc.ReferenceEvidence {
	if tag == string(rpc.ReferenceLatest) {
		tag = ""
	}
	return rpc.ReferenceEvidence{Hash: fixtureHash, Height: fixtureHeight, Status: rpc.Corroborated, Tag: tag}
}

func TestPlanLookupKeepsMutableDeclarationsIndependent(t *testing.T) {
	first := registeredPlan(t, MethodGetBalance)
	first.Reference.Positions[0] = 0
	second := registeredPlan(t, MethodGetBalance)
	req := rpc.Request{Method: MethodGetBalance, Params: []any{"0xabc", "latest"}}
	prepared, _, err := preparePlanRequest(t, second, req)
	if err != nil || prepared.Params[0] != "0xabc" {
		t.Fatalf("another lookup changed the reference position: %#v, %v", prepared.Params, err)
	}
	logs := registeredPlan(t, MethodGetLogs)
	logs.Reference.Fields[0] = "vendor"
	freshLogs := registeredPlan(t, MethodGetLogs)
	need, err := freshLogs.ReferenceRequirement(rpc.Request{Method: MethodGetLogs, Params: []any{map[string]any{"fromBlock": "safe", "toBlock": "safe"}}})
	if err != nil || need.Kind != rpc.ReferenceSafe {
		t.Fatalf("another lookup changed the range fields: %+v, %v", need, err)
	}
	simulate := registeredPlan(t, MethodSimulateV1)
	simulate.PrepareParam.Prepare = func(context.Context, adjudication.RequestView) (json.RawMessage, error) { return nil, nil }
	freshSimulate := registeredPlan(t, MethodSimulateV1)
	frozen, freezeErr := adjudication.FreezeRequest(rpc.Request{Method: MethodSimulateV1, Params: []any{map[string]any{}, "latest"}}, adjudication.RequestLimits{MaxBytes: 1 << 20, MaxItems: 16384, MaxDepth: 32, MaxDependencies: 1024})
	if freezeErr != nil {
		t.Fatal(freezeErr)
	}
	if _, err := frozen.PrepareMethod(t.Context(), freshSimulate); !errors.Is(err, rpc.ErrInvalidRequest) {
		t.Fatal("another lookup bypassed simulation parameter validation")
	}
}
