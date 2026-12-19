package read

import (
	"context"
	"encoding/json"
	"errors"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/internal/sources/pool"
	"github.com/codermaybe/ethguard/internal/verification/testkit/adjudicationfixture"
	"github.com/codermaybe/ethguard/rpc"
)

func TestSingleSourceForwardedInternalHandoffIsNotFleetFailure(t *testing.T) {
	protocol := integrityProtocolCause{code: -32000}
	var calls atomic.Int32
	const endpoint = "https://forwarded-integrity.example"
	dialer := slotScriptDialer{endpoint: func(context.Context, string) rpc.Response {
		calls.Add(1)
		return rpc.Response{
			Exchange: rpc.Exchange{Progress: rpc.ExchangeCompleted, HTTPStatus: 200},
			Answer: rpc.Answer{
				Kind:     rpc.AnswerResult,
				Result:   []byte(`"0x1"`),
				RPCError: &rpc.RPCError{Code: -32000, Message: "inconsistent handoff"},
				Cause:    protocol,
			},
		}
	}}
	p := fixedPoolWith(t, 0, []pool.PoolOption{pool.WithDialer(dialer)}, pool.Member{Name: "only", URL: endpoint})
	recorder := &captureRecorder{}
	rule := adjudication.Corroboration{Mode: rpc.CorroborationForwarded, Floor: 1}
	plan := adjudication.ReadPlan{Method: "m", Workload: adjudication.WorkloadSmall, Engine: adjudicationfixture.Strict(rpc.EncodeCanonicalJSON)}
	decision, err := New(p, rule, WithRecorder(recorder)).ExecutePlan(context.Background(), rpc.Request{Method: "m"}, plan, false, receiveLimitsForTests())
	if !errors.Is(err, rpc.ErrInvalidOutcome) || !errors.Is(err, rpc.ErrInvalidResponseState) || !errors.Is(err, protocol) || errors.Is(err, pool.ErrAllSourcesDown) {
		t.Fatalf("single-source Forwarded handoff chain = %v", err)
	}
	if decision.Status != rpc.Unknown || decision.Adjudication.Reason != rpc.ReasonInternalFailure || len(decision.Value) != 0 || len(decision.Sources) != 1 {
		t.Fatalf("single-source Forwarded corruption did not fail closed: %+v", decision)
	}
	if len(decision.SourceFaults) != 0 || len(decision.CollectionFaults) != 0 || len(decision.Faults) != 1 || !errors.Is(decision.Faults[0], rpc.ErrInvalidOutcome) {
		t.Fatalf("single-source Forwarded corruption misattributed: %+v", decision)
	}
	if calls.Load() != 1 {
		t.Fatalf("single source called %d times, want one", calls.Load())
	}
	if h := p.VotingMembers()[0].Health(); h.Successes != 0 || h.Failures != 0 || h.RequestInFlight != 0 {
		t.Fatalf("adapter corruption changed source health: %+v", h)
	}
	if len(recorder.events) != 1 || recorder.events[0].Status != "failed" || recorder.events[0].Faults != 1 || len(recorder.events[0].Attempts) != 1 || recorder.events[0].Attempts[0].Failed {
		t.Fatalf("single-source Forwarded event: %+v", recorder.events)
	}
}

