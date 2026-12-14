package methods

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/codermaybe/ethguard/internal/jsonsafe"
	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/rpc"
)

// The plan execution fixtures. Every behavior test assembles its subject
// through CompilePlan or the resolver assembly CompilePlan uses, so the
// tests verify exactly the code the registry runs — no hand-written chain
// exists beside the plan to keep honest.

// compiledSpec returns the registered spec for one method.
func compiledSpec(t *testing.T, method string) MethodSpec {
	t.Helper()
	for _, spec := range Specs() {
		if spec.Method == method {
			return spec
		}
	}
	t.Fatalf("%s is not a registered read method", method)
	return MethodSpec{}
}

// compiledPlan compiles the registered spec for one method: the same
// assembly the runtime registry installs.
func compiledPlan(t *testing.T, method string) adjudication.ReadPlan {
	t.Helper()
	plan, err := CompilePlan(compiledSpec(t, method))
	if err != nil {
		t.Fatalf("%s: compile plan: %v", method, err)
	}
	return plan
}

// planResolver uses the exact registered engine. Tests supply invocation
// snapshots explicitly through ResolveObservations.
func planResolver(t *testing.T, method string, defaults ...adjudication.Corroboration) adjudication.ReadEngine {
	t.Helper()
	engine := compiledPlan(t, method).Engine
	if len(defaults) == 0 {
		return engine
	}
	return fixtureEngine{ReadEngine: engine, rule: defaults[0]}
}

type fixtureEngine struct {
	adjudication.ReadEngine
	rule adjudication.Corroboration
}

func (e fixtureEngine) Resolve(snapshot *adjudication.Corroboration, pending bool, slots []adjudication.SlotObservation) (adjudication.Outcome, error) {
	if snapshot == nil {
		snapshot = &e.rule
	}
	return e.ReadEngine.Resolve(snapshot, pending, slots)
}
func (e fixtureEngine) Evaluate(snapshot *adjudication.Corroboration, slots []adjudication.SlotObservation) (rpc.Decision, error) {
	if snapshot == nil {
		snapshot = &e.rule
	}
	return e.ReadEngine.Evaluate(snapshot, slots)
}

// processEngineRawForTest runs the registered processing seam and extracts its
// one-source canonical delivery. Admission failures keep their exact cause.
func processEngineRawForTest(ctx context.Context, engine adjudication.ReadEngine, req rpc.Request, raw json.RawMessage, call rpc.AdmissionCaller) (adjudication.CanonicalResult, error) {
	view, err := jsonsafe.Parse(raw)
	if err != nil {
		return adjudication.CanonicalResult{}, err
	}
	obs := rpc.Observation{Attempted: true, Source: rpc.SourceRef{ID: "fixture"}, Response: rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeCompleted}, Answer: rpc.Answer{Kind: rpc.AnswerResult, Result: raw}}}
	slot := engine.Process(ctx, req, obs, view, call)
	if err := adjudication.SourceCause(slot.Source, engine.AcceptsProtocolError()); err != nil {
		return adjudication.CanonicalResult{}, err
	}
	outcome, err := engine.Resolve(&adjudication.Corroboration{Floor: 1}, false, []adjudication.SlotObservation{slot})
	if err != nil {
		return adjudication.CanonicalResult{}, err
	}
	return adjudication.NewCanonicalResult(outcome.Decision.Value, outcome.Decision.Provenance)
}

// fixtureReference is the established reference the behavior fixtures serve:
// hash 0xabc at height 16, corroborated, tagged with the requested level.
const (
	fixtureHash   = "0xabc"
	fixtureHeight = uint64(16)
)

// establishedEvidence returns the evidence a planned read holds for req:
// the fixture reference tagged with the level the request's declared
// requirement names. ok is false when the request needs no reference.
func establishedEvidence(t *testing.T, plan adjudication.ReadPlan, req rpc.Request) (rpc.ReferenceEvidence, bool) {
	t.Helper()
	request, needed := plan.ReferenceRequirement(req)
	if !needed {
		return rpc.ReferenceEvidence{}, false
	}
	tag := request.Spelling()
	if tag == string(rpc.ReferenceLatest) {
		tag = ""
	}
	height := fixtureHeight
	if request.Kind == rpc.ReferenceHeight {
		height = request.Height
	}
	return rpc.ReferenceEvidence{Hash: fixtureHash, Height: height, Status: rpc.Corroborated, Tag: tag}, true
}

// preparePlanRequest drives the plan's local phases — the method's own
// validation, its executable pending rejection — and the reference rewrite
// from the evidence the request's requirement declares. It returns the
// prepared request and the recorded pin.
func preparePlanRequest(t *testing.T, plan adjudication.ReadPlan, req rpc.Request) (rpc.Request, string, error) {
	t.Helper()
	frozen, err := freezePlanRequest(plan, req)
	if err != nil {
		return rpc.Request{}, "", err
	}
	if _, err := frozen.PrepareMethod(context.Background(), plan); err != nil {
		return rpc.Request{}, "", err
	}
	if plan.PendingReject != nil {
		if err := plan.PendingReject(frozen.Request()); err != nil {
			return rpc.Request{}, "", err
		}
	}
	evidence, ok := establishedEvidence(t, plan, frozen.Request())
	pin, err := frozen.PrepareWithReference(plan, evidence, ok, planTestBasis())
	return frozen.Request(), pin, err
}

// resolveCanonical drives the compiled method processor and its processed-only
// resolver with an explicit request. Failed processing retains the source slot.
func resolveCanonical(t *testing.T, req rpc.Request, c adjudication.Corroboration, obs []rpc.Observation) (adjudication.Outcome, error) {
	t.Helper()
	plan := compiledPlan(t, req.Method)
	return adjudication.ResolveObservations(context.Background(), plan.Engine, &c, false, req, obs)
}

func resolveCanonicalPending(t *testing.T, req rpc.Request, obs []rpc.Observation) (adjudication.Outcome, error) {
	t.Helper()
	plan := compiledPlan(t, req.Method)
	return adjudication.ResolveObservations(context.Background(), plan.Engine, nil, true, req, obs)
}

func receiptRequest(t *testing.T) rpc.Request {
	t.Helper()
	var fields struct {
		Hash string `json:"transactionHash"`
	}
	if err := json.Unmarshal(sampleReceipt(t), &fields); err != nil {
		t.Fatal(err)
	}
	return rpc.Request{Method: MethodGetTransactionReceipt, Params: []any{fields.Hash}}
}

func planTestBasis() adjudication.Basis {
	return adjudication.FreezeBasis([]rpc.SourceRef{{ID: "a"}, {ID: "b"}}, adjudication.Corroboration{Mode: rpc.CorroborationMajority, Floor: 2})
}
