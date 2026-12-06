package client

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/internal/rpccall/methods"
	"github.com/codermaybe/ethguard/internal/rpccall/sourcecapture"
	"github.com/codermaybe/ethguard/internal/runtime"
	"github.com/codermaybe/ethguard/observe"
	"github.com/codermaybe/ethguard/rpc"
	"github.com/codermaybe/ethguard/rpctest"
)

func clientRawMemoryPolicy(t *testing.T, members, roots int, duplex bool) (*runtime.CallMemoryPolicy, uint64) {
	t.Helper()
	policy := nativeMemoryPolicy(members)
	if duplex {
		policy = clientDuplexMemoryPolicy()
	}
	policy.BaselineBytes = 1 << 20
	policy.MaxCalls, policy.MaxWaiters = 4, 2
	policy.Heavy.FixedBytes, policy.Heavy.PerMemberBytes = 8<<20, 1<<20
	policy.Heavy.Limits.Request = adjudication.RequestLimits{MaxBytes: 4096, MaxItems: 128, MaxDepth: 8, MaxDependencies: 4}
	policy.Heavy.Limits.ResponseLimit = 32 << 10
	if duplex {
		policy.Heavy.Limits.ResponseLimit = 4096
	}
	optional, err := sourcecapture.ControlledWorksetBytes(sourcecapture.Config{BudgetBytes: clientEvidenceLimit})
	if err != nil {
		t.Fatal(err)
	}
	policy.EvidenceBytes = optional
	amount := clientWorksetAmount(policy.Heavy, members)
	policy.CapacityBytes = policy.BaselineBytes + policy.EvidenceBytes + uint64(members)*policy.Duplex.ResidentBytes + uint64(roots)*amount
	return policy, amount
}

func clientRawNodes(t *testing.T, count int) []*rpctest.Node {
	t.Helper()
	nodes := make([]*rpctest.Node, count)
	for i := range nodes {
		nodes[i] = rpctest.NewNode(1)
		t.Cleanup(nodes[i].Close)
	}
	return nodes
}

func clientRawOpen(t *testing.T, nodes []*rpctest.Node, policy *runtime.CallMemoryPolicy, recorder observe.Recorder) *Client {
	t.Helper()
	cfg := Config{ChainID: 1, Recorder: recorder}
	for _, node := range nodes {
		cfg.Endpoints = append(cfg.Endpoints, node.URL())
	}
	c, err := openWithCallMemory(cfg, policy)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)
	return c
}

func TestRawSampleMemoryHTTPCompleteResponsesFrozenParamsAndUnusedCapture(t *testing.T) {
	nodes := clientRawNodes(t, 3)
	const method = "debug_unregistered"
	large := json.RawMessage(`"` + strings.Repeat("x", 8192) + `"`)
	for i, node := range nodes {
		if i == 2 {
			node.FailWithData(method, 3, "raw rejection", large, true)
		} else {
			node.ReturnRaw(method, large)
		}
	}
	policy, amount := clientRawMemoryPolicy(t, 3, 1, false)
	var events atomic.Int32
	c := clientRawOpen(t, nodes, policy, memoryRecorder(func(observe.DecisionEvent) { events.Add(1) }))
	ctx, capture := evidenceContext(t, t.Context())
	param := new(sampleChangingParam)
	observations, err := c.Sample(ctx, method, "latest", param)
	if err != nil || len(observations) != 3 || param.calls.Load() != 1 || events.Load() != 0 || c.runtime.CallMemoryUsage().PeakReservedBytes != amount {
		t.Fatalf("raw root changed execution: count=%d marshal=%d events=%d err=%v", len(observations), param.calls.Load(), events.Load(), err)
	}
	for i, observation := range observations {
		if observation.Source.ID != nodes[i].URL() || !observation.Attempted || len(observation.Evidence) != 0 || observation.Response.Exchange.Progress != rpc.ExchangeCompleted {
			t.Fatalf("raw source order/facts changed: %+v", observation)
		}
		business := 0
		for _, call := range nodes[i].Calls() {
			if call.Method == methods.MethodChainID {
				continue
			}
			if call.Method != method || len(call.Params) != 2 || string(call.Params[0]) != `"latest"` || string(call.Params[1]) != `{"revision":1}` {
				t.Fatalf("raw request used a method plan or repeated freeze: %+v", call)
			}
			business++
		}
		if business != 1 || c.Sources()[i].Health.Failures != 0 || c.Sources()[i].Health.Successes != 1 {
			t.Fatal("raw sample changed fanout or health")
		}
	}
	if string(observations[0].Response.Answer.Result) != string(large) || string(observations[1].Response.Answer.Result) != string(large) || observations[2].Response.Answer.RPCError.DataPresence != rpc.ErrorDataPresenceValue || string(observations[2].Response.Answer.RPCError.Data) != string(large) {
		t.Fatal("sample truncated full results or error data")
	}
	observations[0].Response.Answer.Result[1] = '!'
	observations[2].Response.Answer.RPCError.Data[1] = '!'
	if observations[1].Response.Answer.Result[1] != 'x' || large[1] != 'x' {
		t.Fatal("sample responses alias")
	}
	if _, ok, err := capture.Result(); ok || err != nil || capture.state != captureUnbound {
		t.Fatalf("Sample consumed caller capture: %v / %v", ok, err)
	}
	assertEvidenceIdle(t, c)
	// The exact same handle remains usable by the next public decision root.
	result, err := c.Call(ctx, methods.MethodChainID)
	if err != nil || result.Decision == nil || result.SourceEvidence == nil || !reflect.DeepEqual(evidenceCapture(t, capture), result) {
		t.Fatalf("Sample spoiled next capture: %+v / %v", result, err)
	}
	assertEvidenceIdle(t, c)
}

