package read

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/codermaybe/ethguard/internal/jsonsafe"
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
		basis: testInvocation(snap, sources),
	}

	basis := state.basis
	if basis.Size() != 3 {
		t.Fatalf("basis size = %d, want the three captured members", basis.Size())
	}
	if basis.Required() != 2 {
		t.Fatalf("basis required = %d, want the frozen threshold", basis.Required())
	}
	seen := map[string]bool{}
	for index := range basis.Size() {
		ref := basis.Member(index)
		seen[ref.ID] = true
	}
	if len(seen) != 3 {
		t.Fatalf("basis members = %v, want exactly the captured three", seen)
	}
	if state.basis.Required() != 2 {
		t.Fatal("the invocation lost its corroboration snapshot")
	}
}

func TestAdmissionDoesNotRejectCanceledOrUnscheduledSources(t *testing.T) {
	process := func(context.Context, rpc.Request, jsonsafe.Value, rpc.AdmissionCaller) (adjudication.CanonicalResult, error) {
		t.Fatal("processing ran without an available response")
		return adjudication.CanonicalResult{}, nil
	}
	state := &invocationState{ctx: context.Background(), plan: &adjudication.ReadPlan{Engine: adjudication.NewCanonicalEngine(process, "fixture")}, slots: slotsFromEmissions([]pool.Emission{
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
		plan: &adjudication.ReadPlan{Engine: adjudication.NewCanonicalEngine(func(context.Context, rpc.Request, jsonsafe.Value, rpc.AdmissionCaller) (adjudication.CanonicalResult, error) {
			return adjudication.CanonicalResult{}, rpc.ErrInvalidCanonicalResult
		}, "fixture")},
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
			state := invocationState{ctx: t.Context(),
				plan:  &adjudication.ReadPlan{Engine: engine},
				basis: testInvocation(corrob, sources)}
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

func TestForwardedCancellationAfterTransportFailurePreservesFixedMembership(t *testing.T) {
	firstFailed := make(chan struct{})
	allowReturn := make(chan struct{})
	var secondCalls int
	transportErr := errors.New("first source transport failure")
	cause := errors.New("caller stopped round")
	dialer := slotScriptDialer{
		"http://a.test": func(context.Context, string) rpc.Response {
			close(firstFailed)
			<-allowReturn
			return rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeStarted, Cause: transportErr}}
		},
		"http://b.test": func(context.Context, string) rpc.Response {
			secondCalls++
			return rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeCompleted}, Answer: rpc.Answer{Kind: rpc.AnswerResult, Result: json.RawMessage(`1`)}}
		},
	}
	p := fixedPoolWith(t, 0, []pool.PoolOption{pool.WithDialer(dialer)},
		pool.Member{Name: "a", URL: "http://a.test"}, pool.Member{Name: "b", URL: "http://b.test"})
	recorder := &captureRecorder{}
	agg := New(p, adjudication.Corroboration{Mode: rpc.CorroborationForwarded}, WithRecorder(recorder))
	ctx, cancel := context.WithCancelCause(t.Context())
	defer cancel(nil)
	result := make(chan struct {
		decision rpc.Decision
		err      error
	}, 1)
	go func() {
		decision, err := agg.ExecutePlan(ctx, rpc.Request{Method: "m"}, adjudication.ReadPlan{
			Method: "m", Workload: adjudication.WorkloadSmall, Engine: adjudicationfixture.Strict(rpc.EncodeCanonicalJSON),
		}, false, receiveLimitsForTests())
		result <- struct {
			decision rpc.Decision
			err      error
		}{decision, err}
	}()
	<-firstFailed
	cancel(cause)
	close(allowReturn)
	got := <-result
	if !errors.Is(got.err, context.Canceled) || !errors.Is(got.err, cause) {
		t.Fatalf("caller cancellation was lost: decision=%+v err=%v", got.decision, got.err)
	}
	members := p.VotingMembers()
	if secondCalls != 0 || got.decision.Adjudication.Basis != 2 || len(got.decision.Participants) != 2 || len(got.decision.Sources) != 2 {
		t.Fatalf("forwarding changed frozen membership/dispatch: second=%d decision=%+v", secondCalls, got.decision)
	}
	for i, member := range members {
		if got.decision.Participants[i] != member.Ref() || got.decision.Sources[i].Source != member.Ref() {
			t.Fatalf("frozen member %d changed: participants=%+v sources=%+v", i, got.decision.Participants, got.decision.Sources)
		}
	}
	if !got.decision.Sources[0].Attempted || !errors.Is(got.decision.Sources[0].Exchange.Cause, transportErr) || got.decision.Sources[1].Attempted || got.decision.Sources[1].Exchange.Cause != nil || got.decision.Sources[1].Answer.Kind != rpc.AnswerUnassessed {
		t.Fatalf("source facts include fabricated cancellation: %+v", got.decision.Sources)
	}
	if len(recorder.events) != 1 || len(recorder.events[0].Attempts) != 1 || recorder.events[0].Attempts[0].Source != "a" || !recorder.events[0].Attempts[0].Failed {
		t.Fatalf("unexpected decision event: %+v", recorder.events)
	}
	health := p.VotingMembers()[0].Health()
	if health.Failures != 0 || health.Successes != 0 || health.RequestInFlight != 0 {
		t.Fatalf("caller cancellation rewrote source health: %+v", health)
	}
	if health := p.VotingMembers()[1].Health(); health.Failures != 0 || health.Successes != 0 || health.RequestInFlight != 0 {
		t.Fatalf("undispatched source health changed: %+v", health)
	}
}

