package read

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/codermaybe/ethguard/internal/jsonsafe"
	"math/big"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/internal/rpccall/sourcecapture"
	"github.com/codermaybe/ethguard/internal/rpcschema/response"
	"github.com/codermaybe/ethguard/internal/sources/pool"
	"github.com/codermaybe/ethguard/internal/sources/transport"
	"github.com/codermaybe/ethguard/internal/verification/testkit/adjudicationfixture"
	"github.com/codermaybe/ethguard/rpc"
)

func slotResult(raw string) rpc.Response {
	return rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeCompleted, HTTPStatus: 200}, Answer: rpc.Answer{Kind: rpc.AnswerResult, Result: json.RawMessage(raw)}}
}

func slotFixture(t *testing.T, options ...Option) (*Aggregator, *invocationState) {
	t.Helper()
	sources := namedSources(t, "a", "b", "c")
	snap := adjudication.Corroboration{Floor: 2}
	process := func(context.Context, rpc.Request, jsonsafe.Value, rpc.AdmissionCaller) (adjudication.CanonicalResult, error) {
		return adjudication.NewCanonicalResult(json.RawMessage(`{"core":1}`), nil)
	}
	engine := adjudication.NewCanonicalEngine(process, "fixture")
	plan := &adjudication.ReadPlan{Method: "eth_syncing", Engine: engine}
	a := New(nil, snap, options...)
	state := &invocationState{ctx: t.Context(), plan: plan, preparedMethod: "eth_syncing", basis: testInvocation(snap, sources)}
	for i, src := range sources {
		raw := `{"startingBlock":"0x0","currentBlock":"0x1","highestBlock":"0x2","vendor":1}`
		if i == 2 {
			raw = `{"startingBlock":"0x0","currentBlock":"0x1","highestBlock":"0x2","vendor":2}`
		}
		state.slots = append(state.slots, memberSlot{Emission: pool.Emission{Src: src, Attempted: true, Response: slotResult(raw)}})
	}
	return a, state
}

func TestMalformedCompositeSummaryKeepsInternalOwnership(t *testing.T) {
	a, state := slotFixture(t)
	protocol := integrityProtocolCause{code: -32000}
	state.slots[0].receive(pool.Emission{Src: state.slots[0].Src, Attempted: true, Summary: &pool.ResponseSummary{
		Exchange: rpc.Exchange{Progress: rpc.ExchangeCompleted, HTTPStatus: 200},
		Answer:   rpc.AnswerSummary{Kind: rpc.AnswerResult, Cause: protocol},
	}})
	a.admitBatch(state)
	exit := a.resolvePhase(state, time.Now())
	if exit == nil || !errors.Is(exit.err, rpc.ErrInvalidOutcome) || !errors.Is(exit.err, rpc.ErrInvalidResponseState) || !errors.Is(exit.err, protocol) {
		t.Fatalf("malformed composite summary lost internal chain: %+v", exit)
	}
	if exit.decision.Status != rpc.Unknown || exit.decision.Adjudication.Reason != rpc.ReasonInternalFailure || len(exit.decision.Value) != 0 {
		t.Fatalf("majority concealed malformed summary: %+v", exit.decision)
	}
	if len(exit.decision.SourceFaults) != 0 || len(exit.decision.CollectionFaults) != 0 || len(exit.decision.Faults) != 1 || !errors.Is(exit.decision.Faults[0], protocol) {
		t.Fatalf("malformed summary was not one provider-neutral fault: %+v", exit.decision)
	}
	fact := exit.decision.Sources[0]
	if fact.Answer.Interpretation.State != rpc.InterpretationInternalFailure || !errors.Is(fact.Answer.Interpretation.Cause, protocol) {
		t.Fatalf("malformed summary observation lost internal ownership: %+v", fact)
	}
}

func TestCompositeSummaryInternalFailureCannotHideBehindMajority(t *testing.T) {
	a, state := slotFixture(t)
	protocol := integrityProtocolCause{code: -32000}
	state.slots[0].receive(pool.Emission{Src: state.slots[0].Src, Attempted: true, Summary: &pool.ResponseSummary{
		Exchange: rpc.Exchange{Progress: rpc.ExchangeCompleted, HTTPStatus: 200},
		Answer:   rpc.AnswerSummary{Kind: rpc.AnswerResult, Interpretation: rpc.Interpretation{State: rpc.InterpretationInternalFailure, Cause: errors.Join(rpc.ErrInvalidOutcome, protocol)}},
	}})
	a.admitBatch(state)
	exit := a.resolvePhase(state, time.Now())
	if exit == nil || !errors.Is(exit.err, rpc.ErrInvalidOutcome) || !errors.Is(exit.err, protocol) || exit.decision.Status != rpc.Unknown || exit.decision.Adjudication.Reason != rpc.ReasonInternalFailure || exit.decision.Value != nil {
		t.Fatalf("composite summary corruption was hidden: %+v", exit)
	}
	for _, fault := range exit.decision.SourceFaults {
		if fault.Source == state.slots[0].Src.Ref() {
			t.Fatalf("internal composite failure was attributed to its provider: %+v", fault)
		}
	}
}

