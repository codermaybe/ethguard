package read

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/codermaybe/ethguard/internal/jsonsafe"
	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/internal/sources/pool"
	"github.com/codermaybe/ethguard/internal/verification/testkit/adjudicationfixture"
	"github.com/codermaybe/ethguard/rpc"
)

type integrityProtocolCause struct{ code int }

func (e integrityProtocolCause) Error() string  { return "dependency protocol cause" }
func (e integrityProtocolCause) ErrorCode() int { return e.code }

func TestPoolDependencyStructuralFailureDuringBindCannotHideBehindMajority(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		protocol := integrityProtocolCause{code: -32000}
		releaseHealthy := make(chan struct{})
		var primaryCalls, dependencyCalls [3]atomic.Int32
		dialer := slotScriptDialer{}
		members := make([]pool.Member, len(primaryCalls))
		for i := range members {
			endpoint := fmt.Sprintf("https://bind-integrity-%d.example", i)
			members[i] = pool.Member{Name: fmt.Sprintf("source-%d", i), URL: endpoint}
			index := i
			dialer[endpoint] = func(ctx context.Context, method string) rpc.Response {
				switch method {
				case "m":
					primaryCalls[index].Add(1)
					return slotResult(`"0x1"`)
				case "dependency":
					dependencyCalls[index].Add(1)
					if index > 0 {
						select {
						case <-releaseHealthy:
						case <-ctx.Done():
							return rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeStarted, Cause: ctx.Err()}}
						}
					}
					if index == 0 {
						return rpc.Response{
							Exchange: rpc.Exchange{Progress: rpc.ExchangeCompleted, HTTPStatus: 200},
							Answer:   rpc.Answer{Kind: rpc.AnswerProtocolError, Result: []byte(`"0x1"`), RPCError: &rpc.RPCError{Code: -32000}, Cause: protocol},
						}
					}
					return slotResult(`"0x1"`)
				default:
					t.Errorf("unexpected method %q", method)
					return rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeStarted, Cause: errors.New("unexpected method")}}
				}
			}
		}
		p := fixedPoolWith(t, 0, []pool.PoolOption{pool.WithDialer(dialer)}, members...)
		sources := p.VotingMembers()
		rule := adjudication.Corroboration{Mode: rpc.CorroborationMajority, Floor: 2}
		plan := adjudication.ReadPlan{
			Method: "m", Workload: adjudication.WorkloadSmall,
			Engine: adjudicationfixture.Strict(rpc.EncodeCanonicalJSON),
			Bind: func(ctx context.Context, _ rpc.Request, _ *rpc.ReferenceEvidence, _ jsonsafe.Value, call rpc.AdmissionCaller) error {
				_, err := call(ctx, "dependency", nil)
				return err
			},
		}
		recorder := &captureRecorder{}
		agg := New(p, rule, WithRecorder(recorder))
		state := &invocationState{
			ctx: t.Context(), plan: &plan, basis: FreezeBasis(sources, rule),
			preparedMethod: "m", admissionRequest: rpc.Request{Method: "m"},
			reference: &rpc.ReferenceEvidence{},
		}
		done := make(chan struct{})
		go func() {
			agg.observe(state, sources)
			close(done)
		}()
		synctest.Wait()
		close(releaseHealthy)
		synctest.Wait()
		<-done
		state.finalizeHealth()
		exit := agg.resolvePhase(state, time.Now())
		if exit == nil || !errors.Is(exit.err, rpc.ErrInvalidOutcome) || !errors.Is(exit.err, rpc.ErrInvalidResponseState) || !errors.Is(exit.err, protocol) {
			t.Fatalf("Bind dependency corruption did not terminate the round: %+v", exit)
		}
		if exit.decision.Status != rpc.Unknown || exit.decision.Adjudication.Reason != rpc.ReasonInternalFailure || len(exit.decision.Value) != 0 || len(exit.decision.Sources) != 3 {
			t.Fatalf("majority concealed Bind dependency corruption: %+v", exit.decision)
		}
		if len(exit.decision.SourceFaults) != 0 || len(exit.decision.CollectionFaults) != 0 || len(exit.decision.Faults) != 1 {
			t.Fatalf("Bind dependency corruption was misattributed: %+v", exit.decision)
		}
		if !errors.Is(exit.decision.Sources[0].Answer.Interpretation.Cause, protocol) || !errors.Is(exit.decision.Sources[0].Answer.Interpretation.Cause, rpc.ErrInvalidResponseState) {
			t.Fatalf("Bind source observation lost structural cause: %+v", exit.decision.Sources[0])
		}
		if len(recorder.events) != 1 || recorder.events[0].Status != "failed" || recorder.events[0].Faults != 1 || len(recorder.events[0].Attempts) != 3 {
			t.Fatalf("Bind internal failure event: %+v", recorder.events)
		}
		for _, attempt := range recorder.events[0].Attempts {
			if attempt.Failed {
				t.Fatalf("Bind internal failure marked provider attempt failed: %+v", recorder.events[0])
			}
		}
		for i := range primaryCalls {
			if primaryCalls[i].Load() != 1 || dependencyCalls[i].Load() != 1 {
				t.Fatalf("source %d calls = primary %d, dependency %d", i, primaryCalls[i].Load(), dependencyCalls[i].Load())
			}
			health := sources[i].Health()
			if health.Successes != 0 || health.Failures != 0 || health.RequestInFlight != 0 {
				t.Fatalf("Bind structural failure changed health or leaked source %d: %+v", i, health)
			}
		}
	})
}

