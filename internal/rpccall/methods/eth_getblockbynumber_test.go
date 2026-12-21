package methods

import (
	"testing"

	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/rpc"
)

// The raw pending tag stays a local observation, not an anchored block read.
// The typed adapter rejects -1.
func TestBlockByNumberPendingTagIsNotRewrittenToAnchor(t *testing.T) {
	plan := registeredPlan(t, MethodGetBlockByNumber)
	original := rpc.Request{Method: MethodGetBlockByNumber, Params: []any{"PeNdInG", true}}
	// The pending tag is observed, never rewritten: no reference need, no
	// pin, and the request rides the fan-out untouched.
	if need, err := plan.ReferenceRequirement(original); err != nil || need.Kind != "" {
		t.Fatal("pending tag declared a reference need")
	}
	evidence, needed := establishedEvidence(t, plan, original)
	if needed {
		t.Fatal("pending tag established a reference")
	}
	prepared, pin, err := prepareReferenceForTest(plan, original, evidence, false, planTestBasis())
	if err != nil {
		t.Fatalf("pending tag rejected by plan: %v", err)
	}
	if len(prepared.Params) != 2 || prepared.Params[0] != "PeNdInG" || prepared.Params[1] != true {
		t.Fatalf("pending tag rewritten: %+v", prepared.Params)
	}
	if pin != "" {
		t.Fatalf("pending tag invented anchor pin %q", pin)
	}
	if plan.Pending.Mode != adjudication.PendingObserve || plan.Pending.Pos != 0 {
		t.Fatalf("pending declaration = %+v, want observe at 0", plan.Pending)
	}
}