func TestMemberSlotBindingBeforeValidationAndExtraction(t *testing.T) {
	for _, fail := range []bool{false, true} {
		t.Run(map[bool]string{false: "bound", true: "rejected"}[fail], func(t *testing.T) {
			a, state := slotFixture(t)
			state.reference = &rpc.ReferenceEvidence{}
			binds := 0
			state.plan.Bind = func(_ context.Context, _ rpc.Request, _ *rpc.ReferenceEvidence, raw jsonsafe.Value, _ rpc.AdmissionCaller) error {
				binds++
				slot := state.slots[0]
				if slot.Response.Answer.Interpretation.State != rpc.InterpretationUnassessed || slot.extensions.Source.ID != "" || !strings.Contains(string(raw.Raw()), "vendor") {
					t.Fatal("binding ran after validation/extraction/raw release")
				}
				if fail {
					return rpc.ErrMalformedResponse
				}
				return nil
			}
			before := state.slots[0].Response.Exchange
			a.admitSlot(state, 0)
			a.admitSlot(state, 0)
			slot := state.slots[0]
			if binds != 1 || !slot.complete || slot.summary == nil || !reflect.DeepEqual(slot.Response, rpc.Response{}) || slot.sourceFacts().Exchange != before {
				t.Fatal("binding repeated or exchange facts changed")
			}
			if fail {
				if slot.Response.Answer.Result != nil || slot.processed != nil || slot.extensions.Source.ID != "" || !errors.Is(adjudication.SourceCause(slot.sourceFacts(), false), rpc.ErrMalformedResponse) {
					t.Fatalf("failed material retained: %+v", slot)
				}
			} else if slot.sourceFacts().Answer.Interpretation.State != rpc.InterpretationValidated || slot.processed == nil || slot.extensions.Source.ID == "" {
				t.Fatalf("bound slot not compact/validated: %+v", slot)
			}
		})
	}
}

func TestMemberSlotsDeliverAllWinnerVariantsAndCompactRaw(t *testing.T) {
	a, state := slotFixture(t)
	a.admitBatch(state)
	if exit := a.resolvePhase(state, time.Now()); exit != nil {
		t.Fatal(exit.err)
	}
	decision, err := state.resolveValue()
	if err != nil {
		t.Fatal(err)
	}
	decision, err = a.projectPhase(state, time.Now(), decision, err)
	if err != nil || decision.Extensions == nil || len(decision.Extensions.Fields) != 2 {
		t.Fatalf("all winner variants: %+v %v", decision, err)
	}
	supplied := 0
	for _, field := range decision.Extensions.Fields {
		if field.Path != "/vendor" {
			t.Fatalf("official member escaped: %+v", field)
		}
		supplied += len(field.Sources)
	}
	if supplied != 3 {
		t.Fatal("singleton winner field was not delivered")
	}
	for _, slot := range state.slots {
		if slot.Response.Answer.Result != nil || slot.summary == nil || slot.extensions.Source.ID != "" {
			t.Fatal("retained response/sample after delivery")
		}
	}
	if state.slots[0].processed != state.slots[1].processed {
		t.Fatal("equal core candidates not interned")
	}
}

func TestMemberSlotsExcludeFinalNormalizationFailuresFromExtensions(t *testing.T) {
	a, state := slotFixture(t)
	engine := adjudicationfixture.Strict(func(raw json.RawMessage) (json.RawMessage, error) {
		if strings.Contains(string(raw), `"vendor":2`) {
			return nil, rpc.ErrMalformedResponse
		}
		return json.RawMessage(`{"core":1}`), nil
	})
	state.plan.Engine = engine
	a.admitBatch(state)
	if state.slots[2].extensions.Source.ID != "" {
		t.Fatal("rejected slot extracted extensions")
	}
	if exit := a.resolvePhase(state, time.Now()); exit != nil {
		t.Fatal(exit.err)
	}
	decision, err := state.resolveValue()
	if err != nil {
		t.Fatal(err)
	}
	decision, err = a.projectPhase(state, time.Now(), decision, err)
	if err != nil || state.slots[2].extensions.Source.ID != "" {
		t.Fatal("method refusal retained extension samples")
	}
	if decision.Extensions == nil || len(decision.Extensions.Fields) != 1 || len(decision.Extensions.Fields[0].Sources) != 2 {
		t.Fatalf("winner extensions: %+v", decision)
	}
}

