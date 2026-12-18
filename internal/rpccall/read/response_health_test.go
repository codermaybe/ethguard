package read

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/codermaybe/ethguard/internal/jsonsafe"
	"testing"
	"time"

	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/internal/verification/testkit/adjudicationfixture"

	"github.com/codermaybe/ethguard/internal/sources/pool"
	"github.com/codermaybe/ethguard/rpc"
	"github.com/codermaybe/ethguard/rpctest"
)

func responseHealthAggregator(t *testing.T, plan adjudication.ReadPlan, mode string, bodies ...string) (*Aggregator, []*rpctest.Node, adjudication.ReadPlan) {
	t.Helper()
	var members []pool.Member
	var nodes []*rpctest.Node
	for i, body := range bodies {
		node := rpctest.NewNode(0)
		t.Cleanup(node.Close)
		node.ReturnRaw("m", json.RawMessage(body))
		nodes = append(nodes, node)
		members = append(members, pool.Member{Name: fmt.Sprintf("health-%d", i), URL: node.URL()})
	}
	p := collectedResponsePool(t, 0, "m", members, nil)
	plan.Method = "m"
	if plan.Workload == adjudication.WorkloadUnspecified {
		plan.Workload = adjudication.WorkloadSmall
	}
	corrob := adjudication.Corroboration{Floor: 1}
	if mode == "voting" || mode == "forward" {
		corroborationMode, floor := rpc.CorroborationMajority, 2
		if mode == "forward" {
			corroborationMode, floor = rpc.CorroborationForwarded, 0
		}
		shared, err := adjudication.NewCorroboration(corroborationMode, floor)
		if err != nil {
			t.Fatal(err)
		}
		corrob = shared
	}
	return New(p, corrob), nodes, plan
}

func rawHealthPlan() adjudication.ReadPlan {
	return adjudication.ReadPlan{Engine: adjudicationfixture.Strict(func(raw json.RawMessage) (json.RawMessage, error) {
		return bytes.Clone(raw), nil
	})}
}

func TestResponseHealthMalformedReachesGateWithFixedBasis(t *testing.T) {
	for _, stage := range []string{"jsonsafe", "admission", "encode"} {
		t.Run(stage, func(t *testing.T) {
			bad := `"bad"`
			if stage == "jsonsafe" {
				bad = `{"duplicate":1,"duplicate":2}`
			}
			plan := adjudication.ReadPlan{Engine: adjudication.NewCanonicalEngine(
				func(_ context.Context, _ rpc.Request, raw jsonsafe.Value, _ rpc.AdmissionCaller) (adjudication.CanonicalResult, error) {
					if string(raw.Raw()) == bad {
						return adjudication.CanonicalResult{}, fmt.Errorf("%s: %w", stage, rpc.ErrMalformedResponse)
					}
					return adjudication.NewCanonicalResult(raw.Raw(), nil)
				}, "health",
			)}
			agg, nodes, plan := responseHealthAggregator(t, plan, "voting", `"good"`, `"good"`, bad)
			// Gate seeding observes all members; cutoff rounds use majority.
			agg.corrob = mustCorroboration(t, rpc.CorroborationUnanimity, 2)
			badSource := agg.pool.VotingMembers()[2]
			for attempt := uint64(1); attempt <= 3; attempt++ {
				d, err := agg.ExecutePlan(context.Background(), rpc.Request{Method: "m"}, plan, false, receiveLimitsForTests())
				if err != nil || d.Status != rpc.Corroborated || len(d.Support) != 2 || len(d.Participants) != 3 {
					t.Fatalf("attempt %d: decision=%+v err=%v", attempt, d, err)
				}
				h := badSource.Health()
				if h.Successes != 0 || h.Failures != attempt || h.ConsecutiveFailures != attempt || !errors.Is(h.LastError, rpc.ErrMalformedResponse) {
					t.Fatalf("attempt %d: health=%+v", attempt, h)
				}
			}
			agg.corrob = mustCorroboration(t, rpc.CorroborationMajority, 2)
			for range 2 {
				d, err := agg.ExecutePlan(context.Background(), rpc.Request{Method: "m"}, plan, false, receiveLimitsForTests())
				if err != nil || len(d.Participants) != 3 || len(d.Support) != 2 || len(d.SourceFaults) != 0 || len(d.Sources) != 3 || d.Sources[2].Attempted || !errors.Is(d.Sources[2].Exchange.Cause, rpc.ErrDecisionComplete) {
					t.Fatalf("gated fixed basis: decision=%+v err=%v", d, err)
				}
			}
			if h := badSource.Health(); h.Failures != 3 || h.Successes != 0 || len(nodes[2].Calls()) != 3 {
				t.Fatalf("gated source was attempted or penalized: health=%+v calls=%d", h, len(nodes[2].Calls()))
			}
			strict := New(agg.pool, mustCorroboration(t, rpc.CorroborationMajority, 3))
			bounded, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
			defer cancel()
			d, err := strict.ExecutePlan(bounded, rpc.Request{Method: "m"}, plan, false, receiveLimitsForTests())
			if !errors.Is(err, context.DeadlineExceeded) || !errors.Is(err, rpc.ErrInsufficientSupport) || d.Status != rpc.Unknown || d.Adjudication.Reason != rpc.ReasonInsufficientSupport || d.Adjudication.Required != 3 || len(d.Participants) != 3 || len(d.Support) != 2 {
				t.Fatalf("caller cutoff lost frozen support or changed the floor: decision=%+v err=%v", d, err)
			}
		})
	}
}

