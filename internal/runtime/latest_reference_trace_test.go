package runtime

import (
	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"

	"context"
	"encoding/json"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/codermaybe/ethguard/internal/rpccall/methods"
	"github.com/codermaybe/ethguard/internal/rpccall/read"
	"github.com/codermaybe/ethguard/internal/sources/pool"
	nativehttp "github.com/codermaybe/ethguard/internal/sources/transport/http"
	"github.com/codermaybe/ethguard/observe"
	"github.com/codermaybe/ethguard/rpc"
	"github.com/codermaybe/ethguard/rpctest"
)

func tracePool(t *testing.T, nodes []*rpctest.Node) *pool.Pool {
	t.Helper()
	members := make([]pool.Member, 0, len(nodes))
	for i, node := range nodes {
		members = append(members, pool.Member{Name: fmt.Sprintf("node-%d", i), URL: node.URL()})
	}
	p, err := pool.NewWithMembers(0, members, pool.WithDialer(nativehttp.NewDialer()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Close)
	return p
}

// traceRecorder records the pipeline's observable events in order: the
// plan's Prepare hook and the establishment rounds with the exact
// invocation each receives. The sharing proof rides the stage — Establish
// receives the same pre-establishment invocation the business phases
// continue with — so the recorded invocation carries the frozen basis and
// the no-reference-yet state the validate-time observation used to pin.
type traceRecorder struct {
	inner read.ReferenceStage

	mu          sync.Mutex
	events      []string
	invocations []adjudication.Invocation
	kinds       []rpc.ReferenceKind
}

func (r *traceRecorder) observe(ctx context.Context, req rpc.Request) (rpc.Request, error) {
	r.mu.Lock()
	r.events = append(r.events, "validate")
	r.mu.Unlock()
	return req, nil
}

func (r *traceRecorder) Establish(ctx context.Context, invocation adjudication.Invocation, request rpc.ReferenceRequest) (*rpc.ReferenceEvidence, error) {
	r.mu.Lock()
	r.events = append(r.events, "establish")
	r.invocations = append(r.invocations, invocation)
	r.kinds = append(r.kinds, request.Kind)
	r.mu.Unlock()
	return r.inner.Establish(ctx, invocation, request)
}

func (r *traceRecorder) trace() ([]string, []adjudication.Invocation, []rpc.ReferenceKind) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.events...),
		append([]adjudication.Invocation(nil), r.invocations...),
		append([]rpc.ReferenceKind(nil), r.kinds...)
}

func mustCorroboration(t *testing.T, mode rpc.CorroborationMode, floor int) adjudication.Corroboration {
	t.Helper()
	shared, err := adjudication.NewCorroboration(mode, floor)
	if err != nil {
		t.Fatal(err)
	}
	return shared
}

// traceAggregator builds the composed read pipeline for the trace fixtures:
// the compiled balance plan with a Prepare hook recording the invocation,
// registered beside the recording establishment stage.
func traceAggregator(t *testing.T, p *pool.Pool) (*read.Aggregator, *traceRecorder) {
	t.Helper()
	bundle, err := Build(Inputs{
		Pool:           p,
		Recorder:       observe.Nop,
		CollectTimeout: 2 * time.Second,
		Corroboration:  mustCorroboration(t, rpc.CorroborationMajority, 2),
	})
	if err != nil {
		t.Fatal(err)
	}
	plan, err := methods.PlanFor(methods.MethodGetBalance)
	if err != nil {
		t.Fatal(err)
	}
	recorded := &traceRecorder{inner: bundle.reference.stage}
	plan.Prepare = recorded.observe
	// This ordinary observation fixture replaces preparation with an unaudited
	// hook, so it does not claim the compiled plan's bounded-workload support.
	plan.Workload = adjudication.WorkloadUnspecified
	plan.RequestFacts = nil
	return read.New(p, mustCorroboration(t, rpc.CorroborationMajority, 2), read.WithPlans(map[string]adjudication.ReadPlan{
		methods.MethodGetBalance: plan,
	}), read.WithCollectTimeout(2*time.Second), read.WithReferenceStage(recorded)), recorded
}

