package read

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/codermaybe/ethguard/internal/jsonsafe"
	"strings"
	"testing"
	"time"

	"github.com/codermaybe/ethguard/ethapi"
	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/internal/rpccall/methods"
	"github.com/codermaybe/ethguard/internal/sources/pool"
	nativehttp "github.com/codermaybe/ethguard/internal/sources/transport/http"
	"github.com/codermaybe/ethguard/rpc"
	"github.com/codermaybe/ethguard/rpctest"
)

func declaredReadLimits() ReceiveLimits {
	return ReceiveLimits{ResponseLimit: 4096, IdentityResponseLimit: 256, ReferenceResponseLimit: 2048, DependencyResponseLimit: 1024, MaxRetainedResponseBytes: 4096, Request: adjudication.RequestLimits{MaxBytes: 4096, MaxItems: 256, MaxDepth: 32, MaxDependencies: 16}}
}
func TestWorkloadLimitsHTTPThreeDeclaredClasses(t *testing.T) {
	hash := "0x" + strings.Repeat("a", 64)
	for _, tc := range []struct {
		method string
		params []any
		reply  any
		value  string
	}{
		{methods.MethodGasPrice, nil, "0x7", `"0x7"`},
		{methods.MethodGetCode, []any{"0x" + strings.Repeat("1", 40), map[string]any{"blockHash": hash, "requireCanonical": false}}, "0x0102", `"0x0102"`},
		{methods.MethodGetBlockReceipts, []any{map[string]any{"blockHash": hash, "requireCanonical": false}}, []any{}, `[]`},
	} {
		t.Run(tc.method, func(t *testing.T) {
			node := rpctest.NewNode(1)
			t.Cleanup(node.Close)
			node.Handle(tc.method, rpctest.Value(tc.reply))
			p := fixedPoolWith(t, 1, nil, pool.Member{Name: "s", URL: node.URL(), Dialer: nativehttp.NewDialer()})
			plan, err := methods.PlanFor(tc.method)
			if err != nil {
				t.Fatal(err)
			}
			a := New(p, adjudication.Corroboration{Mode: rpc.CorroborationForwarded}, WithPlans(map[string]adjudication.ReadPlan{tc.method: plan}))
			d, err := a.AggregateStrict(t.Context(), rpc.Request{Method: tc.method, Params: tc.params}, declaredReadLimits())
			if err != nil || d.Status != rpc.Forwarded || string(d.Value) != tc.value || d.Prepared == nil || d.Reference != nil {
				t.Fatalf("declared HTTP read: %+v %v", d, err)
			}
			if len(node.Calls()) != 2 {
				t.Fatalf("unexpected reference/retry network: %v", node.Calls())
			}
		})
	}
}

func TestWorkloadLimitsRejectFactsBeforePrepareAndHTTP(t *testing.T) {
	hash := "0x" + strings.Repeat("a", 64)
	for _, tc := range []struct {
		method string
		params []any
	}{
		{methods.MethodGetBlockByHash, []any{hash, true}},
		{methods.MethodFeeHistory, []any{uint64(64), "latest", []float64{1, 2, 3}}},
		{methods.MethodGetLogs, []any{map[string]any{"fromBlock": "0x1", "toBlock": "0x100"}}},
		{methods.MethodSimulateV1, []any{ethapi.SimulateV1Request{BlockStateCalls: make([]ethapi.BlockStateCall, 128)}, nil}},
	} {
		t.Run(tc.method, func(t *testing.T) {
			node := rpctest.NewNode(1)
			t.Cleanup(node.Close)
			p := fixedPoolWith(t, 1, nil, pool.Member{Name: "s", URL: node.URL(), Dialer: nativehttp.NewDialer()})
			plan, err := methods.PlanFor(tc.method)
			if err != nil {
				t.Fatal(err)
			}
			limits := declaredReadLimits()
			limits.Request.MaxItems = 64
			limits.Request.MaxDependencies = 0
			a := New(p, adjudication.Corroboration{Floor: 1}, WithPlans(map[string]adjudication.ReadPlan{tc.method: plan}))
			d, err := a.AggregateStrict(t.Context(), rpc.Request{Method: tc.method, Params: tc.params}, limits)
			if !errors.Is(err, rpc.ErrMemoryBudget) || d.Status != rpc.Unknown || d.Value != nil || d.Prepared != nil || d.Reference != nil || d.Adjudication.Reason != rpc.ReasonResourceLimit || len(node.Calls()) != 0 {
				t.Fatalf("shape reached preparation/network: %+v %v calls=%v", d, err, node.Calls())
			}
		})
	}
}

