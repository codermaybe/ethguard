package read

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/codermaybe/ethguard/internal/jsonsafe"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/codermaybe/ethguard/ethapi"
	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/internal/rpccall/methods"
	"github.com/codermaybe/ethguard/internal/rpccall/sourcecapture"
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
			a := New(p, adjudication.Corroboration{Mode: rpc.CorroborationForwarded})
			d, err := a.ExecutePlan(t.Context(), rpc.Request{Method: tc.method, Params: tc.params}, plan, true, declaredReadLimits())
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
			a := New(p, adjudication.Corroboration{Floor: 1})
			d, err := a.ExecutePlan(t.Context(), rpc.Request{Method: tc.method, Params: tc.params}, plan, true, limits)
			if !errors.Is(err, rpc.ErrMemoryBudget) || d.Status != rpc.Unknown || d.Value != nil || d.Prepared != nil || d.Reference != nil || d.Adjudication.Reason != rpc.ReasonResourceLimit || len(node.Calls()) != 0 {
				t.Fatalf("shape reached preparation/network: %+v %v calls=%v", d, err, node.Calls())
			}
		})
	}
}

// Exercise the symmetric batch route with the same processor as the streaming
// route; only the engine's collection requirement differs.
type dependencyBatchEngine struct{ adjudication.ReadEngine }

func (dependencyBatchEngine) Corroborating() bool { return false }