// The trace fixture for a latest moving-tag read: one invocation ID shared by
// the reference stage and the business phases, one frozen basis, one
// establishment round through the stage, and the business request pinned to
// the established hash. No nested aggregate runs: the head read is the
// stage's own round, not a second Aggregate.
func TestLatestReferenceTraceSharesOneInvocation(t *testing.T) {
	nodes := []*rpctest.Node{rpctest.NewNode(1), rpctest.NewNode(1), rpctest.NewNode(1)}
	defer func() {
		for _, node := range nodes {
			node.Close()
		}
	}()
	headBody, headHash := equivHeader(t, 100, "0x1")
	for _, node := range nodes {
		node.Handle("eth_getBlockByNumber", func(call rpctest.Call) (any, error) {
			return headBody, nil
		})
		node.Handle("eth_getBalance", func(call rpctest.Call) (any, error) {
			var tag map[string]any
			if len(call.Params) == 2 && json.Unmarshal(call.Params[1], &tag) == nil && tag["blockHash"] == headHash {
				return "0x64", nil
			}
			return "0xdeadbeef", nil
		})
	}
	p := tracePool(t, nodes)
	aggregate, trace := traceAggregator(t, p)
	decision, err := aggregate.Aggregate(context.Background(), rpc.Request{Method: "eth_getBalance", Params: []any{"0x1", "latest"}})
	if err != nil {
		t.Fatalf("Aggregate: %v", err)
	}
	if decision.Status != rpc.Corroborated {
		t.Fatalf("status = %s, want corroborated", decision.Status)
	}
	if decision.Reference == nil || decision.Reference.Hash != headHash || decision.Reference.Tag != "" {
		t.Fatalf("reference = %+v, want the established latest head", decision.Reference)
	}

	events, invocations, kinds := trace.trace()
	if len(kinds) != 1 || kinds[0] != rpc.ReferenceLatest {
		t.Fatalf("establishment rounds = %v, want one latest round", kinds)
	}
	// The plan pipeline prepares once, before establishment: the recorded
	// event order pins that, and the establishment call receives the same
	// pre-establishment invocation the business phases continue with. The
	// rewrite after establishment is the plan's own pure function — the
	// decorator path's prepare pair becomes this identity check plus the
	// decision's attached reference (asserted above).
	if len(events) != 2 || events[0] != "validate" || events[1] != "establish" {
		t.Fatalf("pipeline events = %v, want one validate before one establish", events)
	}
	seen := invocations[0]
	// One frozen basis, captured before any request: every member occupies it.
	if seen.Basis().Size() != 3 {
		t.Fatalf("basis size = %d, want the three voting members", seen.Basis().Size())
	}
	if seen.Basis().Required() != 2 {
		t.Fatalf("basis required = %d, want the snapshot floor", seen.Basis().Required())
	}
	// The establish-time invocation predates WithReference: no reference yet.
	// The established reference rides the decision (asserted above).
	if seen.HasReference() {
		t.Fatal("the pre-establishment invocation already carries a reference")
	}
	// The establishment round is the only head read; the business round is
	// the only balance read. A nested aggregate would multiply the rounds.
	for i, node := range nodes {
		calls := 0
		for _, call := range node.Calls() {
			switch call.Method {
			case "eth_getBlockByNumber":
				calls++
			case "eth_getBalance":
				calls++
			}
		}
		if calls > 2 {
			t.Fatalf("node %d served %d rounds, want at most head + business", i, calls)
		}
	}
}

// A safe request uses the same componentized common-path algorithm while
// retaining the caller's tag; it never silently substitutes finalized.
func TestSafeReferenceTracePreservesTagAndPins(t *testing.T) {
	nodes := equivFleet(t)
	raw, hash := equivHeader(t, 100, "0x1")
	for _, node := range nodes {
		node.Handle("eth_getBlockByNumber", func(call rpctest.Call) (any, error) {
			if string(call.Params[0]) != `"safe"` {
				return nil, fmt.Errorf("changed tag: %s", call.Params[0])
			}
			return raw, nil
		})
		node.Return("eth_getBalance", "0x64")
	}
	aggregate, trace := traceAggregator(t, tracePool(t, nodes))
	decision, err := aggregate.Aggregate(context.Background(), rpc.Request{Method: "eth_getBalance", Params: []any{"0x1", "safe"}})
	if err != nil || decision.Reference == nil || decision.Reference.Hash != hash || decision.Reference.Tag != "safe" {
		t.Fatalf("decision=%+v err=%v", decision, err)
	}
	_, invocations, kinds := trace.trace()
	if len(invocations) != 1 || len(kinds) != 1 || kinds[0] != rpc.ReferenceSafe {
		t.Fatalf("trace=%v/%v", invocations, kinds)
	}
}

// A failed establishment keeps the business fan-out at zero: the nodes never
// see the business method, and the evidence records the failed reference.
func TestReferenceFailureKeepsBusinessFanOutAtZero(t *testing.T) {
	nodes := []*rpctest.Node{rpctest.NewNode(1), rpctest.NewNode(1), rpctest.NewNode(1)}
	defer func() {
		for _, node := range nodes {
			node.Close()
		}
	}()
	for _, node := range nodes {
		node.Fail("eth_getBlockByNumber", -32000, "head unavailable")
	}
	p := tracePool(t, nodes)
	aggregate, trace := traceAggregator(t, p)
	decision, err := aggregate.Aggregate(context.Background(), rpc.Request{Method: "eth_getBalance", Params: []any{"0x1", "latest"}})
	if err == nil {
		t.Fatal("expected the failed establishment to fail the read")
	}
	if decision.Status != rpc.Unknown {
		t.Fatalf("status = %s, want unknown", decision.Status)
	}
	if decision.Reference == nil || len(decision.Reference.Faults) == 0 {
		t.Fatalf("failed reference lost its evidence: %+v", decision.Reference)
	}
	events, invocations, _ := trace.trace()
	if len(events) != 2 || events[0] != "validate" || events[1] != "establish" {
		t.Fatalf("pipeline events = %v, want one validate before one establish", events)
	}
	if len(invocations) != 1 || invocations[0].HasReference() {
		// A failed establishment never reaches the second Prepare, so the
		// only observation is the reference-less pre-establishment invocation.
		t.Fatalf("a failed establishment must not leave a reference on the invocation: %+v", invocations)
	}
	for i, node := range nodes {
		for _, call := range node.Calls() {
			if call.Method == "eth_getBalance" {
				t.Fatalf("node %d served the business read after a failed reference", i)
			}
		}
	}
}