func TestCompositeReadSummaryInternalFailureCannotHideBehindMajority(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		protocol := integrityProtocolCause{code: -32000}
		releaseHealthy := make(chan struct{})
		var calls [3]atomic.Int32
		dialer := slotScriptDialer{}
		members := make([]pool.Member, len(calls))
		for i := range members {
			name := string(rune('a' + i))
			endpoint := "https://composite-integrity-" + name + ".example"
			members[i] = pool.Member{Name: name, URL: endpoint}
			index := i
			dialer[endpoint] = func(ctx context.Context, method string) rpc.Response {
				calls[index].Add(1)
				if method != "dependency" {
					t.Errorf("dependency method = %q", method)
				}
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
						Answer: rpc.Answer{
							Kind:     rpc.AnswerResult,
							Result:   []byte(`"0x1"`),
							RPCError: &rpc.RPCError{Code: -32000, Message: "inconsistent dependency handoff"},
							Cause:    protocol,
						},
					}
				}
				return slotResult(`"0x1"`)
			}
		}
		p := fixedPoolWith(t, 0, []pool.PoolOption{pool.WithDialer(dialer)}, members...)
		sources := p.VotingMembers()
		rule := adjudication.Corroboration{Mode: rpc.CorroborationMajority, Floor: 2}
		plan := adjudication.ReadPlan{
			Method:   "m",
			Workload: adjudication.WorkloadSmall,
			Engine:   adjudicationfixture.Strict(rpc.EncodeCanonicalJSON),
			Read: func(ctx context.Context, _ rpc.Request, _ *rpc.ReferenceEvidence, call rpc.AdmissionCaller) (json.RawMessage, rpc.Interpretation, error) {
				raw, err := call(ctx, "dependency", nil)
				return raw, rpc.Interpretation{}, err
			},
		}
		recorder := &captureRecorder{}
		agg := New(p, rule, WithRecorder(recorder))
		state := &invocationState{
			ctx:              t.Context(),
			plan:             &plan,
			basis:            FreezeBasis(sources, rule),
			preparedMethod:   "m",
			admissionRequest: rpc.Request{Method: "m"},
			reference:        &rpc.ReferenceEvidence{},
		}
		done := make(chan struct{})
		go func() {
			agg.observe(state, sources)
			close(done)
		}()
		synctest.Wait()
		if !errors.Is(state.internalFault, rpc.ErrInvalidOutcome) {
			close(releaseHealthy)
			synctest.Wait()
			<-done
			t.Fatalf("real composite Read path lost internal failure before majority: %v", state.internalFault)
		}
		close(releaseHealthy)
		synctest.Wait()
		<-done
		state.finalizeHealth()
		exit := agg.resolvePhase(state, time.Now())
		if exit == nil || !errors.Is(exit.err, rpc.ErrInvalidOutcome) || !errors.Is(exit.err, rpc.ErrInvalidResponseState) || !errors.Is(exit.err, protocol) {
			t.Fatalf("composite summary lost its structural cause: %+v", exit)
		}
		if exit.decision.Status != rpc.Unknown || exit.decision.Adjudication.Reason != rpc.ReasonInternalFailure || len(exit.decision.Value) != 0 || len(exit.decision.Sources) != 3 {
			t.Fatalf("majority concealed composite internal failure: %+v", exit.decision)
		}
		if len(exit.decision.SourceFaults) != 0 || len(exit.decision.CollectionFaults) != 0 || len(exit.decision.Faults) != 1 || !errors.Is(exit.decision.Faults[0], rpc.ErrInvalidOutcome) {
			t.Fatalf("composite internal failure was misattributed: %+v", exit.decision)
		}
		if !errors.Is(exit.decision.Sources[0].Exchange.Cause, protocol) || !errors.Is(exit.decision.Sources[0].Exchange.Cause, rpc.ErrInvalidResponseState) {
			t.Fatalf("composite source observation lost structural cause: %+v", exit.decision.Sources[0])
		}
		for i := range calls {
			if calls[i].Load() != 1 {
				t.Fatalf("source %d dependency calls = %d, want one", i, calls[i].Load())
			}
			health := sources[i].Health()
			if health.Failures != 0 || health.RequestInFlight != 0 {
				t.Fatalf("source %d blamed or leaked work: %+v", i, health)
			}
		}
		if len(recorder.events) != 1 || recorder.events[0].Faults != 1 || len(recorder.events[0].Attempts) != 3 {
			t.Fatalf("composite internal failure event: %+v", recorder.events)
		}
	})
}

