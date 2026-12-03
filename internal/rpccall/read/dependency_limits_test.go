package read

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/internal/sources/pool"
	"github.com/codermaybe/ethguard/internal/sources/transport"
	nativehttp "github.com/codermaybe/ethguard/internal/sources/transport/http"
	"github.com/codermaybe/ethguard/rpc"
	"github.com/codermaybe/ethguard/rpctest"
)

type limitsReferenceStage struct {
	scriptedStage
	received []ReceiveLimits
}

func (s *limitsReferenceStage) EstablishBounded(ctx context.Context, in adjudication.Invocation, req rpc.ReferenceRequest, limits ReceiveLimits) (*rpc.ReferenceEvidence, error) {
	s.received = append(s.received, limits)
	return s.Establish(ctx, in, req)
}

func TestDependencyLimitsEffectiveCeilingsAndInvalidPreflight(t *testing.T) {
	limits := ReceiveLimits{ResponseLimit: 1024, IdentityResponseLimit: 256}
	if limits.ReferenceCeiling() != 1024 || limits.DependencyCeiling() != 1024 {
		t.Fatal("legacy two-cap fallback changed")
	}
	limits.ReferenceResponseLimit, limits.DependencyResponseLimit = 2048, 512
	if limits.ReferenceCeiling() != 2048 || limits.DependencyCeiling() != 512 {
		t.Fatal("explicit ceilings ignored")
	}
	for _, bad := range []ReceiveLimits{
		{ResponseLimit: 1024, IdentityResponseLimit: 256, ReferenceResponseLimit: -1},
		{ResponseLimit: 1024, IdentityResponseLimit: 256, DependencyResponseLimit: math.MaxInt64},
		{ResponseLimit: 1024, IdentityResponseLimit: 256, MaxRetainedResponseBytes: -1},
	} {
		p, _, dialer := receiveLimitsPool(t, 1)
		plan := receiveQuantityPlan(t)
		_, err := New(p, adjudication.Corroboration{Floor: 1}, WithPlans(map[string]adjudication.ReadPlan{plan.Method: plan})).AggregateStrict(t.Context(), rpc.Request{Method: plan.Method}, bad)
		if !errors.Is(err, rpc.ErrInvalidRequest) || dialer.dials.Load() != 0 {
			t.Fatalf("invalid ceiling reached network: %v", err)
		}
	}
}

func TestDependencyLimitsBoundedReferencePortAndResourceFacts(t *testing.T) {
	for _, failure := range []bool{false, true} {
		p, _, dialer := receiveLimitsPool(t, 1)
		limits := ReceiveLimits{ResponseLimit: 2048, IdentityResponseLimit: 128, ReferenceResponseLimit: 512, DependencyResponseLimit: 256, MaxRetainedResponseBytes: 1024}
		local := &transport.BodyLimitError{Limit: 512, Source: transport.LocalMethodCap}
		stage := &limitsReferenceStage{scriptedStage: scriptedStage{ref: rpc.ReferenceEvidence{Hash: "0xabc", Height: 3, Status: rpc.Corroborated}}}
		if failure {
			stage.err = local
			stage.failEvidence = &rpc.ReferenceEvidence{Tag: "latest", Adjudication: rpc.Adjudication{Reason: rpc.ReasonResourceLimit}}
		}
		snap := adjudication.Corroboration{Floor: 1}
		state := &invocationState{ctx: t.Context(), limits: limits, invocation: beginInvocation(snap, p.VotingMembers(), nil, false), plan: &adjudication.ReadPlan{Reference: adjudication.ReferenceSpec{ImplicitTag: "latest"}}}
		a := New(p, snap, WithReferenceStage(stage))
		if err := a.checkReferenceCapability(state, rpc.Request{Method: "m"}); err != nil {
			t.Fatal(err)
		}
		var ref rpc.ReferenceEvidence
		ok := false
		exit := a.establishPlannedReference(state, time.Now(), rpc.Request{Method: "m"}, rpc.ReferenceRequest{Kind: rpc.ReferenceLatest}, &ref, &ok)
		if len(stage.received) != 1 || stage.received[0] != limits || dialer.dials.Load() != 0 {
			t.Fatal("reference port lost limits or sent business")
		}
		if failure {
			if exit == nil || !errors.Is(exit.err, local) || exit.decision.Adjudication.Reason != rpc.ReasonResourceLimit || exit.decision.Reference == nil || exit.decision.Prepared != nil {
				t.Fatalf("reference local failure lost facts: %+v", exit)
			}
		} else if exit != nil || !ok || ref.Hash != "0xabc" {
			t.Fatalf("reference capability failed: %+v", exit)
		}
		a.stage = &scriptedStage{}
		if err := a.checkReferenceCapability(state, rpc.Request{Method: "m"}); !errors.Is(err, transport.ErrBoundedReadUnsupported) || errors.Is(err, rpc.ErrMemoryBudget) {
			t.Fatalf("missing reference capability misclassified: %v", err)
		}
	}
}