func TestMemberSlotsExcludeFinalCoreDissenterFromExtensions(t *testing.T) {
	a, state := slotFixture(t)
	state.plan.Engine = adjudication.NewCanonicalEngine(func(_ context.Context, _ rpc.Request, raw jsonsafe.Value, _ rpc.AdmissionCaller) (adjudication.CanonicalResult, error) {
		core := `{"core":1}`
		if strings.Contains(string(raw.Raw()), `"vendor":2`) {
			core = `{"core":2}`
		}
		return adjudication.NewCanonicalResult(json.RawMessage(core), nil)
	}, "fixture")
	a.admitBatch(state)
	if state.slots[2].extensions.Source.ID == "" {
		t.Fatal("dissenter fixture was not staged")
	}
	decision, err := state.resolveValue()
	if err != nil {
		t.Fatal(err)
	}
	decision, err = a.projectPhase(state, time.Now(), decision, err)
	if err != nil || len(decision.Reject) != 1 || decision.Extensions == nil || len(decision.Extensions.Fields) != 1 || string(decision.Extensions.Fields[0].Value) != "1" || len(decision.Extensions.Fields[0].Sources) != 2 {
		t.Fatalf("dissenter contributed unknown fields: %+v %v", decision, err)
	}
}

func TestMemberSlotsDeliverSelectedCoreBeforeTypedGuaranteeGate(t *testing.T) {
	for _, strict := range []bool{false, true} {
		t.Run(map[bool]string{false: "selected", true: "typed-guarantee"}[strict], func(t *testing.T) {
			a, state := slotFixture(t)
			state.requireCorroboration = strict
			state.slots = state.slots[:1]
			state.basis.Corroboration.Floor = 1
			state.basis = testInvocation(state.basis.Corroboration, []*pool.Source{state.slots[0].Src})
			a.admitBatch(state)
			decision, err := state.resolveValue()
			if strict && !errors.Is(err, rpc.ErrGuaranteeNotMet) || !strict && err != nil {
				t.Fatalf("unexpected resolution: %+v %v", decision, err)
			}
			decision, err = a.projectPhase(state, time.Now(), decision, err)
			if decision.Status != rpc.Selected || decision.Extensions == nil || len(decision.Extensions.Fields) != 1 || len(decision.Extensions.Fields[0].Sources) != 1 || strict && !errors.Is(err, rpc.ErrGuaranteeNotMet) {
				t.Fatalf("formed selected Core lost unknowns: %+v %v", decision, err)
			}
		})
	}
}

func TestForwardedMemberSlotDeliversItsOwnExtensions(t *testing.T) {
	a, state := slotFixture(t)
	state.basis.Corroboration.Mode = rpc.CorroborationForwarded
	state.slots = state.slots[:1]
	state.basis = testInvocation(state.basis.Corroboration, []*pool.Source{state.slots[0].Src})
	state.slots[0].Response = slotResult(`{"startingBlock":"0x0","currentBlock":"0x1","highestBlock":"0x2","vendor":{ "opaque": [1, 1.0] }}`)
	a.admitBatch(state)
	if state.slots[0].extensions.Source.ID == "" || !reflect.ValueOf(state.candidates).IsZero() {
		t.Fatal("Forwarded did not retain its sample independently of candidate sharing")
	}
	decision, err := state.resolveValue()
	decision, err = a.projectPhase(state, time.Now(), decision, err)
	if err != nil || decision.Status != rpc.Forwarded || decision.Adjudication.Basis != 1 || decision.Adjudication.Required != 1 || len(decision.Support) != 1 {
		t.Fatalf("Forwarded contract changed: %+v %v", decision, err)
	}
	if decision.Extensions == nil || len(decision.Extensions.Fields) != 1 {
		t.Fatalf("missing Forwarded sample: %+v", decision.Extensions)
	}
	field := decision.Extensions.Fields[0]
	if field.Path != "/vendor" || string(field.Value) != `{ "opaque": [1, 1.0] }` || !reflect.DeepEqual(field.Sources, decision.Support) {
		t.Fatalf("Forwarded source or original value lost: %+v", field)
	}
}