func TestRawSampleMemoryDefaultEligibilityOmitsGatedSources(t *testing.T) {
	for _, gate := range []string{"identity", "cooldown"} {
		t.Run(gate, func(t *testing.T) {
			var ordinary []string
			for _, controlled := range []bool{false, true} {
				t.Run(fmt.Sprint(controlled), func(t *testing.T) {
					nodes := clientRawNodes(t, 3)
					if gate == "identity" {
						nodes[1] = rpctest.NewNode(2)
						t.Cleanup(nodes[1].Close)
					}
					for i, node := range nodes {
						node.ReturnRaw("debug_gated", json.RawMessage(fmt.Sprintf(`"source-%d"`, i)))
					}
					warmups := 1
					if gate == "cooldown" {
						nodes[1].FailHTTP("debug_gated", 503)
						warmups = 3 // Existing pool failure threshold.
					}
					var policy *runtime.CallMemoryPolicy
					var amount uint64
					if controlled {
						policy, amount = clientRawMemoryPolicy(t, 3, 1, false)
						// Exactly one complete Heavy workset remains after B/E.
						if policy.CapacityBytes != policy.BaselineBytes+policy.EvidenceBytes+amount {
							t.Fatal("fixture has spare call capacity")
						}
					}
					c := clientRawOpen(t, nodes, policy, nil)
					for range warmups {
						observations, err := c.Sample(t.Context(), "debug_gated", "latest")
						if err != nil || len(observations) != 3 {
							t.Fatalf("initial gate observations=%d / %v", len(observations), err)
						}
					}
					beforeCalls, beforeHealth := len(nodes[1].Calls()), c.Sources()[1].Health
					observations, err := c.Sample(t.Context(), "debug_gated", "latest")
					if err != nil || len(observations) != 2 || observations[0].Source.ID != nodes[0].URL() || observations[1].Source.ID != nodes[2].URL() || len(nodes[1].Calls()) != beforeCalls || !reflect.DeepEqual(c.Sources()[1].Health, beforeHealth) {
						t.Fatalf("raw collection restored a gated voting slot: %+v / %v", observations, err)
					}
					got := make([]string, len(observations))
					for i, observation := range observations {
						if !observation.Attempted || len(observation.Evidence) != 0 || observation.Response.Err() != nil {
							t.Fatal("eligible sample observation changed")
						}
						got[i] = string(observation.Response.Answer.Result)
					}
					if !controlled {
						ordinary = got
					} else if !reflect.DeepEqual(got, ordinary) || c.runtime.CallMemoryUsage().PeakReservedBytes != amount {
						t.Fatalf("controlled eligibility differs: got=%v ordinary=%v", got, ordinary)
					}
					assertEvidenceIdle(t, c)
				})
			}
		})
	}
}

