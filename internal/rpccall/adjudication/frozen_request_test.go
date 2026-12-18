package adjudication

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/codermaybe/ethguard/internal/jsonsafe"
	"github.com/codermaybe/ethguard/rpc"
)

type frozenCallback struct{ calls int }

func (c *frozenCallback) MarshalJSON() ([]byte, error) {
	c.calls++
	return []byte("{\"n\":9007199254740993,\"vendor\":true}"), nil
}

func frozenLimits() RequestLimits {
	return RequestLimits{MaxBytes: 4096, MaxDepth: 32, MaxItems: 128}
}

func TestResolveObservationsFreezesRequestOnce(t *testing.T) {
	callback := &frozenCallback{}
	processed := 0
	engine := NewCanonicalEngine(func(_ context.Context, req rpc.Request, _ jsonsafe.Value, _ rpc.AdmissionCaller) (CanonicalResult, error) {
		processed++
		object, ok := req.Params[0].(map[string]any)
		if !ok || object["n"] != json.Number("9007199254740993") {
			t.Fatalf("processor did not receive exact frozen semantics: %#v", req.Params)
		}
		return NewCanonicalResultOwned(json.RawMessage(`1`), nil)
	}, RuleCompareMethodSpecific)
	observations := []rpc.Observation{corrObs(`1`), corrObs(`1`), corrObs(`1`)}
	out, err := ResolveObservations(t.Context(), engine, &Corroboration{Floor: 2}, false, rpc.Request{Method: "probe", Params: []any{callback}}, observations)
	if err != nil || out.Decision.Status != rpc.Corroborated || len(out.Decision.Support) != 3 || callback.calls != 1 || processed != 3 {
		t.Fatalf("outcome=%+v error=%v callbacks=%d processed=%d", out, err, callback.calls, processed)
	}

	processed = 0
	out, err = ResolveObservations(t.Context(), engine, &Corroboration{Floor: 2}, false, rpc.Request{Params: []any{make(chan int)}}, observations)
	if !errors.Is(err, rpc.ErrInvalidRequest) || processed != 0 || len(out.Verdicts) != 0 || out.Decision.Value != nil {
		t.Fatalf("input failure became a source result: %+v error=%v processed=%d", out, err, processed)
	}
}

func TestFrozenRequestRewritesOnlyChangedSlots(t *testing.T) {
	callback := &frozenCallback{}
	frozen, err := FreezeRequest(rpc.Request{Method: "probe", Params: []any{callback, "latest"}}, frozenLimits())
	if err != nil {
		t.Fatal(err)
	}
	original := frozen.wire[0].(json.RawMessage)
	originalSnapshot := frozen.snapshot
	originalView := frozen.View()
	if err := frozen.ApplyReferenceDefault(ReadPlan{}); err != nil {
		t.Fatal(err)
	}
	_, unchanged, err := frozen.Wire()
	if err != nil || &unchanged[0] != &originalSnapshot[0] {
		t.Fatalf("unchanged request rebuilt: %v", err)
	}
	plan := ReadPlan{Reference: ReferenceSpec{Kind: ReferenceShapeHashAt, Positions: []int{1}, EIP1898: true}}
	if _, changed, err := frozen.PrepareWithReference(plan, planEvidence("latest"), true, planTestBasis()); err != nil || !changed {
		t.Fatalf("reference rewrite changed=%v: %v", changed, err)
	}
	if slot := frozen.wire[0].(json.RawMessage); &slot[0] != &original[0] {
		t.Fatal("unchanged slot copied before final assembly")
	}
	if originalView.Request().Params[1] != "latest" || string(originalView.ParamJSON(1)) != `"latest"` {
		t.Fatal("reference rewrite changed a previously borrowed request view")
	}
	if got := frozen.Request().Params[0].(map[string]any)["n"]; got != json.Number("9007199254740993") {
		t.Fatalf("integer rounded: %v", got)
	}
	wire, snapshot, err := frozen.Wire()
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(wire)
	if err != nil || !bytes.Equal(encoded, snapshot) {
		t.Fatalf("wire/audit disagree: %s %s %v", encoded, snapshot, err)
	}
	if callback.calls != 1 {
		t.Fatalf("callback ran %d times", callback.calls)
	}
	if !bytes.Contains(snapshot, original) {
		t.Fatal("unchanged spelling lost")
	}
}