func TestForwardedUnregisteredMethodHasNoExtensions(t *testing.T) {
	a, state := slotFixture(t)
	state.basis.Corroboration.Mode = rpc.CorroborationForwarded
	state.preparedMethod, state.plan.Method = "custom_unregistered", "custom_unregistered"
	state.slots = state.slots[:1]
	state.basis = testInvocation(state.basis.Corroboration, []*pool.Source{state.slots[0].Src})
	a.admitBatch(state)
	decision, err := state.resolveValue()
	decision, err = a.projectPhase(state, time.Now(), decision, err)
	if err != nil || decision.Status != rpc.Forwarded || decision.Extensions != nil || state.slots[0].extensions.Source.ID != "" {
		t.Fatalf("unregistered method acquired a schema: %+v %v", decision, err)
	}
}

type extensionInjectingEngine struct {
	adjudication.ReadEngine
	injected *rpc.ExtensionSet
}

func (r extensionInjectingEngine) Judge(c *adjudication.Corroboration, pendingLocal bool, observations []adjudication.SlotObservation) (adjudication.Outcome, error) {
	outcome, err := r.ReadEngine.Judge(c, pendingLocal, observations)
	outcome.Decision.Extensions = r.injected
	return outcome, err
}

func TestResolverExtensionsCannotBypassFinalSourceQualification(t *testing.T) {
	for _, name := range []string{"success", "core-failure", "unregistered", "no-sample"} {
		t.Run(name, func(t *testing.T) {
			a, state := slotFixture(t)
			injected := &rpc.ExtensionSet{Fields: []rpc.ExtensionField{{Path: "/injected", Value: json.RawMessage(`{"forged":true}`), Sources: []rpc.SourceRef{{ID: "not-a-member"}}}}}
			if name == "unregistered" {
				state.preparedMethod, state.plan.Method = "custom_unregistered", "custom_unregistered"
			}
			if name == "core-failure" {
				state.basis.Corroboration.Floor = 3
				state.basis = testInvocation(state.basis.Corroboration, []*pool.Source{state.slots[0].Src, state.slots[1].Src, state.slots[2].Src})
				state.plan.Engine = adjudication.NewCanonicalEngine(func(_ context.Context, _ rpc.Request, raw jsonsafe.Value, _ rpc.AdmissionCaller) (adjudication.CanonicalResult, error) {
					return adjudication.NewCanonicalResult(raw.Raw(), nil)
				}, "fixture")
			}
			state.plan.Engine = extensionInjectingEngine{ReadEngine: state.plan.Engine, injected: injected}
			a.admitBatch(state)
			if name == "no-sample" {
				for i := range state.slots {
					state.slots[i].extensions = response.ExtensionSample{}
				}
			}
			decision, err := state.resolveValue()
			if decision.Extensions != injected {
				t.Fatal("fixture did not exercise resolver-supplied extensions")
			}
			if name == "core-failure" {
				if !errors.Is(err, rpc.ErrConflict) || state.coreResolved {
					t.Fatalf("fixture formed a Core: %+v %v", decision, err)
				}
			} else if err != nil {
				t.Fatal(err)
			}
			decision, err = a.projectPhase(state, time.Now(), decision, err)
			if name == "success" {
				if err != nil || decision.Extensions == nil || len(decision.Extensions.Fields) != 2 {
					t.Fatalf("real samples were not rebuilt: %+v %v", decision, err)
				}
				for _, field := range decision.Extensions.Fields {
					if field.Path != "/vendor" {
						t.Fatalf("resolver field escaped: %+v", field)
					}
				}
			} else if decision.Extensions != nil {
				t.Fatalf("resolver extensions escaped %s: %+v", name, decision.Extensions)
			}
			if len(injected.Fields) != 1 || injected.Fields[0].Path != "/injected" || string(injected.Fields[0].Value) != `{"forged":true}` {
				t.Fatal("resolver-owned value was mutated while discarding it")
			}
		})
	}
}

type slotDimensionEvaluator struct {
	adjudication.ReadEngine
	returned bool
}

func (e slotDimensionEvaluator) Evaluate(c *adjudication.Corroboration, obs []adjudication.SlotObservation) (rpc.Decision, error) {
	decision, err := e.ReadEngine.Evaluate(c, obs)
	decision.Dimensions = []rpc.DimensionEvidence{{Returned: true}, {Returned: e.returned}}
	return decision, err
}

type countingEvaluateEngine struct {
	adjudication.ReadEngine
	calls *atomic.Int32
}