func TestRawSampleMemoryRealDuplexCapsAndCleanup(t *testing.T) {
	for _, kind := range []string{"wss", "ipc"} {
		for _, responseLimit := range []int64{4096, 128} {
			t.Run(fmt.Sprintf("%s/%d", kind, responseLimit), func(t *testing.T) {
				var requests atomic.Int32
				endpoint, peer := clientHeadMemoryPeer(t, kind, nil, func(method string, params []json.RawMessage) (json.RawMessage, error) {
					if method != "debug_duplex" || len(params) != 1 || string(params[0]) != `"latest"` {
						t.Errorf("raw duplex request changed: %s / %s", method, params)
					}
					requests.Add(1)
					return json.RawMessage(`"` + strings.Repeat("y", 512) + `"`), nil
				})
				policy, amount := clientRawMemoryPolicy(t, 1, 1, true)
				policy.Heavy.Limits.ResponseLimit = responseLimit
				c, err := openWithCallMemory(Config{ChainID: 1, Endpoints: []string{endpoint}}, policy)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(c.Close)
				observations, err := c.Sample(t.Context(), "debug_duplex", "latest")
				if len(observations) != 1 || requests.Load() != 1 || peer.connections.Load() != 1 || c.runtime.CallMemoryUsage().PeakReservedBytes != amount {
					t.Fatalf("duplex raw did not execute one complete root: %d / %v", len(observations), err)
				}
				if responseLimit == 128 {
					if !errors.Is(observations[0].Response.Err(), rpc.ErrMemoryBudget) || c.Sources()[0].Health.Failures != 0 || c.Sources()[0].Health.Successes != 0 {
						t.Fatalf("local raw cap harmed peer: %+v / %v", observations[0], err)
					}
				} else if err != nil || len(observations[0].Response.Answer.Result) != 514 || c.Sources()[0].Health.Successes != 1 {
					t.Fatalf("complete duplex raw response: %+v / %v", observations[0], err)
				}
				if value, _, err := c.ChainID(t.Context()); err != nil || value == nil || peer.connections.Load() != 1 {
					t.Fatalf("raw cap closed shared connection: %v", err)
				}
				assertEvidenceIdle(t, c)
				c.Close()
				waitMemoryState(t, c, func(u runtime.CallMemoryUsage) bool { return u.Residents == 0 })
				if c.runtime.CallMemoryUsage().TotalReservedBytes != policy.BaselineBytes+policy.EvidenceBytes {
					t.Fatal("raw duplex owner leaked after close")
				}
			})
		}
	}
}

func TestRawSampleMemoryRequestBudgetReachesOpaqueFreeze(t *testing.T) {
	for _, scenario := range []string{"exact", "escaped method", "opaque product", "plain input", "long method", "nil", "empty"} {
		t.Run(scenario, func(t *testing.T) {
			nodes := clientRawNodes(t, 1)
			method := "m"
			if scenario == "escaped method" {
				method = "<"
			}
			nodes[0].ReturnRaw(method, json.RawMessage(`true`))
			policy, _ := clientRawMemoryPolicy(t, 1, 1, false)
			policy.Heavy.Limits.Request.MaxBytes = 16
			c := clientRawOpen(t, nodes, policy, nil)
			param := &nativeMemoryMarshaler{value: `"123456"`}
			params := []any{param}
			success := scenario == "exact" || scenario == "nil" || scenario == "empty"
			wantMarshal := int32(1)
			switch scenario {
			case "opaque product":
				param.value = `"1234567"`
			case "plain input":
				params, wantMarshal = []any{strings.Repeat("x", 20)}, 0
			case "long method":
				method, wantMarshal = strings.Repeat("x", 17), 0
			case "nil":
				params, wantMarshal = nil, 0
			case "empty":
				params, wantMarshal = []any{}, 0
			}
			observations, err := c.Sample(t.Context(), method, params...)
			if param.calls.Load() != wantMarshal {
				t.Fatalf("raw marshaler calls=%d want=%d", param.calls.Load(), wantMarshal)
			}
			if success {
				if err != nil || len(observations) != 1 {
					t.Fatalf("exact raw request rejected: %+v / %v", observations, err)
				}
				calls := nodes[0].Calls()
				last := calls[len(calls)-1]
				if scenario == "nil" && last.Params != nil || scenario == "empty" && (last.Params == nil || len(last.Params) != 0) {
					t.Fatalf("nil/empty raw params collapsed: %+v", last)
				}
			} else if !errors.Is(err, rpc.ErrMemoryBudget) || len(observations) != 0 || len(nodes[0].Calls()) != 0 || len(err.Error()) > 256 {
				t.Fatalf("raw request exceeded shared method/params cap: %+v / %v", observations, err)
			}
			assertEvidenceIdle(t, c)
		})
	}
}