func TestSingleSourceForwardedInvalidResponseStateIsInternal(t *testing.T) {
	protocol := integrityProtocolCause{code: -32000}
	cases := []struct {
		name         string
		cause        error
		wantProtocol bool
	}{
		{name: "standalone", cause: rpc.ErrInvalidResponseState},
		{name: "mixed-protocol", cause: errors.Join(rpc.ErrInvalidResponseState, protocol), wantProtocol: true},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			var calls atomic.Int32
			const endpoint = "https://forwarded-invalid-state.example"
			dialer := slotScriptDialer{endpoint: func(context.Context, string) rpc.Response {
				calls.Add(1)
				return rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeStarted, Cause: testCase.cause}}
			}}
			p := fixedPoolWith(t, 0, []pool.PoolOption{pool.WithDialer(dialer)}, pool.Member{Name: "only", URL: endpoint})
			rule := adjudication.Corroboration{Mode: rpc.CorroborationForwarded, Floor: 1}
			plan := adjudication.ReadPlan{Method: "m", Workload: adjudication.WorkloadSmall, Engine: adjudicationfixture.Strict(rpc.EncodeCanonicalJSON)}
			decision, err := New(p, rule).ExecutePlan(context.Background(), rpc.Request{Method: "m"}, plan, false, receiveLimitsForTests())
			if !errors.Is(err, rpc.ErrInvalidResponseState) || testCase.wantProtocol && !errors.Is(err, protocol) || errors.Is(err, pool.ErrAllSourcesDown) {
				t.Fatalf("single-source Forwarded error chain = %v", err)
			}
			if decision.Status != rpc.Unknown || decision.Adjudication.Reason != rpc.ReasonInternalFailure || len(decision.Value) != 0 || len(decision.SourceFaults) != 0 || len(decision.CollectionFaults) != 0 || len(decision.Faults) != 1 {
				t.Fatalf("single-source Forwarded response state was not an internal exit: %+v", decision)
			}
			if calls.Load() != 1 {
				t.Fatalf("single source called %d times, want one", calls.Load())
			}
			if h := p.VotingMembers()[0].Health(); h.Successes != 0 || h.Failures != 0 || h.RequestInFlight != 0 {
				t.Fatalf("internal response state changed provider health: %+v", h)
			}
		})
	}
}

func TestBatchCallerCutoffSeparatesInternalHandoff(t *testing.T) {
	stopped := errors.New("caller stopped the read")
	protocol := integrityProtocolCause{code: -32000}
	for _, route := range []string{"forward", "symmetric"} {
		for _, tc := range []struct {
			name     string
			caller   error
			internal error
			deadline bool
		}{
			{name: "canceled", caller: stopped, internal: rpc.ErrInvalidResponseState},
			{name: "deadline", caller: stopped, internal: rpc.ErrInvalidCanonicalResult, deadline: true},
			{name: "custom-cause", caller: errors.Join(stopped, rpc.ErrInvalidResponseState)},
			{name: "custom-and-internal", caller: errors.Join(stopped, rpc.ErrInvalidResponseState), internal: rpc.ErrInvalidOutcome},
		} {
			t.Run(route+"/"+tc.name, func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					ctx, stop := context.WithCancelCause(t.Context())
					defer stop(nil)
					class := context.Canceled
					if tc.deadline {
						var cancel context.CancelFunc
						ctx, cancel = context.WithTimeoutCause(ctx, time.Second, tc.caller)
						defer cancel()
						class = context.DeadlineExceeded
					}
					const endpoint = "https://batch-cutoff.example"
					dialer := slotScriptDialer{endpoint: func(callCtx context.Context, _ string) rpc.Response {
						if !tc.deadline {
							stop(tc.caller)
						}
						<-callCtx.Done()
						cause := pool.ContextError(callCtx)
						if tc.internal != nil {
							cause = errors.Join(callCtx.Err(), tc.internal, protocol)
						}
						return rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeStarted, Cause: cause}}
					}}
					p := fixedPoolWith(t, 0, []pool.PoolOption{pool.WithDialer(dialer)}, pool.Member{Name: "only", URL: endpoint})
					rule := adjudication.Corroboration{Floor: 1}
					plan := adjudication.ReadPlan{Method: "m", Workload: adjudication.WorkloadSmall, Engine: adjudicationfixture.Local(rpc.CanonicalJSON)}
					if route == "forward" {
						rule.Mode = rpc.CorroborationForwarded
					}
					d, err := New(p, rule).ExecutePlan(ctx, rpc.Request{Method: "m"}, plan, false, receiveLimitsForTests())
					if !errors.Is(err, class) || !errors.Is(err, tc.caller) || d.Status != rpc.Unknown || len(d.Value) != 0 || len(d.Sources) != 1 || !d.Sources[0].Attempted || len(d.SourceFaults) != 0 {
						t.Fatalf("caller cause or observation lost: %+v / %v", d, err)
					}
					if len(d.CollectionFaults) != 1 || !errors.Is(d.CollectionFaults[0], class) || !errors.Is(d.CollectionFaults[0], tc.caller) || errors.Is(d.CollectionFaults[0], protocol) {
						t.Fatalf("collection is not the caller's own cutoff: %+v", d.CollectionFaults)
					}
					if tc.internal == nil {
						if d.Adjudication.Reason != rpc.ReasonUnassessed || len(d.Faults) != 1 || !errors.Is(d.Sources[0].Exchange.Cause, rpc.ErrDecisionComplete) {
							t.Fatalf("caller cause became a handoff fault: %+v", d)
						}
					} else if d.Adjudication.Reason != rpc.ReasonInternalFailure || !errors.Is(err, tc.internal) || !errors.Is(err, protocol) || len(d.Faults) != 2 || !errors.Is(d.Faults[0], tc.internal) || !errors.Is(d.Sources[0].Exchange.Cause, protocol) || errors.Is(d.CollectionFaults[0], tc.internal) {
						t.Fatalf("independent handoff fault lost or duplicated: %+v / %v", d, err)
					}
					if h := p.VotingMembers()[0].Health(); h.Successes != 0 || h.Failures != 0 || h.RequestInFlight != 0 {
						t.Fatalf("cutoff affected source health or leaked capacity: %+v", h)
					}
				})
			})
		}
	}
}