func (e countingEvaluateEngine) Evaluate(c *adjudication.Corroboration, obs []adjudication.SlotObservation) (rpc.Decision, error) {
	e.calls.Add(1)
	return e.ReadEngine.Evaluate(c, obs)
}

func TestCanStopSkipsEvaluationBeforeSupportFloor(t *testing.T) {
	a, state := slotFixture(t)
	var calls atomic.Int32
	state.plan.Engine = countingEvaluateEngine{ReadEngine: state.plan.Engine, calls: &calls}
	state.slots[2] = memberSlot{Emission: pool.Emission{Src: state.slots[2].Src}}
	a.admitSlot(state, 0)
	if state.canStop() {
		t.Fatal("one completed member reached corroboration")
	}
	if got := calls.Load(); got != 0 {
		t.Fatalf("Evaluate called before support floor: %d", got)
	}
	a.admitSlot(state, 1)
	if !state.canStop() {
		t.Fatal("two matching completed members did not reach corroboration")
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("Evaluate calls after support floor = %d, want 1", got)
	}
}

func TestPureEvaluateRequiresEarlierMembersAndEveryReturnedDimension(t *testing.T) {
	a, state := slotFixture(t)
	// The first frozen member has not been accounted yet, even though later
	// members already agree. It may still become the representative.
	state.slots[0] = memberSlot{Emission: pool.Emission{Src: state.slots[0].Src}}
	a.admitSlot(state, 1)
	a.admitSlot(state, 2)
	if state.canStop() {
		t.Fatal("unaccounted earlier representative was skipped")
	}
	state.slots[0].Response.Exchange.Cause = errors.New("dial failed")
	a.admitSlot(state, 0)
	baseEngine := state.plan.Engine
	state.plan.Engine = slotDimensionEvaluator{ReadEngine: baseEngine}
	if state.canStop() {
		t.Fatal("withheld dimension allowed early completion")
	}
	state.plan.Engine = slotDimensionEvaluator{ReadEngine: baseEngine, returned: true}
	if !state.canStop() {
		t.Fatal("fixed representative and returned dimensions did not permit completion")
	}
}

// Scripted transport makes receive, cancellation and cleanup order explicit.
// It does not infer processing completion from HTTP handler completion.
type slotScriptDialer map[string]func(context.Context, string) rpc.Response

func (slotScriptDialer) SupportsBoundedReads() bool { return true }

func (d slotScriptDialer) DialContext(_ context.Context, url string) (transport.Transport, error) {
	return slotScriptTransport{call: d[url]}, nil
}

type slotScriptTransport struct {
	call func(context.Context, string) rpc.Response
}

func (tr slotScriptTransport) Call(ctx context.Context, method string, _ ...any) rpc.Response {
	return tr.call(ctx, method)
}
func (slotScriptTransport) ChainID(context.Context) (*big.Int, error) { return big.NewInt(1), nil }
func (tr slotScriptTransport) CallBounded(ctx context.Context, _ int64, method string, params ...any) rpc.Response {
	return tr.Call(ctx, method, params...)
}
func (tr slotScriptTransport) ChainIDBounded(ctx context.Context, _ int64) (*big.Int, error) {
	return tr.ChainID(ctx)
}
func (slotScriptTransport) Close() {}

