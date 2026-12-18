package read

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/codermaybe/ethguard/internal/jsonsafe"
	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/internal/rpccall/methods"
	"github.com/codermaybe/ethguard/internal/sources/pool"
	"github.com/codermaybe/ethguard/rpc"
)

// Evaluate acknowledges coordinator admission, not merely a transport return.
// The wrapper delegates all method processing and adjudication to the registered
// eth_chainId plan; only its observation cut and work counts are recorded here.
type arrivalEngine struct {
	adjudication.ReadEngine
	evaluated chan struct{}
	processed map[string]int
	judged    int
}

func (e *arrivalEngine) Process(ctx context.Context, req rpc.Request, obs rpc.Observation, view jsonsafe.Value, call rpc.AdmissionCaller) adjudication.SlotObservation {
	e.processed[obs.Source.Name]++
	return e.ReadEngine.Process(ctx, req, obs, view, call)
}
func (e *arrivalEngine) Evaluate(rule *adjudication.Corroboration, observations []adjudication.SlotObservation) (rpc.Decision, error) {
	decision, err := e.ReadEngine.Evaluate(rule, observations)
	e.evaluated <- struct{}{}
	return decision, err
}
func (e *arrivalEngine) Judge(rule *adjudication.Corroboration, pending bool, observations []adjudication.SlotObservation) (adjudication.Outcome, error) {
	e.judged++
	return e.ReadEngine.Judge(rule, pending, observations)
}

type arrivalSource struct {
	ready      chan struct{}
	release    chan struct{}
	canceled   chan struct{}
	cleanup    chan struct{}
	response   rpc.Response
	once       sync.Once
	cancelOnce sync.Once
	active     atomic.Int32
}

type arrivalResult struct {
	decision rpc.Decision
	err      error
}

type arrivalCall struct {
	sources  [3]*arrivalSource
	engine   *arrivalEngine
	recorder *captureRecorder
	gate     *readProcessingGate
	done     chan arrivalResult
}

func startArrivalCall(t *testing.T, ctx context.Context, responses [3]rpc.Response, holdCleanup bool) *arrivalCall {
	t.Helper()
	call := &arrivalCall{recorder: &captureRecorder{}, gate: newReadProcessingGate(), done: make(chan arrivalResult, 1)}
	dialer := slotScriptDialer{}
	members := make([]pool.Member, 3)
	for i, name := range []string{"a", "b", "c"} {
		source := &arrivalSource{ready: make(chan struct{}), release: make(chan struct{}), canceled: make(chan struct{}), response: responses[i]}
		if holdCleanup && i == 2 {
			source.cleanup = make(chan struct{})
		}
		call.sources[i] = source
		url := "http://arrival-" + name + ".test"
		members[i] = pool.Member{Name: name, URL: url}
		dialer[url] = func(ctx context.Context, method string) rpc.Response {
			if method != methods.MethodChainID {
				t.Errorf("unreferenced Strict read requested %s", method)
			}
			source.active.Add(1)
			defer source.active.Add(-1)
			source.once.Do(func() { close(source.ready) })
			select {
			case <-source.release:
				return source.response.Clone()
			case <-ctx.Done():
				source.cancelOnce.Do(func() { close(source.canceled) })
				if source.cleanup != nil {
					<-source.cleanup
					// Completed bytes after the cut cannot enter the frozen vote.
					return source.response.Clone()
				}
				return rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeStarted, Cause: ctx.Err()}}
			}
		}
	}
	p := fixedPoolWith(t, 1, []pool.PoolOption{pool.WithDialer(dialer)}, members...)
	plan, err := methods.PlanFor(methods.MethodChainID)
	if err != nil {
		t.Fatal(err)
	}
	call.engine = &arrivalEngine{ReadEngine: plan.Engine, evaluated: make(chan struct{}, 4), processed: make(map[string]int)}
	plan.Engine = call.engine
	aggregator := New(p, adjudication.Corroboration{Mode: rpc.CorroborationMajority, Floor: 2}, WithCollectTimeout(time.Hour), WithDecodeGate(call.gate), WithRecorder(call.recorder))
	go func() {
		decision, err := aggregator.ExecutePlan(ctx, rpc.Request{Method: methods.MethodChainID}, plan, true, receiveLimitsForTests())
		call.done <- arrivalResult{decision, err}
	}()
	for _, source := range call.sources {
		<-source.ready
	}
	return call
}