func TestBatchCallerCutoffUnattemptedEmissionIsCollectionOnly(t *testing.T) {
	members := namedSources(t, "s")
	snap := adjudication.Corroboration{Floor: 1}
	state := &invocationState{
		ctx: t.Context(), basis: testInvocation(snap, members), preparedMethod: "m",
	}
	state.initializeMemberSlots(members)
	state.collectErr = context.Canceled
	agg := New(nil, snap)
	state.receiveBatchEmission(0, pool.Emission{
		Src:      members[0],
		Response: rpc.Response{Exchange: rpc.Exchange{Cause: context.Canceled}},
	}, context.Canceled)
	exit := agg.unknownExit(state, time.Now(), context.Canceled, rpc.ReasonUnassessed)
	if exit == nil || len(exit.decision.Sources) != 1 {
		t.Fatalf("caller cutoff lost its frozen source slot: %+v", exit)
	}
	fact := exit.decision.Sources[0]
	if fact.Attempted || fact.Exchange != (rpc.Exchange{}) || fact.Answer != (rpc.AnswerSummary{}) {
		t.Fatalf("unattempted emission acquired observed source facts: %+v", fact)
	}
	if len(exit.decision.SourceFaults) != 0 || len(exit.decision.CollectionFaults) != 1 || !errors.Is(exit.decision.CollectionFaults[0], context.Canceled) {
		t.Fatalf("unattempted cancellation attribution: %+v", exit.decision)
	}
}

func TestPoolCloseAfterFreezePreservesUnattemptedMembers(t *testing.T) {
	for _, route := range []string{"symmetric", "voting", "forward mode"} {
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
			recorder := &captureRecorder{}
			opts := []Option{WithRecorder(recorder)}
			corrob := adjudication.Corroboration{Floor: 1}
			if route == "voting" || route == "forward mode" {
				mode, floor := rpc.CorroborationMajority, 2
				if route == "forward mode" {
					mode, floor = rpc.CorroborationForwarded, 0
				}
				corrob = mustCorroboration(t, mode, floor)
			}
			decision, err := New(p, corrob, opts...).ExecutePlan(context.Background(), rpc.Request{Method: "m"}, plan, false, receiveLimitsForTests())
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