func TestRawSampleMemoryAdmissionRejectsBeforeMarshalOrEvidence(t *testing.T) {
	for _, reason := range []string{"capacity", "minimum", "foreign capture", "closed"} {
		t.Run(reason, func(t *testing.T) {
			nodes := clientRawNodes(t, 1)
			policy, amount := clientRawMemoryPolicy(t, 1, 1, false)
			if reason == "capacity" {
				policy.CapacityBytes = policy.BaselineBytes + policy.EvidenceBytes + amount - 1
			}
			if reason == "minimum" {
				policy.Heavy.FixedBytes, policy.Heavy.PerMemberBytes = 1, 1
				policy.Heavy.Limits.Request.MaxBytes = 32 << 20
			}
			c := clientRawOpen(t, nodes, policy, nil)
			ctx, capture := evidenceContext(t, t.Context())
			foreign := sourcecapture.New(sourcecapture.Config{BudgetBytes: 1024})
			if reason == "foreign capture" {
				ctx = sourcecapture.WithCapture(ctx, foreign)
			}
			if reason == "closed" {
				c.Close()
			}
			param := new(sampleChangingParam)
			observations, err := c.Sample(ctx, "debug_raw", param)
			want := rpc.ErrMemoryBudget
			if reason == "foreign capture" {
				want = rpc.ErrInvalidRequest
			} else if reason == "closed" {
				want = ErrPoolClosed
			}
			if !errors.Is(err, want) || len(observations) != 0 || param.calls.Load() != 0 || len(nodes[0].Calls()) != 0 || c.runtime.CallMemoryUsage().PeakReservedBytes != 0 || foreign.Snapshot().Dropped != 0 || len(foreign.Snapshot().Raw) != 0 {
				t.Fatalf("raw rejection performed work: %+v / %v", observations, err)
			}
			if capture.state != captureUnbound {
				t.Fatal("rejected raw root touched capture")
			}
			assertEvidenceIdle(t, c)
		})
	}
}

type rawMemoryCallbackParam struct{ callback func() ([]byte, error) }

func (p rawMemoryCallbackParam) MarshalJSON() ([]byte, error) { return p.callback() }

func TestRawSampleMemoryMarshalerOutsideDAndCloseKeepsOwnership(t *testing.T) {
	nodes := clientRawNodes(t, 1)
	policy, amount := clientRawMemoryPolicy(t, 1, 2, false)
	c := clientRawOpen(t, nodes, policy, nil)
	entered, resume := make(chan struct{}), make(chan struct{})
	unblock := sync.OnceFunc(func() { close(resume) })
	defer unblock()
	var calls atomic.Int32
	param := rawMemoryCallbackParam{callback: func() ([]byte, error) {
		calls.Add(1)
		close(entered)
		<-resume
		c.Close() // A root waitgroup or D held around user code would deadlock.
		if usage := c.runtime.CallMemoryUsage(); usage.ReservedBytes != amount || usage.Entries != 1 || !usage.Closed || usage.EvidenceReservedBytes != 0 {
			t.Errorf("synchronous Close refunded running raw root: %+v", usage)
		}
		return []byte(`1`), nil
	}}
	ctx, capture := evidenceContext(t, t.Context())
	done := make(chan error, 1)
	go func() { _, err := c.Sample(ctx, "debug_raw", param); done <- err }()
	memoryReceive(t, entered)
	if _, result, err := c.ChainID(t.Context()); err != nil || result.Decision == nil {
		t.Fatalf("another root could not borrow D during raw marshaler: %v", err)
	}
	unblock()
	if err := memoryReceive(t, done); !errors.Is(err, ErrPoolClosed) || calls.Load() != 1 || capture.state != captureUnbound {
		t.Fatalf("raw marshaler close contract: %v", err)
	}
	for _, call := range nodes[0].Calls() {
		if call.Method != methods.MethodChainID {
			t.Fatal("raw body dispatched after synchronous Close")
		}
	}
	assertEvidenceIdle(t, c)
}