func TestResponseHealthValidDissentNullAndVendorDifferences(t *testing.T) {
	for _, bodies := range [][]string{
		{`"winner"`, `"winner"`, `"dissent"`},
		{`null`, `null`, `null`},
		{`{"core":1,"vendor":"a"}`, `{"core":1,"vendor":"b"}`, `{"core":1}`},
	} {
		t.Run(bodies[0], func(t *testing.T) {
			plan := rawHealthPlan()
			if bodies[0][0] == '{' {
				plan.Engine = adjudicationfixture.Strict(func(raw json.RawMessage) (json.RawMessage, error) {
					var object map[string]json.RawMessage
					err := json.Unmarshal(raw, &object)
					return object["core"], err
				})
			}
			agg, _, plan := responseHealthAggregator(t, plan, "voting", bodies...)
			for range 4 {
				if _, err := agg.ExecutePlan(context.Background(), rpc.Request{Method: "m"}, plan, false, receiveLimitsForTests()); err != nil {
					t.Fatal(err)
				}
			}
			for _, src := range agg.pool.VotingMembers() {
				if h := src.Health(); h.Successes != 4 || h.Failures != 0 || h.ConsecutiveFailures != 0 {
					t.Fatalf("valid answer penalized: %+v", h)
				}
			}
		})
	}
}

func TestResponseHealthLegalErrorsKeepTransportClassification(t *testing.T) {
	for _, code := range []int{-32601, -32602, 3} {
		for _, mode := range []string{"voting", "symmetric", "forward"} {
			t.Run(fmt.Sprintf("%d/%s", code, mode), func(t *testing.T) {
				plan := rawHealthPlan()
				agg, nodes, plan := responseHealthAggregator(t, plan, mode, `null`)
				nodes[0].Fail("m", code, "legal error response")
				for range 4 {
					_, _ = agg.ExecutePlan(context.Background(), rpc.Request{Method: "m"}, plan, false, receiveLimitsForTests())
				}
				if h := agg.pool.VotingMembers()[0].Health(); h.Successes != 4 || h.Failures != 0 {
					t.Fatalf("legal RPC error penalized: %+v", h)
				}
			})
		}
	}
}