func TestWorkloadLimitsDependenciesShareOneMemberCounter(t *testing.T) {
	p, peer, _ := receiveLimitsPool(t, 1)
	snap := adjudication.Corroboration{Floor: 1}
	process := func(ctx context.Context, _ rpc.Request, raw jsonsafe.Value, call rpc.AdmissionCaller) (adjudication.CanonicalResult, error) {
		if _, err := call(ctx, "processor", nil); err != nil {
			return adjudication.CanonicalResult{}, err
		}
		return adjudication.NewCanonicalResult(raw.Raw(), nil)
	}
	plan := &adjudication.ReadPlan{Method: "m", Workload: adjudication.WorkloadHeavy, RequestFacts: func(rpc.Request) (adjudication.WorkloadFacts, error) { return adjudication.WorkloadFacts{}, nil }, Engine: adjudication.NewCanonicalEngine(process, "fixture"), Read: func(ctx context.Context, _ rpc.Request, _ *rpc.ReferenceEvidence, call rpc.AdmissionCaller) (json.RawMessage, error) {
		return call(ctx, "custom-read", nil)
	}, Bind: func(ctx context.Context, _ rpc.Request, _ *rpc.ReferenceEvidence, _ jsonsafe.Value, call rpc.AdmissionCaller) error {
		_, err := call(ctx, "bind-must-not-send", nil)
		return err
	}}
	limits := declaredReadLimits()
	limits.Request.MaxDependencies = 2
	state := &invocationState{ctx: t.Context(), plan: plan, engine: plan.Engine, snap: snap, invocation: beginInvocation(snap, p.VotingMembers(), nil, false), preparedMethod: "m", reference: &rpc.ReferenceEvidence{}, limits: limits}
	a := New(p, snap)
	a.observe(state, p.VotingMembers())
	if exit := a.resolvePhase(state, time.Now()); exit != nil {
		t.Fatal(exit.err)
	}
	d, err := state.resolveValue()
	if !errors.Is(err, rpc.ErrMemoryBudget) || d.Adjudication.Reason != rpc.ReasonResourceLimit || d.Value != nil || len(peer.businessCaps) != 2 || state.slots[0].dependencyUsage.calls != 2 {
		t.Fatalf("dependency quota reset across phases: %+v %v calls=%v", d, err, peer.businessCaps)
	}
	// Explicit zero is no dependency permission; Request{} alone is legacy.
	p2, peer2, _ := receiveLimitsPool(t, 1)
	limits.Request.MaxDependencies = 0
	fresh := &invocationState{ctx: t.Context(), limits: limits, slots: []memberSlot{{Emission: pool.Emission{Src: p2.VotingMembers()[0]}}}}
	if _, err := New(p2, snap).sameSourceCaller(fresh, 0)(t.Context(), "forbidden", nil); !errors.Is(err, rpc.ErrMemoryBudget) || len(peer2.businessCaps) != 0 {
		t.Fatalf("zero dependency cap became unlimited: %v", err)
	}
}

func TestZeroItemLimitAllowsOnlyNoArguments(t *testing.T) {
	p, _, dialer := receiveLimitsPool(t, 1)
	plan := receiveQuantityPlan(t)
	a := New(p, adjudication.Corroboration{Floor: 1}, WithPlans(map[string]adjudication.ReadPlan{plan.Method: plan}))
	limits := declaredReadLimits()
	limits.Request.MaxItems = 0
	limits.Request.MaxDependencies = 0
	req := rpc.Request{Method: plan.Method, Params: []any{"0x1"}}
	if _, err := a.Aggregate(t.Context(), req, limits); !errors.Is(err, rpc.ErrMemoryBudget) || dialer.dials.Load() != 0 {
		t.Fatalf("parameterized request: %v, dials=%d", err, dialer.dials.Load())
	}
	req.Params = nil
	if d, err := a.Aggregate(t.Context(), req, limits); err != nil || string(d.Value) != `"0x1"` {
		t.Fatalf("no arguments: %+v, %v", d, err)
	}
}
