package adjudication

import (
	"errors"
	"testing"

	"github.com/codermaybe/ethguard/rpc"
)

// TestEIP1898DeclarationWithoutPositionsNeverPanics pins the defensive
// contract on hand-assembled plans: the public ReadPlan struct allows an
// EIP1898 declaration with no positions (the field docs describe the zero
// spec as "never needs a reference", which invites exactly this assembly),
// and both requirement derivation and the prepare rewrite must degrade to
// not-needed instead of indexing into the empty position list. ValidateExecution
// rejects this declaration before execution; these pure helpers remain safe
// when invoked independently.
func TestEIP1898DeclarationWithoutPositionsNeverPanics(t *testing.T) {
	plan := ReadPlan{Reference: ReferenceSpec{EIP1898: true}}
	req := rpc.Request{Method: "eth_custom", Params: []any{"a", map[string]any{"blockNumber": "latest"}}}

	if _, needed := plan.ReferenceRequirement(req); needed {
		t.Fatal("an EIP1898 declaration without positions cannot serve a reference")
	}
	prepared, pin, err := prepareReferenceForTest(plan, req, rpc.ReferenceEvidence{}, false, planTestBasis())
	if err != nil {
		t.Fatalf("prepare without positions must pass the request through: %v", err)
	}
	if pin != "" {
		t.Fatalf("no reference was needed, got pin %q", pin)
	}
	if len(prepared.Params) != 2 || prepared.Params[0] != "a" {
		t.Fatalf("pass-through must preserve the parameter list: %#v", prepared.Params)
	}
}

// TestFieldsRequirementMatchesRewriteStrictness pins the requirement
// derivation to the rewrite's grammar: distinct moving range endpoints both
// need evidence, and a missing field inherits the explicit tag's level.
func TestFieldsRequirementMatchesRewriteStrictness(t *testing.T) {
	plan := ReadPlan{Reference: ReferenceSpec{Kind: ReferenceShapeHeightFieldsAt, ParamPos: 0, Fields: []string{"fromBlock", "toBlock"}}}
	for _, obj := range []map[string]any{
		{"fromBlock": "latest", "toBlock": "safe"},
		{"fromBlock": "safe", "toBlock": "latest"},
	} {
		req := rpc.Request{Params: []any{obj}}
		need, needed := plan.ReferenceRequirement(req)
		if !needed || need.RangeEnd == nil || need.Spelling() != obj["fromBlock"] || need.RangeEnd.Spelling() != obj["toBlock"] {
			t.Fatalf("%v: mixed tags lost separate endpoint requirements: %+v", obj, need)
		}
		_, _, err := prepareReferenceForTest(plan, req, rpc.ReferenceEvidence{}, false, planTestBasis())
		if !errors.Is(err, rpc.ErrReferenceRequired) {
			t.Fatalf("%v: missing endpoint evidence error=%v", obj, err)
		}
	}
	reqr, needed := plan.ReferenceRequirement(rpc.Request{Params: []any{map[string]any{"fromBlock": "safe"}}})
	if !needed || reqr.Kind != rpc.ReferenceKindForTag("safe") {
		t.Fatalf("safe-only read requirement = %+v needed=%v, want the safe anchor", reqr, needed)
	}
	reqr, needed = plan.ReferenceRequirement(rpc.Request{Params: []any{map[string]any{}}})
	if !needed || reqr.Kind != rpc.ReferenceKindForTag("latest") {
		t.Fatalf("all-implicit read requirement = %+v needed=%v, want latest", reqr, needed)
	}
}