func TestMajorityFreezeIgnoresLateMaterialAndJoinsCleanup(t *testing.T) {
	lateStarted := make(chan struct{})
	var joined atomic.Bool
	dialer := slotScriptDialer{}
	members := make([]pool.Member, 3)
	for i, name := range []string{"a", "b", "c"} {
		url := "http://" + name + ".test"
		members[i] = pool.Member{Name: name, URL: url}
		dialer[url] = func(ctx context.Context, method string) rpc.Response {
			if method != "eth_syncing" {
				return slotResult(`"0x1"`)
			}
			if name == "c" {
				close(lateStarted)
				<-ctx.Done()
				joined.Store(true)
				// A completed response racing the cutoff must never enter admission.
				return slotResult(`{"core":1,"vendor":99}`)
			}
			select {
			case <-lateStarted:
			case <-ctx.Done():
			}
			return slotResult(`{"startingBlock":"0x0","currentBlock":"0x1","highestBlock":"0x2","vendor":1}`)
		}
	}
	p := fixedPoolWith(t, 1, []pool.PoolOption{pool.WithDialer(dialer)}, members...)
	var processed atomic.Int32
	process := func(context.Context, rpc.Request, jsonsafe.Value, rpc.AdmissionCaller) (adjudication.CanonicalResult, error) {
		processed.Add(1)
		return adjudication.NewCanonicalResult(json.RawMessage(`{"core":1}`), json.RawMessage(`"saved"`))
	}
	plan := adjudication.ReadPlan{Method: "eth_syncing", Workload: adjudication.WorkloadSmall, Engine: adjudication.NewCanonicalEngine(process, "fixture")}
	recorder := &captureRecorder{}
	gate := newReadProcessingGate()
	a := New(p, adjudication.Corroboration{Floor: 2}, WithDecodeGate(gate), WithRecorder(recorder))
	capture := sourcecapture.New(sourcecapture.Config{BudgetBytes: 1 << 20})
	ctx, cancel := context.WithTimeout(sourcecapture.WithCapture(t.Context(), capture), 2*time.Second)
	defer cancel()
	decision, err := a.ExecutePlan(ctx, rpc.Request{Method: "eth_syncing"}, plan, false, receiveLimitsForTests())
	if err != nil || ctx.Err() != nil || !joined.Load() || processed.Load() != 2 || len(decision.Support) != 2 || decision.Representative.Name != "a" {
		t.Fatalf("freeze/cleanup: %+v %v processed=%d joined=%v", decision, err, processed.Load(), joined.Load())
	}
	if decision.Extensions == nil || len(decision.Extensions.Fields) != 1 || string(decision.Extensions.Fields[0].Value) != "1" || len(decision.Extensions.Fields[0].Sources) != 2 {
		t.Fatalf("late diagnostics changed frozen evidence: %+v", decision)
	}
	lateObserved := false
	for _, source := range decision.Sources {
		if source.Source.Name == "c" {
			lateObserved = true
			if !source.Attempted || source.Answer.Kind != rpc.AnswerUnassessed || !errors.Is(source.Exchange.Cause, rpc.ErrDecisionComplete) {
				t.Fatalf("late dispatch lost or response entered frozen facts: %+v", source)
			}
		}
	}
	if !lateObserved || len(recorder.events) != 1 || len(recorder.events[0].Attempts) != 3 {
		t.Fatalf("dispatched late source missing from evidence/event: %+v %+v", decision.Sources, recorder.events)
	}
	lateAttempts := 0
	for _, attempt := range recorder.events[0].Attempts {
		if attempt.Source == "c" {
			lateAttempts++
			if attempt.Failed {
				t.Fatalf("late attempt blamed frozen response: %+v", attempt)
			}
		}
	}
	if lateAttempts != 1 {
		t.Fatalf("late attempt recorded %d times, want exactly one", lateAttempts)
	}
	for _, raw := range capture.Snapshot().Raw {
		if raw.Stage == "response" && raw.Source.Name == "c" {
			t.Fatal("late material entered observation capture")
		}
	}
	if len(gate.permits) != 0 {
		t.Fatal("early completion retained processing")
	}
}

// Pending selects one source-local value and support; it does not name a
// cross-source representative, even though processing used canonical results.
func TestCanonicalPendingSelectsSavedFirstMember(t *testing.T) {
	hooks := &processingHooks{}
	plan := processingPlan(hooks, echoProcessor(hooks))
	plan.Pending = adjudication.PendingSpec{Mode: adjudication.PendingObserve, Pos: 0}
	a, _, _ := canonicalAggregator(t, plan, `"one"`, `"two"`, `"three"`)
	decision, err := a.ExecutePlan(t.Context(), rpc.Request{Method: "m", Params: []any{"pending"}}, plan, false, receiveLimitsForTests())
	normalize, encode, processed := hooks.snapshot()
	if err != nil || decision.Status != rpc.Selected || string(decision.Value) != `"one"` || len(decision.Support) != 1 || decision.Support[0].Name != "proc-0" || decision.Representative != (rpc.SourceRef{}) || processed != 3 || normalize != 0 || encode != 0 {
		t.Fatalf("pending replayed or corroborated local state: %+v %v work=%d/%d/%d", decision, err, processed, normalize, encode)
	}
}

