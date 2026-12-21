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
// through PlanFor, using the same fresh method factories as Runtime.

// registeredPlan obtains the method-owned plan through the shared inventory.
func registeredPlan(t *testing.T, method string) adjudication.ReadPlan {
	t.Helper()
	plan, err := PlanFor(method)
	if err != nil {
		t.Fatalf("%s: validate plan: %v", method, err)
	}
	return plan
}

// planResolver uses the exact registered engine. Tests supply invocation
// snapshots explicitly through ResolveObservations.
func planResolver(t *testing.T, method string) adjudication.ReadEngine {
	t.Helper()
	return registeredPlan(t, method).Engine
}

// processEngineRawForTest runs the registered processing seam and extracts its
// one-source canonical delivery. Admission failures keep their exact cause.
func processEngineRawForTest(ctx context.Context, engine adjudication.ReadEngine, req rpc.Request, raw json.RawMessage, call rpc.AdmissionCaller) (adjudication.CanonicalResult, error) {
	view, err := jsonsafe.Parse(raw)
	if err != nil {
		return adjudication.CanonicalResult{}, err
	}
	frozen, err := freezeRequestForTest(req)
	if err != nil {
		return adjudication.CanonicalResult{}, err
	}
	obs := rpc.Observation{Attempted: true, Source: rpc.SourceRef{ID: "fixture"}, Response: rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeCompleted}, Answer: rpc.Answer{Kind: rpc.AnswerResult, Result: raw}}}
	slot := engine.Process(ctx, frozen.Request(), obs, view, call)
	if err := adjudication.SourceCause(slot.Source, engine.AcceptsProtocolError()); err != nil {
		return adjudication.CanonicalResult{}, err
	}
	outcome, err := adjudication.Resolve(engine, &adjudication.Corroboration{Floor: 1}, false, []adjudication.SlotObservation{slot})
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
	request, err := plan.ReferenceRequirement(req)
	if err != nil {
		t.Fatal(err)
	}
	return fixtureEvidence(request, fixtureHash)
}

func fixtureEvidence(request rpc.ReferenceRequest, hash string) (rpc.ReferenceEvidence, bool) {
	if request.Kind == "" {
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
	return rpc.ReferenceEvidence{Hash: hash, Height: height, Status: rpc.Corroborated, Tag: tag}, true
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
	if err := plan.CheckPending(frozen.Request()); err != nil {
		return rpc.Request{}, "", err
	}
	request, err := plan.ReferenceRequirement(frozen.Request())
	if err != nil {
		return rpc.Request{}, "", err
	}
	evidence, ok := fixtureEvidence(request, fixtureHash)
	pin, _, err := frozen.PrepareWithReference(plan, evidence, ok, planTestBasis())
	return frozen.Request(), pin, err
}

// resolveCanonical drives the registered method processor and its processed-only
// resolver with an explicit request. Failed processing retains the source slot.
func resolveCanonical(t *testing.T, req rpc.Request, c adjudication.Corroboration, obs []rpc.Observation) (adjudication.Outcome, error) {
	t.Helper()
	plan := registeredPlan(t, req.Method)
	return adjudication.ResolveObservations(context.Background(), plan.Engine, &c, false, req, obs)
}

func resolveCanonicalPending(t *testing.T, req rpc.Request, obs []rpc.Observation) (adjudication.Outcome, error) {
	t.Helper()
	plan := registeredPlan(t, req.Method)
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
