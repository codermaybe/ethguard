package read

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/codermaybe/ethguard/internal/jsonsafe"
	"testing"

	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/internal/sources/pool"
	"github.com/codermaybe/ethguard/internal/verification/testkit/adjudicationfixture"
	"github.com/codermaybe/ethguard/rpc"
)

// The invocation's basis is frozen at entry: later health or scheduling state
// cannot fold a new member into the denominator, and the aggregator's phases
// all run on that one frozen value.
func TestInvocationBasisStaysFrozenAcrossRounds(t *testing.T) {
	sources := namedSources(t, "a", "b", "c")
	snap := adjudication.Corroboration{Mode: rpc.CorroborationMajority, Floor: 2}
	state := &invocationState{
		snap: snap,
	}
	state.invocation = beginInvocation(snap, sources, nil, false)

	basis := state.invocation.Basis()
	if basis.Size() != 3 {
		t.Fatalf("basis size = %d, want the three captured members", basis.Size())
	}
	if basis.Required() != 2 {
		t.Fatalf("basis required = %d, want the frozen threshold", basis.Required())
	}
	seen := map[string]bool{}
	for _, ref := range basis.Members {
		seen[ref.ID] = true
	}
	if len(seen) != 3 {
		t.Fatalf("basis members = %v, want exactly the captured three", seen)
	}
	if state.invocation.ID() == "" {
		t.Fatal("the invocation lost its identity")
	}
}

func TestAdmissionDoesNotRejectCanceledOrUnscheduledSources(t *testing.T) {
	process := func(context.Context, rpc.Request, jsonsafe.Value, rpc.AdmissionCaller) (adjudication.CanonicalResult, error) {
		t.Fatal("processing ran without an available response")
		return adjudication.CanonicalResult{}, nil
	}
	state := &invocationState{ctx: context.Background(), engine: adjudication.NewCanonicalEngine(process, "fixture"), slots: slotsFromEmissions([]pool.Emission{
		{Response: rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeNotStarted, Cause: context.Canceled}}},
		{Attempted: true, Response: rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeStarted, Cause: context.DeadlineExceeded}}},
	})}
	(&Aggregator{}).admitBatch(state)
	for _, emission := range state.slots {
		if emission.Response.Answer.Interpretation.State != rpc.InterpretationUnassessed || emission.Response.Answer.Interpretation.Cause != nil {
			t.Fatalf("absence became method rejection: %+v", emission.Response)
		}
	}
}

func TestCanonicalInternalFailureRetainsFactsAndReleasesBody(t *testing.T) {
	response := rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeCompleted}, Answer: rpc.Answer{Kind: rpc.AnswerResult, Result: json.RawMessage(`null`)}}
	state := &invocationState{ctx: context.Background(), slots: slotsFromEmissions([]pool.Emission{{Attempted: true, Response: response}}),
		engine: adjudication.NewCanonicalEngine(func(context.Context, rpc.Request, jsonsafe.Value, rpc.AdmissionCaller) (adjudication.CanonicalResult, error) {
			return adjudication.CanonicalResult{}, rpc.ErrInvalidCanonicalResult
		}, "fixture"),
	}
	(&Aggregator{}).admitBatch(state)
	got := state.slots[0].sourceFacts()
	if !errors.Is(state.internalFault, rpc.ErrInvalidCanonicalResult) || got.Answer.Interpretation.State != rpc.InterpretationInternalFailure || got.Exchange != response.Exchange || state.slots[0].Response.Answer.Result != nil || got.Answer.Kind != rpc.AnswerResult {
		t.Fatalf("internal failure lost attribution/facts: %+v, %v", got, state.internalFault)
	}
	if !attemptSucceeded(got) {
		t.Fatal("internal canonical failure blamed the provider")
	}
}