func (c *arrivalCall) admit(t *testing.T, member int) {
	t.Helper()
	close(c.sources[member].release)
	// Evaluate is intentionally skipped while the fixed support floor is
	// unreachable; quiescence acknowledges coordinator admission instead.
	synctest.Wait()
}
func (c *arrivalCall) pending(t *testing.T, blocked ...int) {
	t.Helper()
	synctest.Wait()
	select {
	case result := <-c.done:
		t.Fatalf("round returned before its completion cut: %+v %v", result.decision, result.err)
	default:
	}
	if len(c.recorder.events) != 0 {
		t.Fatalf("intermediate observations published a round: %+v", c.recorder.events)
	}
	for _, i := range blocked {
		select {
		case <-c.sources[i].canceled:
			t.Fatalf("source %d canceled before sufficient evidence", i)
		default:
		}
	}
}
func (c *arrivalCall) result(t *testing.T, want error, processed map[string]int, judge int) rpc.Decision {
	t.Helper()
	got := <-c.done
	synctest.Wait()
	if !errors.Is(got.err, want) {
		t.Fatalf("round error=%v want %v decision=%+v", got.err, want, got.decision)
	}
	if !reflect.DeepEqual(c.engine.processed, processed) || c.engine.judged != judge {
		t.Fatalf("method work: Process=%v Judge=%d", c.engine.processed, c.engine.judged)
	}
	if len(c.recorder.events) != 1 || len(c.recorder.events[0].Attempts) != 3 {
		t.Fatalf("round completion events=%+v", c.recorder.events)
	}
	status := "failed"
	if want == nil {
		status = got.decision.Status.String()
	}
	if c.recorder.events[0].Status != status {
		t.Fatalf("event status=%s want %s", c.recorder.events[0].Status, status)
	}
	for i, source := range c.sources {
		if source.active.Load() != 0 {
			t.Fatalf("source %d work survived public completion", i)
		}
	}
	if len(c.gate.permits) != 0 {
		t.Fatal("completion retained processing permits")
	}
	if got.decision.Reference != nil {
		t.Fatal("identity read unexpectedly established a block reference")
	}
	return got.decision
}

func arrivalFailure(kind string) rpc.Response {
	switch kind {
	case "timeout":
		return rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeStarted, Cause: context.DeadlineExceeded}}
	case "protocol":
		return rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeCompleted}, Answer: rpc.ProtocolAnswer(fakeRPCError{-32602, "rejected"})}
	case "malformed":
		return slotResult(`{"duplicate":1,"duplicate":2}`)
	default:
		return rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeStarted, Cause: errors.New("source connection failed")}}
	}
}

func TestStrictMinorityFailureWaitsForWholeRound(t *testing.T) {
	for _, failure := range []string{"timeout", "protocol", "malformed"} {
		for _, ending := range []string{"agreement", "conflict", "unanswered"} {
			t.Run(failure+"/"+ending, func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					ctx, cancel := context.WithCancel(t.Context())
					defer cancel()
					last, want := slotResult(`"0x1"`), error(nil)
					process := map[string]int{"b": 1, "c": 1}
					if ending == "conflict" {
						last, want = slotResult(`"0x2"`), rpc.ErrConflict
					}
					if ending == "unanswered" {
						last, want = arrivalFailure("connection"), rpc.ErrInsufficientSupport
						delete(process, "c")
					}
					call := startArrivalCall(t, ctx, [3]rpc.Response{arrivalFailure(failure), slotResult(`"0x1"`), last}, false)
					call.admit(t, 0)
					call.pending(t, 1, 2)
					call.admit(t, 1)
					call.pending(t, 2)
					call.admit(t, 2)
					decision := call.result(t, want, process, 1)
					if decision.Adjudication.Basis != 3 || decision.Adjudication.Required != 2 || len(decision.Sources) != 3 {
						t.Fatalf("minority changed fixed membership: %+v", decision)
					}
					first := decision.Sources[0]
					switch failure {
					case "timeout":
						if !errors.Is(first.Exchange.Cause, context.DeadlineExceeded) {
							t.Fatalf("lost source timeout: %+v", first)
						}
					case "protocol":
						var protocol rpc.ProtocolError
						if first.Answer.Kind != rpc.AnswerProtocolError || !errors.As(first.Answer.Cause, &protocol) || protocol.ErrorCode() != -32602 {
							t.Fatalf("lost protocol refusal: %+v", first)
						}
					case "malformed":
						if !errors.Is(first.Answer.Interpretation.Cause, rpc.ErrMalformedResponse) {
							t.Fatalf("lost malformed admission: %+v", first)
						}
					}
					if want == nil {
						if decision.Status != rpc.Corroborated || string(decision.Value) != `"0x1"` || decision.Representative.Name != "b" || len(decision.Support) != 2 || decision.Support[0].Name != "b" || decision.Support[1].Name != "c" {
							t.Fatalf("minority overrode valid majority: %+v", decision)
						}
					} else {
						// Main adjudication failure clears Value at the read owner,
						// while retaining the admitted candidate and source facts.
						b, c := decision.Sources[1], decision.Sources[2]
						wantCandidates := []rpc.CandidateGroup{{Sources: []rpc.SourceRef{b.Source}}}
						wantReason := rpc.ReasonInsufficientSupport
						if b.Source.Name != "b" || b.Exchange.Progress != rpc.ExchangeCompleted || b.Exchange.Cause != nil || b.Answer.Kind != rpc.AnswerResult || b.Answer.Interpretation.State != rpc.InterpretationValidated || b.Relation != rpc.VerdictSupported {
							t.Fatalf("terminal lost B's admitted source facts: %+v", b)
						}
						if ending == "conflict" {
							wantReason = rpc.ReasonConflictingCandidates
							wantCandidates = append(wantCandidates, rpc.CandidateGroup{Sources: []rpc.SourceRef{c.Source}})
							if c.Source.Name != "c" || c.Exchange.Progress != rpc.ExchangeCompleted || c.Exchange.Cause != nil || c.Answer.Kind != rpc.AnswerResult || c.Answer.Interpretation.State != rpc.InterpretationValidated || c.Relation != rpc.VerdictDissented || len(decision.Reject) != 1 || decision.Reject[0] != c.Source {
								t.Fatalf("conflict lost C's distinct admitted candidate: %+v", decision)
							}
						} else if c.Source.Name != "c" || c.Answer.Kind != rpc.AnswerUnassessed || !errors.Is(c.Exchange.Cause, last.Exchange.Cause) || len(decision.Reject) != 0 {
							t.Fatalf("unanswered C became dissent or lost its failure: %+v", decision)
						}
						if decision.Status != rpc.Unknown || decision.Value != nil || decision.Representative != b.Source || len(decision.Support) != 1 || decision.Support[0] != b.Source || decision.Adjudication.Reason != wantReason || !reflect.DeepEqual(decision.Adjudication.Candidates, wantCandidates) {
							t.Fatalf("failed quorum changed the leading candidate or frozen groups: %+v", decision)
						}
					}
				})
			})
		}
	}
}