func TestWorkloadLimitsDependenciesShareOneMemberCounter(t *testing.T) {
	for _, tc := range []struct {
		name                       string
		members                    int
		maximum                    uint64
		extraFirst, batch, forward bool
	}{
		{name: "exact-three", members: 1, maximum: 3},
		{name: "one-over", members: 1, maximum: 2},
		{name: "explicit-zero", members: 1},
		{name: "three-independent", members: 3, maximum: 3, extraFirst: true},
		{name: "batch", members: 1, maximum: 2, batch: true},
		{name: "forward", members: 1, maximum: 2, batch: true, forward: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			gate := newReadProcessingGate()
			allReading := make(chan struct{})
			var reading atomic.Int32
			nodes := make([]*rpctest.Node, tc.members)
			members := make([]pool.Member, tc.members)
			for i := range nodes {
				node := rpctest.NewNode(1)
				t.Cleanup(node.Close)
				nodes[i] = node
				node.Return("m", "0x1")
				value := "0x1"
				if tc.extraFirst && i == 0 {
					value = "0x2"
				}
				for _, method := range []string{"custom-read", "extra", "processor", "bind"} {
					node.Handle(method, func(c rpctest.Call) (any, error) {
						release, err := gate.Acquire(c.Context)
						if err != nil {
							return nil, err
						}
						release()
						if method == "custom-read" && tc.members == 3 {
							if reading.Add(1) == 3 {
								close(allReading)
							}
							select {
							case <-allReading:
							case <-c.Context.Done():
								return nil, c.Context.Err()
							}
						}
						return value, nil
					})
				}
				members[i] = pool.Member{Name: tc.name + string(rune('a'+i)), URL: node.URL(), Dialer: nativehttp.NewDialer()}
			}
			p := fixedPoolWith(t, 1, nil, members...)
			snap := adjudication.Corroboration{Floor: 1}
			if tc.members == 3 {
				snap.Floor = 2
			}
			if tc.forward {
				snap.Mode = rpc.CorroborationForwarded
			}
			plan := &adjudication.ReadPlan{Method: "m", Workload: adjudication.WorkloadHeavy,
				Engine: adjudication.NewCanonicalEngine(func(ctx context.Context, _ rpc.Request, raw jsonsafe.Value, call rpc.AdmissionCaller) (adjudication.CanonicalResult, error) {
					if _, err := call(ctx, "processor", nil); err != nil {
						return adjudication.CanonicalResult{}, err
					}
					return adjudication.NewCanonicalResult(json.RawMessage(`"0x1"`), nil)
				}, "fixture"),
				Bind: func(ctx context.Context, _ rpc.Request, _ *rpc.ReferenceEvidence, _ jsonsafe.Value, call rpc.AdmissionCaller) error {
					_, err := call(ctx, "bind", nil)
					return err
				},
			}
			if tc.batch && !tc.forward {
				plan.Engine = dependencyBatchEngine{plan.Engine}
			}
			if !tc.batch {
				plan.Read = func(ctx context.Context, _ rpc.Request, _ *rpc.ReferenceEvidence, call rpc.AdmissionCaller) (json.RawMessage, rpc.Interpretation, error) {
					raw, err := call(ctx, "custom-read", nil)
					if err == nil && tc.extraFirst && string(raw) == `"0x2"` {
						_, err = call(ctx, "extra", nil)
					}
					return raw, rpc.Interpretation{}, err
				}
			}
			limits := declaredReadLimits()
			limits.Request.MaxDependencies = tc.maximum
			capture := sourcecapture.New(sourcecapture.Config{BudgetBytes: 1 << 20})
			state := &invocationState{ctx: ctx, sourceCapture: capture, plan: plan, basis: testInvocation(snap, p.VotingMembers()), preparedMethod: "m", reference: &rpc.ReferenceEvidence{}, limits: limits}
			a := New(p, snap, WithDecodeGate(gate))
			a.observe(state, p.VotingMembers())
			if exit := a.resolvePhase(state, time.Now()); exit != nil {
				t.Fatal(exit.err)
			}
			d, err := state.resolveValue()
			wantFailure := tc.maximum < 3 && !tc.batch
			if wantFailure {
				if !errors.Is(err, rpc.ErrMemoryBudget) || d.Value != nil || d.Adjudication.Reason != rpc.ReasonResourceLimit {
					t.Fatalf("quota result: %+v %v", d, err)
				}
			} else if err != nil || string(d.Value) != `"0x1"` {
				t.Fatalf("accepted result: %+v %v", d, err)
			}
			if len(state.slots) != tc.members || len(gate.permits) != 0 {
				t.Fatal("membership or D ownership lost")
			}
			if tc.extraFirst {
				if len(d.Sources) != 3 || d.Adjudication.Required != 2 || len(d.Support) != 2 || !errors.Is(adjudication.SourceCause(state.slots[0].sourceFacts(), false), rpc.ErrMemoryBudget) {
					t.Fatalf("one exhausted source changed fixed-basis majority: %+v", d)
				}
				for _, supporter := range d.Support {
					if supporter == p.VotingMembers()[0].Ref() {
						t.Fatal("exhausted source contributed support")
					}
				}
			}
			for i, node := range nodes {
				want := []string{"custom-read", "processor", "bind"}
				if tc.batch {
					want = []string{"processor", "bind"}
				}
				if tc.extraFirst && i == 0 {
					want = []string{"custom-read", "extra", "processor"}
				}
				if uint64(len(want)) > tc.maximum {
					want = want[:tc.maximum]
				}
				var actual []string
				for _, c := range node.Calls() {
					if c.Method != "eth_chainId" && c.Method != "m" {
						actual = append(actual, c.Method)
					}
				}
				if strings.Join(actual, ",") != strings.Join(want, ",") || state.slots[i].dependencyUsage.calls != uint64(len(want)) {
					t.Fatalf("source %d calls=%v want=%v", i, actual, want)
				}
				var evidence []string
				for _, item := range capture.Snapshot().Raw {
					if item.Stage != "dependency" || item.Source != p.VotingMembers()[i].Ref() {
						continue
					}
					value := `"0x1"`
					if tc.extraFirst && i == 0 {
						value = `"0x2"`
					}
					if item.Error != "" || string(item.Value) != value {
						t.Fatalf("dependency fact: %+v", item)
					}
					evidence = append(evidence, item.Method)
				}
				if strings.Join(evidence, ",") != strings.Join(want, ",") {
					t.Fatalf("source %d evidence=%v want=%v", i, evidence, want)
				}
			}
		})
	}
}

func TestZeroItemLimitAllowsOnlyNoArguments(t *testing.T) {
	p, _, dialer := receiveLimitsPool(t, 1)
	plan := receiveQuantityPlan(t)
	a := New(p, adjudication.Corroboration{Floor: 1})
	limits := declaredReadLimits()
	limits.Request.MaxItems = 0
	limits.Request.MaxDependencies = 0
	req := rpc.Request{Method: plan.Method, Params: []any{"0x1"}}
	if _, err := a.ExecutePlan(t.Context(), req, plan, false, limits); !errors.Is(err, rpc.ErrMemoryBudget) || dialer.dials.Load() != 0 {
		t.Fatalf("parameterized request: %v, dials=%d", err, dialer.dials.Load())
	}
	req.Params = nil
	if d, err := a.ExecutePlan(t.Context(), req, plan, false, limits); err != nil || string(d.Value) != `"0x1"` {
		t.Fatalf("no arguments: %+v, %v", d, err)
	}
}