func TestInternalTransportHandoffIsNotProviderFault(t *testing.T) {
	protocol := integrityProtocolCause{code: -32000}
	var calls [3]atomic.Int32
	dialer := slotScriptDialer{}
	members := make([]pool.Member, len(calls))
	for i := range members {
		name := string(rune('a' + i))
		url := "http://" + name + ".internal-handoff.test"
		members[i] = pool.Member{Name: name, URL: url}
		index := i
		dialer[url] = func(context.Context, string) rpc.Response {
			calls[index].Add(1)
			if index == 0 {
				return rpc.Response{
					Exchange: rpc.Exchange{Progress: rpc.ExchangeCompleted, HTTPStatus: 200},
					Answer: rpc.Answer{
						Kind:     rpc.AnswerResult,
						Result:   []byte(`"0x1"`),
						RPCError: &rpc.RPCError{Code: -32000, Message: "inconsistent handoff"},
						Cause:    protocol,
					},
				}
			}
			return slotResult(`"0x1"`)
		}
	}
	p := fixedPoolWith(t, 0, []pool.PoolOption{pool.WithDialer(dialer)}, members...)
	recorder := &captureRecorder{}
	rule := adjudication.Corroboration{Mode: rpc.CorroborationMajority, Floor: 2}
	engine := adjudicationfixture.Strict(rpc.EncodeCanonicalJSON)
	plan := adjudication.ReadPlan{Method: "m", Workload: adjudication.WorkloadSmall, Engine: engine}
	decision, err := New(p, rule, WithRecorder(recorder)).ExecutePlan(context.Background(), rpc.Request{Method: "m"}, plan, false, receiveLimitsForTests())
	var protocolError rpc.ProtocolError
	if !errors.Is(err, rpc.ErrInvalidOutcome) || !errors.Is(err, rpc.ErrInvalidResponseState) || !errors.As(err, &protocolError) || protocolError.ErrorCode() != protocol.ErrorCode() {
		t.Fatalf("internal handoff lost its error chain: decision=%+v err=%v", decision, err)
	}
	if decision.Status != rpc.Unknown || decision.Adjudication.Reason != rpc.ReasonInternalFailure || decision.Value != nil || len(decision.Sources) != len(members) {
		t.Fatalf("majority concealed internal handoff: %+v", decision)
	}
	if len(decision.SourceFaults) != 0 || len(decision.CollectionFaults) != 0 || len(decision.Faults) != 1 || !errors.Is(decision.Faults[0], rpc.ErrInvalidOutcome) {
		t.Fatalf("internal handoff was attributed as a provider/collection fault: %+v", decision)
	}
	if !errors.Is(decision.Sources[0].Exchange.Cause, rpc.ErrInvalidResponseState) || !errors.Is(decision.Sources[0].Exchange.Cause, protocol) {
		t.Fatalf("source observation lost normalized internal cause: %+v", decision.Sources[0])
	}
	for i := range calls {
		if calls[i].Load() != 1 {
			t.Fatalf("source %d calls = %d, want one", i, calls[i].Load())
		}
		health := p.VotingMembers()[i].Health()
		if health.Failures != 0 || health.ConsecutiveFailures != 0 || health.RequestInFlight != 0 {
			t.Fatalf("source %d blamed for internal handoff: %+v", i, health)
		}
	}
	if len(recorder.events) != 1 || recorder.events[0].Status != "failed" || len(recorder.events[0].Attempts) != len(members) {
		t.Fatalf("round event lost internal failure: %+v", recorder.events)
	}
	for _, attempt := range recorder.events[0].Attempts {
		if attempt.Failed {
			t.Fatalf("internal adapter failure marked a provider attempt failed: %+v", recorder.events[0])
		}
	}
}
