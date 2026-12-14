package read

import (
	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/internal/verification/testkit/adjudicationfixture"

	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/codermaybe/ethguard/internal/sources/pool"
	nativehttp "github.com/codermaybe/ethguard/internal/sources/transport/http"
	"github.com/codermaybe/ethguard/observe"
	"github.com/codermaybe/ethguard/rpc"
	"github.com/codermaybe/ethguard/rpctest"
)

func TestDecisionEventStatusMatchesSuccessClass(t *testing.T) {
	cases := []struct {
		name       string
		nodes      int
		forwarded  bool
		wantStatus rpc.Status
	}{
		{name: "corroborated", nodes: 2, wantStatus: rpc.Corroborated},
		{name: "selected", nodes: 1, wantStatus: rpc.Selected},
		{name: "forwarded", nodes: 1, forwarded: true, wantStatus: rpc.Forwarded},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := &captureRecorder{}
			a, _ := scriptedAggregate(t, tc.nodes, rec, tc.forwarded, quantityPlan(), func(i int, n *rpctest.Node) {
				n.Return("m", "0x1")
			})
			decision, err := a.Aggregate(context.Background(), rpc.Request{Method: "m"}, TestReceiveLimits())
			if err != nil {
				t.Fatal(err)
			}
			if decision.Status != tc.wantStatus {
				t.Fatalf("decision status = %s, want %s", decision.Status, tc.wantStatus)
			}
			event := oneEvent(t, rec)
			if event.Status != decision.Status.String() {
				t.Fatalf("event status = %q, want Status.String() %q", event.Status, decision.Status.String())
			}
			if event.Status == "failed" || event.Conflict {
				t.Fatalf("success recorded as a failure: %+v", event)
			}
		})
	}
}

func TestDecisionEventFailedStatusForClassifiedErrors(t *testing.T) {
	t.Run("conflict", func(t *testing.T) {
		assertFailedEvent(t, rpc.ErrConflict, true, quantityPlan(), func(i int, n *rpctest.Node) {
			if i == 0 {
				n.Return("m", "0x1")
			} else {
				n.Return("m", "0x2")
			}
		})
	})
	t.Run("no-valid-response", func(t *testing.T) {
		assertFailedEvent(t, rpc.ErrNoValidResponse, true, quantityPlan(), nil)
	})
	t.Run("invalid-request", func(t *testing.T) {
		assertFailedEvent(t, rpc.ErrInvalidRequest, false, prepareRejectPlan(), nil)
	})
}

func assertFailedEvent(t *testing.T, want error, wantCalls bool, plan adjudication.ReadPlan, script func(int, *rpctest.Node)) {
	t.Helper()
	rec := &captureRecorder{}
	a, nodes := scriptedAggregate(t, 2, rec, false, plan, script)
	decision, err := a.Aggregate(context.Background(), rpc.Request{Method: "m"}, TestReceiveLimits())
	if !errors.Is(err, want) {
		t.Fatalf("got %v, want %v", err, want)
	}
	for _, other := range []error{rpc.ErrConflict, rpc.ErrNoValidResponse, rpc.ErrInvalidRequest, rpc.ErrMalformedResponse} {
		if other != want && errors.Is(err, other) { //nolint:errorlint // The table distinguishes known sentinel instances before testing class membership.
			t.Fatalf("error class swallowed by %v: %v", other, err)
		}
	}
	if decision.Status != rpc.Unknown || decision.Status.String() != "unknown" {
		t.Fatalf("failed decision status = %s, want unknown", decision.Status)
	}
	event := oneEvent(t, rec)
	if event.Status != "failed" {
		t.Fatalf("event status = %q, want failed", event.Status)
	}
	if event.Status == decision.Status.String() {
		t.Fatal("failed event reused Status.String(); failed is not a Status")
	}
	if event.Conflict != errors.Is(err, rpc.ErrConflict) {
		t.Fatalf("Conflict = %v, want %v", event.Conflict, errors.Is(err, rpc.ErrConflict))
	}
	contacted := 0
	for _, node := range nodes {
		for _, call := range node.Calls() {
			if call.Method == "m" {
				contacted++
			}
		}
	}
	if wantCalls && contacted == 0 {
		t.Fatal("expected the classified error to come from a real fan-out")
	}
	if !wantCalls && contacted != 0 {
		t.Fatalf("local rejection contacted upstream %d times", contacted)
	}
}

// prepareRejectPlan is the plan-level local rejection: the Prepare phase
// fails the read before any fan-out.
func prepareRejectPlan() adjudication.ReadPlan {
	return adjudication.ReadPlan{Method: "m", Workload: adjudication.WorkloadSmall, Engine: adjudication.ForwardEngine(), ValidateRequest: func(_ context.Context, view adjudication.RequestView) error {
		req := view.Request()
		_ = req
		return fmt.Errorf("rejected before fan-out: %w", rpc.ErrInvalidRequest)
	}}
}

func quantityPlan() adjudication.ReadPlan {
	return adjudication.ReadPlan{Method: "m", Workload: adjudication.WorkloadSmall, Engine: adjudicationfixture.Strict(func(v json.RawMessage) (string, error) {
		var s string
		if err := json.Unmarshal(v, &s); err != nil {
			return "", err
		}
		return s, nil
	})}
}

func scriptedAggregate(t *testing.T, count int, rec observe.Recorder, forwarded bool, plan adjudication.ReadPlan, script func(int, *rpctest.Node)) (*Aggregator, []*rpctest.Node) {
	t.Helper()
	nodes := make([]*rpctest.Node, 0, count)
	members := make([]pool.Member, 0, count)
	for i := range count {
		node := rpctest.NewNode(0)
		t.Cleanup(node.Close)
		if script != nil {
			script(i, node)
		}
		members = append(members, pool.Member{Name: fmt.Sprintf("node-%c", 'a'+i), URL: node.URL()})
		nodes = append(nodes, node)
	}
	p := fixedPoolWith(t, 0, []pool.PoolOption{pool.WithDialer(nativehttp.NewDialer())}, members...)
	opts := []Option{WithRecorder(rec), WithCollectTimeout(5 * time.Second)}
	corrob := adjudication.Corroboration{Floor: 1}
	if forwarded {
		shared, err := adjudication.NewCorroboration(rpc.CorroborationForwarded, 0)
		if err != nil {
			t.Fatal(err)
		}
		corrob = shared
	}
	return New(p, corrob, append([]Option{WithPlans(map[string]adjudication.ReadPlan{"m": plan})}, opts...)...), nodes
}

func oneEvent(t *testing.T, rec *captureRecorder) observe.DecisionEvent {
	t.Helper()
	if len(rec.events) != 1 {
		t.Fatalf("events = %d, want 1", len(rec.events))
	}
	return rec.events[0]
}