// Local selection compacts each result without entering cross-source candidate
// indexing. The retained body is the processor's saved body; delivery owns a copy.
func TestForwardAndPendingKeepCandidateTableEmpty(t *testing.T) {
	for _, pending := range []bool{false, true} {
		t.Run(map[bool]string{false: "forward", true: "pending"}[pending], func(t *testing.T) {
			a, state := slotFixture(t)
			state.pendingLocal = pending
			if pending {
				state.plan.Pending = adjudication.PendingSpec{Mode: adjudication.PendingObserve, Pos: 0}
			} else {
				state.basis.Corroboration.Mode = rpc.CorroborationForwarded
				state.slots = state.slots[:1]
			}
			var results []adjudication.CanonicalResult
			state.plan.Engine = adjudication.NewCanonicalEngine(func(context.Context, rpc.Request, jsonsafe.Value, rpc.AdmissionCaller) (adjudication.CanonicalResult, error) {
				evidence, err := json.Marshal(state.slots[len(results)].Src.Name())
				if err != nil {
					t.Fatal(err)
				}
				result, err := adjudication.NewCanonicalResult(json.RawMessage(`{"core":1}`), evidence)
				if err == nil {
					results = append(results, result)
				}
				return result, err
			}, "fixture")
			for i := range state.slots {
				a.admitSlot(state, i)
				if len(results) != i+1 || !state.slots[i].complete || !reflect.ValueOf(state.candidates).IsZero() {
					t.Fatalf("local processing entered candidate table or failed: slot=%+v", state.slots[i])
				}
				if state.slots[i].processed == nil || state.slots[i].Evidence != nil {
					t.Fatal("local slot lost processed value or retained original material")
				}
				if i > 0 && state.slots[i].processed == state.slots[0].processed {
					t.Fatal("source-local results were interned across members")
				}
			}
			if state.canStop() {
				t.Fatal("local selection entered corroboration early-stop")
			}
			outcome, err := adjudication.Resolve(state.plan.Engine, &state.basis.Corroboration, state.pendingLocal, state.slotObservations())
			decision := outcome.Decision
			wantStatus := rpc.Forwarded
			wantRepresentative := state.slots[0].Src.Ref()
			if pending {
				wantStatus, wantRepresentative = rpc.Selected, rpc.SourceRef{}
			}
			if err != nil || decision.Status != wantStatus || decision.Representative != wantRepresentative || len(decision.Support) != 1 || decision.Support[0] != state.slots[0].Src.Ref() || string(decision.Provenance) != `"a"` {
				t.Fatalf("local selection changed source contract: %+v %v", decision, err)
			}
			if !reflect.ValueOf(state.candidates).IsZero() || len(results) != len(state.slots) {
				t.Fatal("resolution indexed candidates or repeated processing")
			}
			decision.Value[0], decision.Provenance[0] = '[', '['
			if string(results[0].Value()) != `{"core":1}` || string(results[0].Evidence()) != `"a"` {
				t.Fatal("mutable local delivery reached saved processing facts")
			}
		})
	}
}

// Even when multiple complete responses are queued, method processing and its
// same-source binding occupy one coordinator slot at a time.
func TestQueuedResponsesUseOneAdmissionAndBindingWriter(t *testing.T) {
	received := make(chan struct{}, 3)
	entered := make(chan struct{}, 3)
	release := make(chan struct{})
	dialer := slotScriptDialer{}
	members := make([]pool.Member, 3)
	for i, name := range []string{"a", "b", "c"} {
		url := "http://serial-" + name + ".test"
		members[i] = pool.Member{Name: name, URL: url}
		dialer[url] = func(_ context.Context, method string) rpc.Response {
			if method == "m" {
				received <- struct{}{}
			}
			return slotResult(`{"core":1}`)
		}
	}
	p := fixedPoolWith(t, 1, []pool.PoolOption{pool.WithDialer(dialer)}, members...)
	var active, maxActive, processed, bindings atomic.Int32
	process := func(ctx context.Context, _ rpc.Request, raw jsonsafe.Value, _ rpc.AdmissionCaller) (adjudication.CanonicalResult, error) {
		current := active.Add(1)
		for old := maxActive.Load(); current > old && !maxActive.CompareAndSwap(old, current); old = maxActive.Load() {
		}
		processed.Add(1)
		entered <- struct{}{}
		select {
		case <-release:
		case <-ctx.Done():
			active.Add(-1)
			return adjudication.CanonicalResult{}, ctx.Err()
		}
		// Binding completes this processing interval, so overlap includes it.
		return adjudication.NewCanonicalResult(raw.Raw(), nil)
	}
	plan := adjudication.ReadPlan{Method: "m", Workload: adjudication.WorkloadSmall, Engine: adjudication.NewCanonicalEngine(process, "serial")}
	plan.Bind = func(ctx context.Context, _ rpc.Request, _ *rpc.ReferenceEvidence, _ jsonsafe.Value, call rpc.AdmissionCaller) error {
		defer active.Add(-1)
		bindings.Add(1)
		_, err := call(ctx, "dependency", nil)
		return err
	}
	a := New(p, adjudication.Corroboration{Mode: rpc.CorroborationUnanimity, Floor: 2})
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	state := &invocationState{ctx: ctx, basis: testInvocation(a.corrob, a.pool.VotingMembers()), plan: &plan, preparedMethod: "m", reference: &rpc.ReferenceEvidence{}}
	done := make(chan struct{})
	go func() {
		a.collectVotingProcessed(state, state.initializeMemberSlots(p.VotingMembers()), pool.CollectOptions{Sources: p.VotingMembers(), DeferHealth: true})
		close(done)
	}()
	for range 3 {
		select {
		case <-received:
		case <-ctx.Done():
			t.Fatal("responses were not queued")
		}
	}
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal("processing never started")
	}
	// Give an incorrectly concurrent admission loop a chance to enter a second
	// processor while the first holds its slot. No provider delay is involved.
	select {
	case <-entered:
		cancel()
		close(release)
		<-done
		t.Fatal("multiple admission writers")
	case <-time.After(20 * time.Millisecond):
	}
	close(release)
	select {
	case <-done:
	case <-ctx.Done():
		t.Fatal("serial work did not join")
	}
	state.finalizeHealth()
	beforeHealth := probeHealthSnapshots(p)
	state.finalizeHealth()
	assertProbeHealthUnchanged(t, p, beforeHealth)
	for _, slot := range state.slots {
		if slot.summary == nil || !reflect.DeepEqual(slot.Response, rpc.Response{}) {
			t.Fatal("processed response retained complete material")
		}
	}
	if maxActive.Load() != 1 || active.Load() != 0 || processed.Load() != 3 || bindings.Load() != 3 {
		t.Fatalf("processing/binding overlapped or leaked: max=%d active=%d process=%d bind=%d", maxActive.Load(), active.Load(), processed.Load(), bindings.Load())
	}
}

