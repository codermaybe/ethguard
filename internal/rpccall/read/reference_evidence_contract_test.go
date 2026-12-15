package read

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/internal/rpccall/methods"
	"github.com/codermaybe/ethguard/rpc"
)

// The reference evidence handoff contract between the establishment stage and
// this coordinator. The stage returns the evidence its rounds formed beside
// the error; these tests pin what the coordinator does with each shape:
//
//   - success without evidence fails the read with ErrReferenceRequired
//     immediately — never a fabricated empty reference;
//   - a failed establishment keeps the partial evidence on the decision and
//     never starts the business round;
//   - a second establishment cannot overwrite the first reference.
func probeAnchorRequest() rpc.Request {
	return rpc.Request{Method: probeMethod, Params: []any{"0x1", "latest"}}
}

func probePlanForTest(t *testing.T) adjudication.ReadPlan {
	t.Helper()
	plan, err := methods.CompilePlan(probeSpec())
	if err != nil {
		t.Fatal(err)
	}
	return plan
}

func TestEstablishmentSuccessWithoutEvidenceFailsWithReferenceRequired(t *testing.T) {
	nodes, p := probeNodes(t, "0x64", 2)
	stage := &scriptedStage{noEvidence: true}
	plan := probePlanForTest(t)
	agg := New(p, mustMajorityRule(t), WithReferenceStage(stage), WithPlans(map[string]adjudication.ReadPlan{probeMethod: plan}))
	decision, aggErr := agg.Aggregate(context.Background(), probeAnchorRequest(), TestReceiveLimits())
	if aggErr == nil || decision.Status != rpc.Unknown {
		t.Fatalf("evidence-less success did not fail the read: %+v %v", decision, aggErr)
	}
	if !errors.Is(aggErr, rpc.ErrReferenceRequired) {
		t.Fatalf("error %v does not wrap ErrReferenceRequired", aggErr)
	}
	if !strings.Contains(aggErr.Error(), "anchor:") {
		t.Fatalf("error %v lost the anchor wrapper", aggErr)
	}
	if decision.Reference != nil {
		t.Fatalf("empty reference fabricated: %+v", decision.Reference)
	}
	for _, node := range nodes {
		if len(node.Calls()) != 0 {
			t.Fatalf("business fan-out started without a reference: %+v", node.Calls())
		}
	}
	if len(stage.rounds) != 1 {
		t.Fatalf("establishment ran %d times, want 1", len(stage.rounds))
	}
}

func TestFailedEstablishmentKeepsItsPartialEvidence(t *testing.T) {
	nodes, p := probeNodes(t, "0x64", 2)
	cause := errors.New("reference: fleet disagreed")
	partial := rpc.ReferenceEvidence{
		Tag:    "latest",
		Status: rpc.Unknown,
		Faults: []error{errors.New("source a: connection refused")},
	}
	stage := &scriptedStage{err: cause, failEvidence: &partial}
	plan := probePlanForTest(t)
	agg := New(p, mustMajorityRule(t), WithReferenceStage(stage), WithPlans(map[string]adjudication.ReadPlan{probeMethod: plan}))
	decision, aggErr := agg.Aggregate(context.Background(), probeAnchorRequest(), TestReceiveLimits())
	if aggErr == nil || decision.Status != rpc.Unknown {
		t.Fatalf("failed establishment did not fail the read: %+v %v", decision, aggErr)
	}
	if aggErr.Error() != "anchor: reference: fleet disagreed" {
		t.Fatalf("establishment cause lost: %v", aggErr)
	}
	if decision.Reference == nil {
		t.Fatal("failed establishment dropped the evidence it formed")
	}
	if decision.Reference.Tag != "latest" || decision.Reference.Status != rpc.Unknown {
		t.Fatalf("partial evidence shape changed: %+v", decision.Reference)
	}
	if len(decision.Reference.Faults) != 1 || !strings.Contains(decision.Reference.Faults[0].Error(), "source a: connection refused") {
		t.Fatalf("partial evidence lost its faults: %+v", decision.Reference.Faults)
	}
	for _, node := range nodes {
		if len(node.Calls()) != 0 {
			t.Fatalf("failed establishment still fanned out: %+v", node.Calls())
		}
	}
	if len(stage.rounds) != 1 {
		t.Fatalf("establishment ran %d times, want 1", len(stage.rounds))
	}
}

func TestSecondReferenceAttachFailsClosed(t *testing.T) {
	stage := &scriptedStage{ref: rpc.ReferenceEvidence{Hash: "0xabc", Height: 16, Status: rpc.Corroborated,
		Support: []rpc.SourceRef{{ID: "first"}}, Paths: []rpc.ReferencePath{{Hashes: []string{"0xabc"}}}}}
	agg := New(nil, adjudication.Corroboration{}, WithReferenceStage(stage))
	state := &invocationState{ctx: t.Context(), invocation: beginInvocation(adjudication.Corroboration{}, nil, nil, false)}
	establish := func() *earlyExit {
		return agg.establishPlannedReference(state, time.Now(), probeAnchorRequest(), rpc.ReferenceRequest{Kind: rpc.ReferenceLatest})
	}
	if exit := establish(); exit != nil {
		t.Fatal(exit.err)
	}
	stage.ref.Hash = "0xdef"
	exit := establish()
	if exit == nil || !errors.Is(exit.err, rpc.ErrInvalidRequest) || !strings.Contains(exit.err.Error(), "anchor:") || len(stage.rounds) != 1 {
		t.Fatalf("second establishment did not stop locally: %+v, rounds=%d", exit, len(stage.rounds))
	}
	ref := exit.decision.Reference
	if ref == nil || ref.Hash != "0xabc" {
		t.Fatalf("lost original reference: %+v", ref)
	}
	ref.Support[0].ID = "changed"
	ref.Paths[0].Hashes[0] = "changed"
	again := state.establishedReference()
	if again.Support[0].ID != "first" || again.Paths[0].Hashes[0] != "0xabc" || stage.ref.Support[0].ID != "first" {
		t.Fatalf("delivery aliases reference evidence: %+v", again)
	}
}