func TestResolutionUsesConstructionRuleAndFixedBasis(t *testing.T) {
	for _, tc := range []struct {
		name                       string
		floor, available, required int
		status                     rpc.Status
		err                        error
	}{
		{name: "one response cannot shrink majority", floor: 1, available: 1, required: 2, status: rpc.Unknown, err: rpc.ErrInsufficientSupport},
		{name: "construction floor", floor: 3, available: 2, required: 3, status: rpc.Unknown, err: rpc.ErrInsufficientSupport},
		{name: "majority accepted", floor: 2, available: 2, required: 2, status: rpc.Corroborated},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sources := namedSources(t, "a", "b", "c")
			corrob := mustCorroboration(t, rpc.CorroborationMajority, tc.floor)
			engine := adjudicationfixture.Strict(rpc.EncodeCanonicalJSON)
			state := invocationState{ctx: t.Context(), snap: corrob,
				plan:       &adjudication.ReadPlan{Engine: engine},
				engine:     engine,
				invocation: beginInvocation(corrob, sources, nil, false)}
			for i, source := range sources {
				response := rpc.Response{Exchange: rpc.Exchange{Cause: errors.New("dial failed")}}
				if i < tc.available {
					response = rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeCompleted}, Answer: rpc.Answer{Kind: rpc.AnswerResult, Result: json.RawMessage(`1`)}}
				}
				emission := pool.Emission{Src: source, Attempted: true, Response: response}
				state.slots = append(state.slots, memberSlot{Emission: emission})
			}
			(&Aggregator{}).admitBatch(&state)
			decision, err := state.resolveValue()
			if !errors.Is(err, tc.err) || decision.Status != tc.status || decision.Adjudication.Required != tc.required || decision.Adjudication.Basis != 3 {
				t.Fatalf("selected resolution contract overwritten: %+v, %v", decision, err)
			}
			if err == nil && (decision.Adjudication.Reason != rpc.ReasonAccepted || len(decision.Support) < decision.Adjudication.Required) {
				t.Fatalf("contradictory acceptance: %+v", decision)
			}
		})
	}
}

// Closing the pool after the invocation freezes membership is an operation
// failure. Every frozen member remains visible without an invented attempt.
func TestPoolCloseAfterFreezePreservesUnattemptedMembers(t *testing.T) {
	for _, route := range []string{"symmetric", "voting", "forward mode", "forward policy"} {
		t.Run(route, func(t *testing.T) {
			p := fixedPool(t,
				pool.Member{Name: "a", URL: "http://127.0.0.1:9100"},
				pool.Member{Name: "b", URL: "http://127.0.0.1:9101"},
			)
			members := p.VotingMembers()
			plan := adjudication.ReadPlan{Method: "m", Workload: adjudication.WorkloadSmall, Engine: adjudicationfixture.Strict(rpc.EncodeCanonicalJSON),
				ValidateRequest: func(_ context.Context, view adjudication.RequestView) error {
					req := view.Request()
					_ = req
					p.Close()
					return nil
				},
			}
			if route == "forward policy" {
				plan.Engine = adjudication.ForwardEngine()
			}
			recorder := &captureRecorder{}
			opts := []Option{WithPlans(map[string]adjudication.ReadPlan{"m": plan}), WithRecorder(recorder)}
			corrob := adjudication.Corroboration{Floor: 1}
			if route == "voting" || route == "forward mode" {
				mode, floor := rpc.CorroborationMajority, 2
				if route == "forward mode" {
					mode, floor = rpc.CorroborationForwarded, 0
				}
				corrob = mustCorroboration(t, mode, floor)
			}
			decision, err := New(p, corrob, opts...).Aggregate(context.Background(), rpc.Request{Method: "m"}, TestReceiveLimits())
			if !errors.Is(err, pool.ErrClosed) || errors.Is(err, rpc.ErrInvalidOutcome) || decision.Status != rpc.Unknown || decision.Adjudication.Reason != rpc.ReasonUnassessed {
				t.Fatalf("close became a resolver failure: %+v, %v", decision, err)
			}
			if decision.Adjudication.Basis != len(members) || len(decision.Sources) != len(members) || len(decision.Participants) != len(members) {
				t.Fatalf("frozen membership lost: %+v", decision)
			}
			for i, source := range decision.Sources {
				if source.Source != members[i].Ref() || source.Attempted || source.Relation != rpc.VerdictAbsent || source.Exchange != (rpc.Exchange{}) || source.Answer != (rpc.AnswerSummary{}) {
					t.Fatalf("unvisited member acquired response facts: %+v", source)
				}
				if health := members[i].Health(); health.Successes != 0 || health.Failures != 0 {
					t.Fatalf("unattempted member accounted: %+v", health)
				}
			}
			if len(decision.SourceFaults) != 0 || len(decision.CollectionFaults) != 1 || !errors.Is(decision.CollectionFaults[0], pool.ErrClosed) || len(decision.Faults) != 1 || !errors.Is(decision.Faults[0], pool.ErrClosed) {
				t.Fatalf("collection error lost or assigned to sources: %+v", decision)
			}
			if len(recorder.events) != 1 || len(recorder.events[0].Attempts) != 0 || recorder.events[0].Faults != 1 {
				t.Fatalf("invented source attempts: %+v", recorder.events)
			}
		})
	}
}