func TestDependencyStructuralFailureDuringBindRetainsOwnership(t *testing.T) {
	protocol := integrityProtocolCause{code: -32000}
	var dependencyCalls atomic.Int32
	dialer := slotScriptDialer{"https://dependency.example": func(context.Context, string) rpc.Response {
		dependencyCalls.Add(1)
		return rpc.Response{
			Exchange: rpc.Exchange{Progress: rpc.ExchangeCompleted, HTTPStatus: 200},
			Answer:   rpc.Answer{Kind: rpc.AnswerProtocolError, Result: json.RawMessage(`"invalid mixed answer"`), RPCError: &rpc.RPCError{Code: -32000}, Cause: protocol},
		}
	}}
	p := fixedPoolWith(t, 1, []pool.PoolOption{pool.WithDialer(dialer)}, pool.Member{Name: "dependency", URL: "https://dependency.example"})
	members := p.VotingMembers()
	snap := adjudication.Corroboration{Floor: 1}
	engine := adjudication.NewCanonicalEngine(func(context.Context, rpc.Request, jsonsafe.Value, rpc.AdmissionCaller) (adjudication.CanonicalResult, error) {
		return adjudication.NewCanonicalResult(json.RawMessage(`{"core":1}`), nil)
	}, "binding-integrity")
	a := New(p, snap)
	state := &invocationState{ctx: t.Context(), plan: &adjudication.ReadPlan{Method: "eth_syncing", Engine: engine}, preparedMethod: "eth_syncing", reference: &rpc.ReferenceEvidence{}, basis: testInvocation(snap, members)}
	state.slots = []memberSlot{{Emission: pool.Emission{Src: members[0], Attempted: true, Response: slotResult(`{"startingBlock":"0x0","currentBlock":"0x1","highestBlock":"0x2"}`)}}}
	state.plan.Bind = func(ctx context.Context, _ rpc.Request, _ *rpc.ReferenceEvidence, _ jsonsafe.Value, call rpc.AdmissionCaller) error {
		_, err := call(ctx, "eth_getBlockByHash", nil)
		return err
	}
	a.admitSlot(state, 0)
	state.finalizeHealth()
	if dependencyCalls.Load() != 1 || !errors.Is(state.internalFault, rpc.ErrInvalidOutcome) || !errors.Is(state.internalFault, rpc.ErrInvalidResponseState) || !errors.Is(state.internalFault, protocol) {
		t.Fatalf("dependency/Bind lost internal cause or call fact: calls=%d fault=%v", dependencyCalls.Load(), state.internalFault)
	}
	if health := members[0].Health(); health.Successes != 0 || health.Failures != 0 {
		t.Fatalf("dependency structural failure blamed source: %+v", health)
	}
	exit := a.resolvePhase(state, time.Now())
	if exit == nil || !errors.Is(exit.err, protocol) || exit.decision.Status != rpc.Unknown || exit.decision.Adjudication.Reason != rpc.ReasonInternalFailure {
		t.Fatalf("dependency/Bind corruption did not terminate round: %+v", exit)
	}
}