func TestRawSampleMemoryCancellationRetainsPartialWhileCloneWaitsForD(t *testing.T) {
	for _, closeOwner := range []bool{false, true} {
		t.Run(fmt.Sprint(closeOwner), func(t *testing.T) {
			nodes := clientRawNodes(t, 2)
			started := make(chan struct{}, 1)
			nodes[0].ReturnRaw("debug_partial", json.RawMessage(`"formed"`))
			nodes[1].Handle("debug_partial", func(call rpctest.Call) (any, error) {
				started <- struct{}{}
				<-call.Context.Done()
				return nil, call.Context.Err()
			})
			policy, amount := clientRawMemoryPolicy(t, 2, 2, false)
			c := clientRawOpen(t, nodes, policy, nil)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			type completed struct {
				observations []rpc.Observation
				err          error
			}
			done := make(chan completed, 1)
			go func() { observations, err := c.Sample(ctx, "debug_partial"); done <- completed{observations, err} }()
			memoryReceive(t, started)
			waitMemoryState(t, c, func(runtime.CallMemoryUsage) bool { return c.Sources()[0].Health.Successes == 1 })
			holder, _, err := c.runtime.BeginCall(t.Context(), runtime.CallEntryNativeRead, methods.MethodChainID)
			if err != nil {
				t.Fatal(err)
			}
			defer holder.Release()
			releaseD, err := holder.AcquireProcessing(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			defer releaseD()
			if closeOwner {
				closed := make(chan struct{})
				go func() { c.Close(); close(closed) }()
				memoryReceive(t, closed)
			} else {
				cancel()
			}
			if usage := c.runtime.CallMemoryUsage(); usage.ReservedBytes <= amount || usage.Entries != 2 || len(done) != 0 {
				t.Fatalf("raw cancellation refunded before required clone: %+v", usage)
			}
			releaseD()
			got := memoryReceive(t, done)
			if !errors.Is(got.err, context.Canceled) || errors.Is(got.err, ErrPoolClosed) != closeOwner || len(got.observations) != 2 || string(got.observations[0].Response.Answer.Result) != `"formed"` || !got.observations[1].Attempted {
				t.Fatalf("raw cancellation erased observations: %+v / %v", got.observations, got.err)
			}
			if c.runtime.CallMemoryUsage().Entries != 1 {
				t.Fatal("raw root refunded another owner")
			}
			holder.Release()
			assertEvidenceIdle(t, c)
		})
	}
}

func TestRawSampleMemoryCollectionTimeoutKeepsUsableAnswer(t *testing.T) {
	nodes := clientRawNodes(t, 2)
	nodes[0].ReturnRaw("debug_timeout", json.RawMessage(`"ok"`))
	nodes[1].Handle("debug_timeout", func(call rpctest.Call) (any, error) { <-call.Context.Done(); return nil, call.Context.Err() })
	policy, _ := clientRawMemoryPolicy(t, 2, 1, false)
	engine, err := runtime.Compose(runtime.Composition{
		ChainID: 1, CallMemory: policy, CollectTimeout: 100 * time.Millisecond,
		Upstreams: []Upstream{{ID: "fast", Endpoint: nodes[0].URL()}, {ID: "slow", Endpoint: nodes[1].URL()}},
	})
	if err != nil {
		t.Fatal(err)
	}
	life, cancel := context.WithCancelCause(context.Background())
	c := &Client{owner: &owner{runtime: engine, lifeCtx: life, cancelLife: cancel}}
	t.Cleanup(c.Close)
	observations, err := c.Sample(t.Context(), "debug_timeout")
	if err != nil || len(observations) != 2 || string(observations[0].Response.Answer.Result) != `"ok"` || !errors.Is(observations[1].Response.Err(), context.DeadlineExceeded) {
		t.Fatalf("raw Collect timeout priority changed: %+v / %v", observations, err)
	}
	assertEvidenceIdle(t, c)
}
