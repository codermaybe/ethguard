package read

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/internal/rpccall/methods"
	"github.com/codermaybe/ethguard/internal/sources/pool"
	nativehttp "github.com/codermaybe/ethguard/internal/sources/transport/http"
	"github.com/codermaybe/ethguard/internal/verification/testkit/adjudicationfixture"
	"github.com/codermaybe/ethguard/rpc"
	"github.com/codermaybe/ethguard/rpctest"
)

// The fault-table contract: every pipeline exit assembles Faults,
// SourceFaults and CollectionFaults through one seam
// (decision_faults.go). These tests pin what each exit owes — request-side
// failures keep the tables empty and ride the returned error, fan-out
// failures attribute every source exactly once, and a resolved decision
// never duplicates a fault across the human-readable and structured tables.

// faultAggregator builds an aggregator over scripted in-process nodes on
// method "m", with an explicit construction rule.
func faultAggregator(t *testing.T, policy adjudication.ReadEngine, corroborated bool, script func(i int, node *rpctest.Node), opts ...Option) (*Aggregator, []*rpctest.Node, adjudication.ReadPlan) {
	t.Helper()
	nodes := make([]*rpctest.Node, 2)
	members := make([]pool.Member, 0, len(nodes))
	for i := range nodes {
		node := rpctest.NewNode(0)
		t.Cleanup(node.Close)
		if script != nil {
			script(i, node)
		}
		members = append(members, pool.Member{Name: fmt.Sprintf("node-%c", 'a'+i), URL: node.URL()})
		nodes[i] = node
	}
	p := fixedPoolWith(t, 0, []pool.PoolOption{pool.WithDialer(nativehttp.NewDialer())}, members...)
	opts = append([]Option{WithCollectTimeout(5 * time.Second)}, opts...)
	corrob := adjudication.Corroboration{Floor: 1}
	if corroborated {
		shared, err := adjudication.NewCorroboration(rpc.CorroborationMajority, 2)
		if err != nil {
			t.Fatal(err)
		}
		corrob = shared
	}
	plan := adjudication.ReadPlan{Method: "m", Workload: adjudication.WorkloadSmall, Engine: policy}
	return New(p, corrob, opts...), nodes, plan
}

func faultTables(t *testing.T, decision rpc.Decision) (faults, sourceFaults, collectionFaults string) {
	t.Helper()
	for _, fault := range decision.Faults {
		faults += fault.Error() + "\n"
	}
	for _, fault := range decision.SourceFaults {
		sourceFaults += fmt.Sprintf("%s: %v\n", fault.Source.Name, fault.Err)
	}
	for _, fault := range decision.CollectionFaults {
		collectionFaults += fault.Error() + "\n"
	}
	return faults, sourceFaults, collectionFaults
}

func assertNoDuplicateFaults(t *testing.T, decision rpc.Decision) {
	t.Helper()
	seen := map[string]int{}
	for _, fault := range decision.Faults {
		seen[fault.Error()]++
		if seen[fault.Error()] > 1 {
			t.Fatalf("duplicate fault %q in Faults: %+v", fault.Error(), decision.Faults)
		}
	}
}

// A chain mismatch outranks transport silence. Any answer or admission
// failure leaves the round for adjudication, regardless of member order.
func TestUnansweredRoundErrorMemberOrder(t *testing.T) {
	sources := namedSources(t, "a", "b")
	failed := func(cause error) rpc.Response {
		return rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeStarted, Cause: cause}}
	}
	mismatch := rpc.Response{Exchange: rpc.Exchange{Cause: pool.ErrChainIDMismatch}}
	answer := rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeCompleted}, Answer: rpc.Answer{Kind: rpc.AnswerResult, Result: json.RawMessage("0")}}
	silent := failed(errors.New("connection lost"))
	for _, tc := range []struct {
		name          string
		first, second rpc.Response
		want          error
	}{
		{"answer", mismatch, answer, nil},
		{"budget", mismatch, failed(rpc.ErrMemoryBudget), nil},
		{"malformed", mismatch, failed(rpc.ErrMalformedResponse), nil},
		{"anchor", mismatch, failed(rpc.ErrAnchorMismatch), nil},
		{"identity", mismatch, silent, pool.ErrChainIDMismatch},
		{"silence", failed(context.DeadlineExceeded), silent, pool.ErrAllSourcesDown},
	} {
		t.Run(tc.name, func(t *testing.T) {
			slots := slotsFromEmissions([]pool.Emission{
				{Src: sources[0], Attempted: true, Response: tc.first},
				{Src: sources[1], Attempted: true, Response: tc.second},
			})
			for i := range slots {
				slots[i].compactResponse()
			}
			for order := range 2 {
				if got := unansweredRoundError(slots); !errors.Is(got, tc.want) {
					t.Fatalf("order %d: got %v, want %v", order, got, tc.want)
				}
				slots[0], slots[1] = slots[1], slots[0]
			}
		})
	}
}