func TestStrictLaterMajorityWaitsForEarlierRepresentative(t *testing.T) {
	for _, earlier := range []string{"agrees", "fails"} {
		t.Run(earlier, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				first := slotResult(`"0x1"`)
				processed, representative := map[string]int{"a": 1, "b": 1, "c": 1}, "a"
				if earlier == "fails" {
					first = arrivalFailure("protocol")
					delete(processed, "a")
					representative = "b"
				}
				call := startArrivalCall(t, ctx, [3]rpc.Response{first, slotResult(`"0x1"`), slotResult(`"0x1"`)}, false)
				call.admit(t, 1)
				call.pending(t, 0, 2)
				call.admit(t, 2)
				call.pending(t, 0)
				call.admit(t, 0)
				decision := call.result(t, nil, processed, 1)
				if decision.Representative.Name != representative || string(decision.Value) != `"0x1"` {
					t.Fatalf("arrival order selected representative: %+v", decision)
				}
			})
		})
	}
}

func TestStrictEarlyMajorityJoinsLateSourceWithoutReopeningDecision(t *testing.T) {
	for _, cancelAfterFreeze := range []bool{false, true} {
		t.Run(fmt.Sprint(cancelAfterFreeze), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				call := startArrivalCall(t, ctx, [3]rpc.Response{slotResult(`"0x1"`), slotResult(`"0x1"`), slotResult(`"0x2"`)}, true)
				call.admit(t, 0)
				call.pending(t, 1, 2)
				call.admit(t, 1)
				<-call.sources[2].canceled
				synctest.Wait()
				select {
				case <-call.done:
					t.Fatal("result overtook canceled transport cleanup")
				default:
				}
				if len(call.recorder.events) != 0 {
					t.Fatal("completion event overtook cleanup")
				}
				if cancelAfterFreeze {
					cancel()
				}
				close(call.sources[2].cleanup)
				decision := call.result(t, nil, map[string]int{"a": 1, "b": 1}, 1)
				if string(decision.Value) != `"0x1"` || decision.Representative.Name != "a" || len(decision.Support) != 2 || len(decision.Adjudication.Candidates) != 1 || decision.Sources[2].Answer.Kind != rpc.AnswerUnassessed || !errors.Is(decision.Sources[2].Exchange.Cause, rpc.ErrDecisionComplete) {
					t.Fatalf("late result reopened frozen decision: %+v", decision)
				}
			})
		})
	}
}

func TestStrictAllSourceFailuresIgnoreArrivalOrder(t *testing.T) {
	for _, order := range [][3]int{{0, 1, 2}, {2, 1, 0}} {
		t.Run(fmt.Sprint(order), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				var responses [3]rpc.Response
				for i := range responses {
					responses[i] = rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeStarted, Cause: fmt.Errorf("member %d disconnected", i)}}
				}
				call := startArrivalCall(t, ctx, responses, false)
				for step, member := range order {
					call.admit(t, member)
					if step < 2 {
						call.pending(t, order[step+1:]...)
					}
				}
				decision := call.result(t, rpc.ErrNoValidResponse, map[string]int{}, 1)
				if decision.Value != nil || len(decision.Support) != 0 || len(decision.Sources) != 3 {
					t.Fatalf("failed round fabricated support: %+v", decision)
				}
				for i, source := range decision.Sources {
					if !errors.Is(source.Exchange.Cause, responses[i].Exchange.Cause) {
						t.Fatalf("source %d failure changed: %+v", i, source)
					}
				}
			})
		})
	}
}