func TestBindInvalidResponseStateKeepsExchangeNeutral(t *testing.T) {
	const endpoint = "https://bind-invalid-state.example"
	dialer := slotScriptDialer{endpoint: func(context.Context, string) rpc.Response { return slotResult(`"0x1"`) }}
	p := fixedPoolWith(t, 0, []pool.PoolOption{pool.WithDialer(dialer)}, pool.Member{Name: "only", URL: endpoint})
	members := p.VotingMembers()
	rule := adjudication.Corroboration{Mode: rpc.CorroborationForwarded, Floor: 1}
	plan := adjudication.ReadPlan{
		Method: "m", Workload: adjudication.WorkloadSmall, Engine: adjudicationfixture.Strict(rpc.EncodeCanonicalJSON),
		Bind: func(context.Context, rpc.Request, *rpc.ReferenceEvidence, jsonsafe.Value, rpc.AdmissionCaller) error {
			return rpc.ErrInvalidResponseState
		},
	}
	state := &invocationState{
		ctx: t.Context(), plan: &plan, basis: FreezeBasis(members, rule), preparedMethod: "m",
		admissionRequest: rpc.Request{Method: "m"}, reference: &rpc.ReferenceEvidence{},
	}
	agg := New(p, rule)
	agg.observe(state, members)
	exit := agg.resolvePhase(state, time.Now())
	state.finalizeHealth()
	if exit == nil || !errors.Is(exit.err, rpc.ErrInvalidResponseState) || exit.decision.Status != rpc.Unknown || exit.decision.Adjudication.Reason != rpc.ReasonInternalFailure {
		t.Fatalf("Bind failure did not stop resolution: %+v", exit)
	}
	d := exit.decision
	if len(d.SourceFaults) != 0 || len(d.CollectionFaults) != 0 || len(d.Faults) != 1 || !errors.Is(d.Faults[0], rpc.ErrInvalidResponseState) || len(d.Sources) != 1 || d.Sources[0].Answer.Kind != rpc.AnswerResult || d.Sources[0].Answer.Interpretation.State != rpc.InterpretationInternalFailure {
		t.Fatalf("Bind changed the exchange or blamed the provider: %+v", d)
	}
	if h := members[0].Health(); h.Successes != 0 || h.Failures != 0 || h.RequestInFlight != 0 {
		t.Fatalf("Bind failure changed source health or leaked capacity: %+v", h)
	}
}

func TestBindingInternalFailureCannotHideBehindMajority(t *testing.T) {
	protocol := integrityProtocolCause{code: -32000}
	causes := []struct {
		name  string
		cause error
	}{
		{name: "standalone", cause: rpc.ErrInvalidResponseState},
		{name: "mixed-protocol", cause: errors.Join(rpc.ErrInvalidResponseState, protocol)},
	}
	for _, failure := range causes {
		for _, order := range [][3]int{{0, 1, 2}, {1, 2, 0}} {
			t.Run(failure.name+fmt.Sprint(order), func(t *testing.T) {
				a, state := slotFixture(t)
				state.reference = &rpc.ReferenceEvidence{}
				state.plan.Bind = func(_ context.Context, _ rpc.Request, _ *rpc.ReferenceEvidence, view jsonsafe.Value, _ rpc.AdmissionCaller) error {
					if string(view.Raw()) == string(state.slots[0].Response.Answer.Result) {
						return failure.cause
					}
					return nil
				}
				// Use distinct source content so only A's same-source binding fails.
				state.slots[0].Response = slotResult(`{"startingBlock":"0x0","currentBlock":"0x1","highestBlock":"0x2","vendor":0}`)
				for _, i := range order {
					a.admitSlot(state, i)
				}
				exit := a.resolvePhase(state, time.Now())
				if exit == nil || !errors.Is(exit.err, rpc.ErrInvalidResponseState) || failure.name == "mixed-protocol" && !errors.Is(exit.err, protocol) || exit.decision.Status != rpc.Unknown || exit.decision.Adjudication.Reason != rpc.ReasonInternalFailure || exit.decision.Value != nil {
					t.Fatalf("binding corruption hidden: %+v", exit)
				}
				for _, fault := range exit.decision.SourceFaults {
					if fault.Source == state.slots[0].Src.Ref() {
						t.Fatalf("internal bind blamed source: %+v", fault)
					}
				}
			})
		}
	}
}