// Every source failed at the transport level and nothing usable arrived: the
// collection failure is stated once, every source is attributed once, and the
// pool sentinel stays unwrapped by any policy error.
func TestAllSourcesFailedAttribution(t *testing.T) {
	agg, _, plan := faultAggregator(t, quantityPlan().Engine, false, func(i int, node *rpctest.Node) {
		node.FailHTTP("m", 503)
	})
	decision, err := agg.ExecutePlan(context.Background(), rpc.Request{Method: "m"}, plan, false, receiveLimitsForTests())
	if !errors.Is(err, pool.ErrAllSourcesDown) {
		t.Fatalf("err = %v, want ErrAllSourcesDown", err)
	}
	if len(decision.CollectionFaults) != 1 || !errors.Is(decision.CollectionFaults[0], pool.ErrAllSourcesDown) {
		t.Fatalf("collection fault must state the pool failure once: %+v", decision.CollectionFaults)
	}
	assertNoDuplicateFaults(t, decision)
	if len(decision.SourceFaults) != 2 {
		t.Fatalf("both failed sources must be attributed: %+v", decision.SourceFaults)
	}
	for i, fault := range decision.SourceFaults {
		if fault.Source.Name != fmt.Sprintf("node-%c", 'a'+i) || fault.Err == nil {
			t.Fatalf("source fault %d lost its attribution: %+v", i, fault)
		}
	}
	collectFaults := 0
	for _, fault := range decision.Faults {
		if errors.Is(fault, pool.ErrAllSourcesDown) {
			collectFaults++
		}
	}
	if collectFaults != 1 {
		t.Fatalf("collection failure must appear in Faults exactly once: %+v", decision.Faults)
	}
}

// Every delivered response was malformed: the malformed class stays visible
// with per-source attribution, and no collection failure is claimed. The
// payload is a valid JSON-RPC envelope carrying a too-deeply-nested result,
// so the response is delivered and then rejected by admission.
func TestAllMalformedAttribution(t *testing.T) {
	tooDeep := json.RawMessage(strings.Repeat("[", 40) + strings.Repeat("]", 40))
	agg, _, plan := faultAggregator(t, quantityPlan().Engine, false, func(i int, node *rpctest.Node) {
		node.ReturnRaw("m", tooDeep)
	})
	decision, err := agg.ExecutePlan(context.Background(), rpc.Request{Method: "m"}, plan, false, receiveLimitsForTests())
	if !errors.Is(err, rpc.ErrMalformedResponse) {
		t.Fatalf("err = %v, want ErrMalformedResponse", err)
	}
	if len(decision.CollectionFaults) != 0 {
		t.Fatalf("malformed responses are not collection failures: %+v", decision.CollectionFaults)
	}
	assertNoDuplicateFaults(t, decision)
	if len(decision.Faults) != 2 || len(decision.SourceFaults) != 2 {
		t.Fatalf("both malformed sources must be attributed: %+v / %+v", decision.Faults, decision.SourceFaults)
	}
	for i, fault := range decision.Faults {
		if !errors.Is(fault, rpc.ErrMalformedResponse) {
			t.Fatalf("fault %d lost the malformed class: %v", i, fault)
		}
	}
}

// A partial fan-out resolves: the failed source keeps exactly one
// human-readable fault and exactly one structured attribution, and no
// collection fault is claimed.
func TestPartialSuccessAttribution(t *testing.T) {
	agg, _, plan := faultAggregator(t, adjudicationfixture.Local(rpc.CanonicalJSON), false, func(i int, node *rpctest.Node) {
		if i == 0 {
			node.Return("m", "v1")
			return
		}
		node.FailHTTP("m", 503)
	})
	decision, err := agg.ExecutePlan(context.Background(), rpc.Request{Method: "m"}, plan, false, receiveLimitsForTests())
	if err != nil || decision.Status != rpc.Selected {
		t.Fatalf("expected a resolved decision, got %+v %v", decision.Status, err)
	}
	assertNoDuplicateFaults(t, decision)
	if len(decision.CollectionFaults) != 0 {
		t.Fatalf("a resolved read must not claim a collection failure: %+v", decision.CollectionFaults)
	}
	if len(decision.SourceFaults) != 1 || decision.SourceFaults[0].Source.Name != "node-b" {
		t.Fatalf("the failed source must be attributed once: %+v", decision.SourceFaults)
	}
	if len(decision.Faults) != 1 || !errors.Is(decision.Faults[0], decision.SourceFaults[0].Err) {
		t.Fatalf("Faults must carry the attributed source cause once: %+v / %+v", decision.Faults, decision.SourceFaults)
	}
}