func TestFrozenRequestKeepsDefaultWhenReferenceDoesNotRewrite(t *testing.T) {
	frozen, err := FreezeRequest(rpc.Request{Params: []any{"payload"}}, frozenLimits())
	if err != nil {
		t.Fatal(err)
	}
	plan := ReadPlan{Reference: ReferenceSpec{Kind: ReferenceShapeHashAt, Positions: []int{1}, DefaultTag: "pending"}}
	if err := frozen.ApplyReferenceDefault(plan); err != nil {
		t.Fatal(err)
	}
	pin, changed, err := frozen.PrepareWithReference(plan, rpc.ReferenceEvidence{}, false, Basis{})
	if err != nil || changed || pin != "" {
		t.Fatalf("unexpected reference rewrite: pin=%q changed=%v err=%v", pin, changed, err)
	}
	wire, snapshot, err := frozen.Wire()
	if err != nil || string(snapshot) != `["payload","pending"]` || len(wire) != 2 || string(wire[1].(json.RawMessage)) != `"pending"` {
		t.Fatalf("default lost: wire=%s snapshot=%s err=%v", wire, snapshot, err)
	}
}

func TestFrozenRequestRejectsMultiSlotRewriteAtomically(t *testing.T) {
	limits := frozenLimits()
	limits.MaxBytes = 90
	frozen, err := FreezeRequest(rpc.Request{Params: []any{"latest", "latest"}}, limits)
	if err != nil {
		t.Fatal(err)
	}
	plan := ReadPlan{Reference: ReferenceSpec{Kind: ReferenceShapeHashAt, Positions: []int{0, 1}}}
	ref := planEvidence("latest")
	ref.Hash = "0x" + string(bytes.Repeat([]byte{'a'}, 64))
	if _, changed, err := frozen.PrepareWithReference(plan, ref, true, planTestBasis()); changed || !errors.Is(err, rpc.ErrMemoryBudget) {
		t.Fatalf("oversized combined rewrite: %v", err)
	}
	_, snapshot, err := frozen.Wire()
	if err != nil || string(snapshot) != `["latest","latest"]` || frozen.Request().Params[0] != "latest" {
		t.Fatalf("failed rewrite modified the request: %s, %+v, %v", snapshot, frozen.Request(), err)
	}
}

func TestFrozenRequestNilEmptyAndReplacementGuards(t *testing.T) {
	for _, params := range [][]any{nil, {}} {
		frozen, err := FreezeRequest(rpc.Request{Method: "probe", Params: params}, frozenLimits())
		if err != nil {
			t.Fatal(err)
		}
		if err := frozen.ApplyReferenceDefault(ReadPlan{}); err != nil {
			t.Fatal(err)
		}
		wire, snapshot, err := frozen.Wire()
		if err != nil || (wire == nil) != (params == nil) || (snapshot == nil) != (params == nil) {
			t.Fatalf("nil/empty changed: %v %s %v", wire, snapshot, err)
		}
	}
	limits := frozenLimits()
	limits.MaxBytes = 32
	frozen, err := FreezeRequest(rpc.Request{Method: "probe", Params: []any{"small"}}, limits)
	if err != nil {
		t.Fatal(err)
	}
	plan := ReadPlan{Reference: ReferenceSpec{Kind: ReferenceShapeHashAt, Positions: []int{1}, DefaultTag: string(bytes.Repeat([]byte{'x'}, 64))}}
	if err := frozen.ApplyReferenceDefault(plan); !errors.Is(err, rpc.ErrMemoryBudget) {
		t.Fatalf("oversized default: %v", err)
	}
}