func TestDependencyLimitsSameSourceUsesBothCeilings(t *testing.T) {
	p, peer, _ := receiveLimitsPool(t, 1)
	state := &invocationState{ctx: t.Context(), limits: ReceiveLimits{ResponseLimit: 1024, IdentityResponseLimit: 128, DependencyResponseLimit: 256}, slots: []memberSlot{{Emission: pool.Emission{Src: p.VotingMembers()[0]}}}}
	raw, err := New(p, adjudication.Corroboration{Floor: 1}).sameSourceCaller(state, 0)(t.Context(), "dependency", nil)
	if err != nil || string(raw) != `"0x1"` || len(peer.businessCaps) != 1 || peer.businessCaps[0] != 256 || len(peer.identityCaps) != 1 || peer.identityCaps[0] != 128 || peer.legacyCalls.Load() != 0 || peer.legacyProbes.Load() != 0 {
		t.Fatalf("same-source caps lost: %s %v caps=%v/%v", raw, err, peer.businessCaps, peer.identityCaps)
	}
}

func TestDependencyLimitsCompositeHTTPRejectsBeforeNextAppend(t *testing.T) {
	node := rpctest.NewNode(1)
	t.Cleanup(node.Close)
	node.Handle("chunk", rpctest.Value(strings.Repeat("x", 70)))
	p := fixedPoolWith(t, 1, nil, pool.Member{Name: "s", URL: node.URL(), Dialer: nativehttp.NewDialer()})
	snap := adjudication.Corroboration{Floor: 1}
	var appended atomic.Int32
	plan := &adjudication.ReadPlan{Method: "m", Resolver: adjudication.Strict(rpc.CanonicalJSON), Read: func(ctx context.Context, _ rpc.Request, _ *rpc.ReferenceEvidence, call rpc.AdmissionCaller) (json.RawMessage, error) {
		var chunks []json.RawMessage
		for range 3 {
			raw, err := call(ctx, "chunk", nil)
			if err != nil {
				return nil, err
			}
			chunks = append(chunks, raw)
			appended.Add(1)
		}
		return json.Marshal(chunks)
	}}
	state := &invocationState{ctx: t.Context(), plan: plan, snap: snap, invocation: beginInvocation(snap, p.VotingMembers(), nil, false), preparedMethod: "m", reference: &rpc.ReferenceEvidence{Hash: "0xabc"}, limits: ReceiveLimits{ResponseLimit: 1024, IdentityResponseLimit: 128, DependencyResponseLimit: 256, MaxRetainedResponseBytes: 200}}
	a := New(p, snap)
	a.collectPhase(state, p.VotingMembers())
	a.admitPhase(state)
	if exit := a.resolvePhase(state, time.Now()); exit != nil {
		t.Fatal(exit.err)
	}
	d, err := state.resolveValue()
	var limit *transport.BodyLimitError
	if !errors.Is(err, rpc.ErrMemoryBudget) || !errors.As(err, &limit) || limit.Limit != 56 || appended.Load() != 2 || d.Adjudication.Reason != rpc.ReasonResourceLimit || d.Value != nil {
		t.Fatalf("composite retained past budget: %+v %v appended=%d", d, err, appended.Load())
	}
	business := 0
	for _, call := range node.Calls() {
		if call.Method == "chunk" {
			business++
		}
	}
	if business != 3 {
		t.Fatalf("local cap retried: %v", node.Calls())
	}
	if h := p.VotingMembers()[0].Health(); h.Successes != 0 || h.Failures != 0 {
		t.Fatalf("local composite charged health: %+v", h)
	}
}

func TestDependencyLimitsCompositeZeroRemainingStopsBeforeCall(t *testing.T) {
	p, peer, _ := receiveLimitsPool(t, 1)
	snap := adjudication.Corroboration{Floor: 1}
	plan := &adjudication.ReadPlan{Method: "m", Resolver: adjudication.Strict(rpc.CanonicalJSON), Read: func(ctx context.Context, _ rpc.Request, _ *rpc.ReferenceEvidence, call rpc.AdmissionCaller) (json.RawMessage, error) {
		if _, err := call(ctx, "first", nil); err != nil {
			return nil, err
		}
		return call(ctx, "must-not-send", nil)
	}}
	state := &invocationState{ctx: t.Context(), plan: plan, snap: snap, invocation: beginInvocation(snap, p.VotingMembers(), nil, false), preparedMethod: "m", reference: &rpc.ReferenceEvidence{}, limits: ReceiveLimits{ResponseLimit: 1024, IdentityResponseLimit: 128, MaxRetainedResponseBytes: 5}}
	New(p, snap).collectPhase(state, p.VotingMembers())
	if len(peer.businessCaps) != 1 || !errors.Is(adjudication.SourceCause(state.slots[0].sourceFacts(), false), rpc.ErrMemoryBudget) {
		t.Fatalf("exhausted composite sent another dependency: caps=%v err=%v", peer.businessCaps, state.collectErr)
	}
}