// A clean corroborated resolve carries no faults and keeps the field
// diagnostics the aggregation produced.
func TestCorroboratedResolveHasNoInventedFaults(t *testing.T) {
	agg, _, plan := faultAggregator(t, quantityPlan().Engine, true, func(i int, node *rpctest.Node) {
		node.Return("m", "v1")
	})
	decision, err := agg.ExecutePlan(context.Background(), rpc.Request{Method: "m"}, plan, false, receiveLimitsForTests())
	if err != nil || decision.Status != rpc.Corroborated {
		t.Fatalf("expected a corroborated decision, got %+v %v", decision.Status, err)
	}
	faults, sourceFaults, collectionFaults := faultTables(t, decision)
	if faults != "" || sourceFaults != "" || collectionFaults != "" {
		t.Fatalf("a clean resolve must not report faults: %q %q %q", faults, sourceFaults, collectionFaults)
	}
}

// A projection failure is stated once on the resolved decision without
// touching the source fault tables or the field diagnostics.

// plannedFaultAggregator builds a plan-driven aggregator whose Prepare hook
// and establishment stage are under the test's control. The pool member is
// unreachable on purpose: the fault exits under test happen before any
// fan-out.
func plannedFaultAggregator(t *testing.T, mutate func(*adjudication.ReadPlan), stage ReferenceStage) (*Aggregator, adjudication.ReadPlan) {
	t.Helper()
	plan, err := methods.CompilePlan(probeSpec())
	if err != nil {
		t.Fatal(err)
	}
	if mutate != nil {
		mutate(&plan)
	}
	p := fixedPool(t, pool.Member{Name: "node-a", URL: "http://127.0.0.1:1"})
	opts := []Option{}
	if stage != nil {
		opts = append(opts, WithReferenceStage(stage))
	}
	return New(p, adjudication.Corroboration{Floor: 1}, opts...), plan
}

// The planned pipeline's two local exits must meet the same fault contract
// as the legacy path: a request-side failure rides the returned error and
// keeps every fault table empty, with no diagnostics.
func TestPlannedPrepareFailureKeepsFaultTablesEmpty(t *testing.T) {
	validateErr := errors.New("planned validate: request rejected before any source was contacted")
	agg, plan := plannedFaultAggregator(t, func(plan *adjudication.ReadPlan) {
		plan.ValidateRequest = func(_ context.Context, view adjudication.RequestView) error {
			req := view.Request()
			_ = req
			return validateErr
		}
	}, nil)
	decision, err := agg.ExecutePlan(context.Background(), rpc.Request{Method: probeMethod, Params: []any{"0x1", "latest"}}, plan, false, receiveLimitsForTests())
	if !errors.Is(err, validateErr) {
		t.Fatalf("err = %v, want the validate failure", err)
	}
	faults, sourceFaults, collectionFaults := faultTables(t, decision)
	if faults != "" || sourceFaults != "" || collectionFaults != "" {
		t.Fatalf("request-side failure must not populate fault tables: %q %q %q", faults, sourceFaults, collectionFaults)
	}
}

func TestPlannedReferenceFailureKeepsFaultTablesEmpty(t *testing.T) {
	agg, plan := plannedFaultAggregator(t, nil, nil)
	decision, err := agg.ExecutePlan(context.Background(), rpc.Request{Method: probeMethod, Params: []any{"0x1", "latest"}}, plan, false, receiveLimitsForTests())
	if !errors.Is(err, rpc.ErrReferenceRequired) {
		t.Fatalf("err = %v, want ErrReferenceRequired", err)
	}
	faults, sourceFaults, collectionFaults := faultTables(t, decision)
	if faults != "" || sourceFaults != "" || collectionFaults != "" {
		t.Fatalf("request-side failure must not populate fault tables: %q %q %q", faults, sourceFaults, collectionFaults)
	}
}

// The seam unit contract: an aggregation error and per-source abstentions are
// each stated once, the aggregation error keeps its errors.Is chain, and the
// degraded tables carry them together with the collection failure.
func TestFaultSeamAttachesCollectionStatementOnce(t *testing.T) {
	state := &invocationState{collectErr: pool.ErrAllSourcesDown}
	decision := rpc.Decision{}
	state.attachFaults(&decision)
	if len(decision.Faults) != 1 || !errors.Is(decision.Faults[0], pool.ErrAllSourcesDown) || len(decision.CollectionFaults) != 1 || len(decision.SourceFaults) != 0 {
		t.Fatalf("collection attribution: %+v", decision)
	}
	assertNoDuplicateFaults(t, decision)
}