func TestResponseHealthEarlyExitsAndCancellation(t *testing.T) {
	for _, mode := range []string{"voting", "symmetric", "forward"} {
		for _, exit := range []string{"all-malformed", "transport-failure", "transport-cancel", "admission-cancel", "admission-malformed-cancel", "encode-failure", "encode-unclassified", "normalize-failure", "prepare-failure"} {
			t.Run(mode+"/"+exit, func(t *testing.T) {
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				plan := rawHealthPlan()
				body := `"ok"`
				switch exit {
				case "all-malformed":
					body = `{"x":1,"x":2}`
				case "admission-cancel":
					plan.Engine = adjudication.NewCanonicalEngine(func(context.Context, rpc.Request, jsonsafe.Value, rpc.AdmissionCaller) (adjudication.CanonicalResult, error) {
						cancel()
						return adjudication.CanonicalResult{}, context.Canceled
					}, "health")
				case "admission-malformed-cancel":
					plan.Engine = adjudication.NewCanonicalEngine(func(context.Context, rpc.Request, jsonsafe.Value, rpc.AdmissionCaller) (adjudication.CanonicalResult, error) {
						cancel()
						return adjudication.CanonicalResult{}, rpc.ErrMalformedResponse
					}, "health")
				case "encode-failure", "encode-unclassified":
					plan.Engine = adjudicationfixture.Strict(func(json.RawMessage) (json.RawMessage, error) {
						if exit == "encode-unclassified" {
							return nil, rpc.ErrUnsupportedTypedObject
						}
						return nil, rpc.ErrMalformedResponse
					})
				case "normalize-failure":
					body = `{"not":"a string"}`
					plan.Engine = adjudicationfixture.Strict(func(raw json.RawMessage) (json.RawMessage, error) {
						if _, err := probeNormalize(raw); err != nil {
							return nil, fmt.Errorf("%w: %w", rpc.ErrMalformedResponse, err)
						}
						return bytes.Clone(raw), nil
					})
				case "prepare-failure":
					plan.ValidateRequest = func(_ context.Context, view adjudication.RequestView) error {
						req := view.Request()
						_ = req
						return errors.New("bad request")
					}
				}
				agg, nodes, plan := responseHealthAggregator(t, plan, mode, body)
				if exit == "transport-failure" {
					nodes[0].FailHTTP("m", 503)
				} else if exit == "transport-cancel" {
					nodes[0].Handle("m", func(call rpctest.Call) (any, error) {
						cancel()
						<-call.Context.Done()
						return nil, call.Context.Err()
					})
				}
				decision, err := agg.ExecutePlan(ctx, rpc.Request{Method: "m"}, plan, false, receiveLimitsForTests())
				if err == nil {
					t.Fatal("expected early failure")
				}
				if exit == "transport-cancel" {
					if !errors.Is(err, context.Canceled) || len(decision.CollectionFaults) != 1 || !errors.Is(decision.CollectionFaults[0], context.Canceled) || len(decision.SourceFaults) != 0 {
						t.Fatalf("caller cancellation attribution: %+v / %v", decision, err)
					}
				}
				h := agg.pool.VotingMembers()[0].Health()
				if exit == "transport-cancel" || exit == "prepare-failure" {
					if h.Successes != 0 || h.Failures != 0 || h.RequestInFlight != 0 {
						t.Fatalf("caller cancellation or unattempted call penalized: %+v", h)
					}
				} else if exit == "admission-cancel" || exit == "encode-unclassified" {
					if h.Successes != 1 || h.Failures != 0 {
						t.Fatalf("successful transport lost on cancellation: %+v", h)
					}
				} else {
					wantFailures := uint64(1)
					if exit == "transport-failure" && mode != "forward" {
						wantFailures = 3
					}
					if h.Successes != 0 || h.Failures != wantFailures {
						t.Fatalf("attempt accounting: %+v, want %d failures", h, wantFailures)
					}
				}
			})
		}
	}
}

func TestResponseHealthOverallMalformedDoesNotAssignBlame(t *testing.T) {
	plan := rawHealthPlan()
	plan.Engine = adjudication.NewCanonicalEngine(func(context.Context, rpc.Request, jsonsafe.Value, rpc.AdmissionCaller) (adjudication.CanonicalResult, error) {
		return adjudication.CanonicalResult{}, rpc.ErrInvalidCanonicalResult
	}, "health")
	agg, _, plan := responseHealthAggregator(t, plan, "voting", `"a"`, `"b"`, `"c"`)
	_, err := agg.ExecutePlan(context.Background(), rpc.Request{Method: "m"}, plan, false, receiveLimitsForTests())
	if !errors.Is(err, rpc.ErrInvalidCanonicalResult) {
		t.Fatalf("expected cluster encoding failure, got %v", err)
	}
	for _, src := range agg.pool.VotingMembers() {
		if h := src.Health(); h.Failures != 0 {
			t.Fatalf("overall error assigned source blame: %+v", h)
		}
	}
}