func TestLocalFieldExclusionsRemainUnknownThroughProjection(t *testing.T) {
	for _, tc := range []struct {
		name    string
		stage   string
		status  int
		cause   error
		unknown bool
	}{
		{name: "receive budget", stage: "receive", status: 200, cause: rpc.ErrMemoryBudget, unknown: true},
		{name: "method cap", stage: "process", cause: errors.Join(errors.New("local_method_cap"), rpc.ErrMemoryBudget), unknown: true},
		{name: "dependency budget", stage: "bind", cause: rpc.ErrMemoryBudget, unknown: true},
		{name: "upstream status retains refusal", stage: "receive", status: 503, cause: rpc.ErrMemoryBudget},
		{name: "provider malformed", stage: "process", cause: rpc.ErrMalformedResponse},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, state := slotFixture(t)
			switch tc.stage {
			case "receive":
				state.slots[2].Response = rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeResponded, HTTPStatus: tc.status, Cause: tc.cause}}
			case "process":
				state.plan.Engine = adjudication.NewCanonicalEngine(func(_ context.Context, _ rpc.Request, raw jsonsafe.Value, _ rpc.AdmissionCaller) (adjudication.CanonicalResult, error) {
					if strings.Contains(string(raw.Raw()), `"vendor":2`) {
						return adjudication.CanonicalResult{}, tc.cause
					}
					return adjudication.NewCanonicalResult(json.RawMessage(`{"core":1}`), nil)
				}, "fixture")
			case "bind":
				state.reference = &rpc.ReferenceEvidence{}
				state.plan.Bind = func(_ context.Context, _ rpc.Request, _ *rpc.ReferenceEvidence, raw jsonsafe.Value, _ rpc.AdmissionCaller) error {
					if strings.Contains(string(raw.Raw()), `"vendor":2`) {
						return tc.cause
					}
					return nil
				}
			}
			a.admitBatch(state)
			if slot := state.slots[2]; slot.extensions.Source.ID != "" || slot.Response.Answer.Result != nil || slot.processed != nil {
				t.Fatalf("refused source retained material: %+v", slot)
			}
			facts := state.slots[2].sourceFacts()
			if got := pool.DispositionFacts(facts.Exchange, facts.Answer, nil, nil).LocalExcluded; got != tc.unknown {
				t.Fatalf("source attribution changed: %+v", facts)
			}

			if exit := a.resolvePhase(state, time.Now()); exit != nil {
				t.Fatal(exit.err)
			}
			decision, err := state.resolveValue()
			if err != nil {
				t.Fatal(err)
			}
			_, err = a.projectPhase(state, time.Now(), decision, err)
			if err != nil || state.slots[2].extensions.Source.ID != "" {
				t.Fatalf("refused source survived final delivery: %v", err)
			}

		})
	}
}
