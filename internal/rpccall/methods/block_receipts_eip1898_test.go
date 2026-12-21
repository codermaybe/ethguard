package methods

import (
	"context"
	"errors"
	"testing"

	"github.com/codermaybe/ethguard/rpc"
)

const testReceiptsAnchorHash = "0x1111111111111111111111111111111111111111111111111111111111111111"

// TestBlockReceiptsMovingTagObjectAnchorsLikeTheMatrix pins the
// eth_getBlockReceipts matrix row for EIP-1898 objects: a moving-tag object
// declares a reference need and is rewritten to the anchor hash, exactly
// like the string form. Without the EIP1898 declaration the object form
// silently skips anchoring and fails after fan-out at the admission layer.
func TestBlockReceiptsMovingTagObjectAnchorsLikeTheMatrix(t *testing.T) {
	plan := registeredPlan(t, MethodGetBlockReceipts)
	req := rpc.Request{Method: MethodGetBlockReceipts, Params: []any{map[string]any{"blockNumber": "latest"}}}
	prepared, err := validatePlanRequest(plan, context.Background(), req)
	if err != nil {
		t.Fatalf("a moving-tag object without requireCanonical is a legal request: %v", err)
	}
	req = prepared
	if need, err := plan.ReferenceRequirement(req); err != nil || need.Kind != rpc.ReferenceLatest {
		t.Fatal("moving-tag object must declare a reference need")
	}
	evidence := rpc.ReferenceEvidence{Hash: testReceiptsAnchorHash, Height: 16, Status: rpc.Corroborated, Tag: "latest"}
	prepared, pin, err := prepareReferenceForTest(plan, req, evidence, true, planTestBasis())
	if err != nil {
		t.Fatalf("corroborated latest evidence must serve the rewrite: %v", err)
	}
	if pin != testReceiptsAnchorHash {
		t.Fatalf("rewrite pin = %q, want the anchor hash", pin)
	}
	obj, ok := prepared.Params[0].(map[string]any)
	if !ok || obj["blockHash"] != testReceiptsAnchorHash {
		t.Fatalf("moving tag not rewritten to the anchor hash: %#v", prepared.Params[0])
	}
	if _, stillTag := obj["blockNumber"]; stillTag {
		t.Fatalf("rewritten object still carries the moving tag: %#v", obj)
	}
}

// TestBlockReceiptsRequireCanonicalWithMovingTagRejectedLocally pins the
// requireCanonical column of the eth_getBlockReceipts matrix row:
// requireCanonical combined with a moving tag is rejected locally —
// ErrInvalidRequest before any establishment or provider contact — never
// silently dropped and never resolved after fan-out.
func TestBlockReceiptsRequireCanonicalWithMovingTagRejectedLocally(t *testing.T) {
	plan := registeredPlan(t, MethodGetBlockReceipts)
	for _, obj := range []map[string]any{
		{"blockNumber": "latest", "requireCanonical": true},
		{"blockNumber": "safe", "requireCanonical": true},
		{"blockNumber": "finalized", "requireCanonical": true},
	} {
		req := rpc.Request{Method: MethodGetBlockReceipts, Params: []any{obj}}
		prepared, err := validatePlanRequest(plan, context.Background(), req)
		if !errors.Is(err, rpc.ErrInvalidRequest) {
			t.Fatalf("%v: requireCanonical with a moving tag must be rejected locally, got %v, prepared=%#v", obj, err, prepared)
		}
		// The pipeline runs Prepare before ReferenceRequirement and
		// Establish (internal/rpccall/read/phases.go), so this local rejection is what
		// the read hits first: no anchor is ever established for it. The
		// requirement derivation itself stays method-blind on purpose —
		// getBalance rewrites the same object instead of rejecting it.
	}
}

// TestBlockReceiptsExplicitObjectResolvesIdentityWithRequireCanonical pins the
// explicit heights resolve to hashes; explicit hashes and requireCanonical survive.
func TestBlockReceiptsExplicitObjectResolvesIdentityWithRequireCanonical(t *testing.T) {
	plan := registeredPlan(t, MethodGetBlockReceipts)
	for _, obj := range []map[string]any{
		{"blockNumber": "0x10"},
		{"blockNumber": "0x10", "requireCanonical": true},
		{"blockHash": testReceiptsAnchorHash, "requireCanonical": true},
		{"blockNumber": "earliest", "requireCanonical": true},
	} {
		req := rpc.Request{Method: MethodGetBlockReceipts, Params: []any{obj}}
		prepared, err := validatePlanRequest(plan, context.Background(), req)
		if err != nil {
			t.Fatalf("%v: explicit object must pass request validation: %v", obj, err)
		}
		req = prepared
		evidence, needed := sliceReference(t, plan, req, testReceiptsAnchorHash)
		if needed != (obj["blockNumber"] != nil) {
			t.Fatalf("reference requirement=%v object=%v", needed, obj)
		}
		prepared, _, err = prepareReferenceForTest(plan, req, evidence, needed, planTestBasis())
		if err != nil {
			t.Fatalf("%v: prepare failed: %v", obj, err)
		}
		got, ok := prepared.Params[0].(map[string]any)
		if !ok || got["blockHash"] != testReceiptsAnchorHash {
			t.Fatalf("%v: identity not fixed: %#v", obj, prepared.Params[0])
		}
		if want, has := obj["requireCanonical"]; has && got["requireCanonical"] != want {
			t.Fatalf("%v: requireCanonical dropped: %#v", obj, got)
		}
	}
}
