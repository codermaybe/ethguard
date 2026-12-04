package read

import (
	"context"
	"encoding/json"
	"errors"
	"math/big"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/internal/rpccall/fieldprojection"
	"github.com/codermaybe/ethguard/internal/rpccall/sourcecapture"
	"github.com/codermaybe/ethguard/internal/sources/pool"
	"github.com/codermaybe/ethguard/internal/sources/transport"
	"github.com/codermaybe/ethguard/rpc"
)

func slotResult(raw string) rpc.Response {
	return rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeCompleted, HTTPStatus: 200}, Answer: rpc.Answer{Kind: rpc.AnswerResult, Result: json.RawMessage(raw)}}
}

func slotFixture(t *testing.T, options ...Option) (*Aggregator, *invocationState) {
	t.Helper()
	sources := namedSources(t, "a", "b", "c")
	snap := adjudication.Corroboration{Floor: 2}
	process := func(context.Context, rpc.Request, json.RawMessage, rpc.AdmissionCaller) (adjudication.CanonicalResult, error) {
		return adjudication.NewCanonicalResult(json.RawMessage(`{"core":1}`), nil)
	}
	plan := &adjudication.ReadPlan{Method: "m", ProjectorID: "fields", Canonical: &adjudication.CanonicalRead{Process: process, Resolver: adjudication.CanonicalStrict("fixture")}}
	projector := fieldprojection.NewStandardProjector([]fieldprojection.StandardField{{Path: "/core", Required: true}})
	opts := append([]Option{WithProjectors(map[string]adjudication.ObservationProjector{"fields": projector})}, options...)
	a := New(nil, snap, opts...)
	state := &invocationState{ctx: t.Context(), snap: snap, plan: plan, preparedMethod: "m", processorRoute: process, canonicalResolver: plan.Canonical.Resolver, invocation: beginInvocation(snap, sources, nil, false)}
	for i, src := range sources {
		raw := `{"core":1,"vendor":1}`
		if i == 2 {
			raw = `{"core":1,"vendor":2}`
		}
		state.slots = append(state.slots, memberSlot{Emission: pool.Emission{Src: src, Attempted: true, Response: slotResult(raw)}})
	}
	return a, state
}

func TestMemberSlotBindingBeforeValidationAndExtraction(t *testing.T) {
	for _, fail := range []bool{false, true} {
		t.Run(map[bool]string{false: "bound", true: "rejected"}[fail], func(t *testing.T) {
			a, state := slotFixture(t)
			state.reference = &rpc.ReferenceEvidence{}
			binds := 0
			state.plan.Bind = func(_ context.Context, _ rpc.Request, _ *rpc.ReferenceEvidence, raw json.RawMessage, _ rpc.AdmissionCaller) error {
				binds++
				slot := state.slots[0]
				if slot.Response.Answer.Interpretation.State != rpc.InterpretationUnassessed || len(slot.fields.Fields) != 0 || !strings.Contains(string(raw), "vendor") {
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
				if slot.Response.Answer.Result != nil || !slot.result.IsZero() || slot.fields.State != adjudication.FieldsExcluded || !errors.Is(adjudication.SourceCause(slot.sourceFacts(), false), rpc.ErrMalformedResponse) {
					t.Fatalf("failed material retained: %+v", slot)
				}
			} else if slot.sourceFacts().Answer.Interpretation.State != rpc.InterpretationValidated || string(slot.result.Value()) != `{"core":1}` || len(slot.fields.Fields) != 1 || slot.fields.Fields[0].Path != "/vendor" {
				t.Fatalf("bound slot not compact/validated: %+v", slot)
			}
		})
	}
}

func TestMemberSlotsDefaultBoundedAndExplicitCoreDiagnostics(t *testing.T) {
	for _, full := range []bool{false, true} {
		t.Run(map[bool]string{false: "bounded", true: "full-core-opt-in"}[full], func(t *testing.T) {
			var options []Option
			if full {
				options = append(options, WithFullCoreDiagnostics())
			}
			a, state := slotFixture(t, options...)
			a.admitPhase(state)
			if exit := a.resolvePhase(state, time.Now()); exit != nil {
				t.Fatal(exit.err)
			}
			decision, err := state.resolveValue()
			if err != nil {
				t.Fatal(err)
			}
			decision, err = a.projectPhase(state, time.Now(), decision, err)
			if err != nil || decision.Extensions == nil || len(decision.Extensions.Fields) != 1 || decision.Extensions.Fields[0].Path != "/vendor" {
				t.Fatalf("extension projection: %+v %v", decision, err)
			}
			core := false
			for _, field := range state.evaluation.Accepted {
				core = core || field.Path == "/core"
			}
			if core != full {
				t.Fatalf("Core diagnostics opt-in ignored: %+v", state.evaluation)
			}
			for _, slot := range state.slots {
				if strings.Contains(string(slot.Response.Answer.Result), "vendor") != full || (slot.summary == nil) != full {
					t.Fatal("raw retention ignored explicit diagnostic choice")
				}
			}
			if !full && state.slots[0].result != state.slots[1].result {
				t.Fatal("equal slots retained separate candidate bodies")
			}
		})
	}
}

func TestMemberSlotsExcludeFinalNormalizationFailuresFromExtensions(t *testing.T) {
	a, state := slotFixture(t)
	state.processorRoute = nil
	state.canonicalResolver = nil
	state.plan.Canonical = nil
	state.plan.Resolver = adjudication.Strict(func(raw json.RawMessage) (string, error) {
		if strings.Contains(string(raw), `"vendor":2`) {
			return "", rpc.ErrMalformedResponse
		}
		return "same", nil
	})
	a.admitPhase(state)
	if state.slots[2].fields.State != adjudication.FieldsComplete {
		t.Fatal("fixture did not first extract raw extensions")
	}
	if exit := a.resolvePhase(state, time.Now()); exit != nil {
		t.Fatal(exit.err)
	}
	decision, err := state.resolveValue()
	if err != nil {
		t.Fatal(err)
	}
	decision, err = a.projectPhase(state, time.Now(), decision, err)
	if err != nil || state.slots[2].fields.State != adjudication.FieldsExcluded || len(state.slots[2].fields.Fields) != 0 {
		t.Fatal("method refusal retained extension votes")
	}
	if decision.Extensions == nil || len(decision.Extensions.Fields) != 1 || len(decision.Extensions.Fields[0].Sources) != 2 {
		t.Fatalf("bounded votes: %+v", decision)
	}
}

func TestForwardedMemberSlotDoesNotExtractExtensions(t *testing.T) {
	a, state := slotFixture(t)
	state.snap.Mode = rpc.CorroborationForwarded
	a.admitPhase(state)
	for _, slot := range state.slots {
		if len(slot.fields.Fields) != 0 || slot.fields.State != adjudication.FieldsExcluded {
			t.Fatal("forward path extracted extensions")
		}
	}
}

type slotDimensionEvaluator struct {
	adjudication.CanonicalOutcomeResolver
	returned bool
}

func (e slotDimensionEvaluator) EvaluateCanonical(c adjudication.Corroboration, obs []adjudication.CanonicalObservation) (rpc.Decision, error) {
	d, err := e.CanonicalOutcomeResolver.(adjudication.CanonicalEvaluator).EvaluateCanonical(c, obs)
	d.Dimensions = []rpc.DimensionEvidence{{Returned: true}, {Returned: e.returned}}
	return d, err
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
	state.canonicalResolver = slotDimensionEvaluator{CanonicalOutcomeResolver: state.plan.Canonical.Resolver}
	if state.canStop() {
		t.Fatal("withheld dimension allowed early completion")
	}
	state.canonicalResolver = slotDimensionEvaluator{CanonicalOutcomeResolver: state.plan.Canonical.Resolver, returned: true}
	if !state.canStop() {
		t.Fatal("fixed representative and returned dimensions did not permit completion")
	}
}

// Scripted transport makes receive, cancellation and cleanup order explicit.
// It does not infer processing completion from HTTP handler completion.
type slotScriptDialer map[string]func(context.Context, string) rpc.Response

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
func (slotScriptTransport) Close()                                    {}

func TestMajorityFreezeIgnoresLateMaterialAndJoinsCleanup(t *testing.T) {
	lateStarted := make(chan struct{})
	var joined atomic.Bool
	dialer := slotScriptDialer{}
	members := make([]pool.Member, 3)
	for i, name := range []string{"a", "b", "c"} {
		url := "http://" + name + ".test"
		members[i] = pool.Member{Name: name, URL: url}
		dialer[url] = func(ctx context.Context, method string) rpc.Response {
			if method != "m" {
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
			return slotResult(`{"core":1,"vendor":1}`)
		}
	}
	p := fixedPoolWith(t, 1, []pool.PoolOption{pool.WithDialer(dialer)}, members...)
	var processed atomic.Int32
	process := func(context.Context, rpc.Request, json.RawMessage, rpc.AdmissionCaller) (adjudication.CanonicalResult, error) {
		processed.Add(1)
		return adjudication.NewCanonicalResult(json.RawMessage(`{"core":1}`), json.RawMessage(`"saved"`))
	}
	plan := adjudication.ReadPlan{Method: "m", ProjectorID: "fields", Canonical: &adjudication.CanonicalRead{Process: process, Resolver: adjudication.CanonicalStrict("fixture")}}
	projector := fieldprojection.NewStandardProjector([]fieldprojection.StandardField{{Path: "/core"}})
	recorder := &captureRecorder{}
	gate := newReadProcessingGate()
	a := New(p, adjudication.Corroboration{Floor: 2}, WithProcessingGate(gate), WithPlans(map[string]adjudication.ReadPlan{"m": plan}), WithProjectors(map[string]adjudication.ObservationProjector{"fields": projector}), WithRecorder(recorder))
	capture := sourcecapture.NewControlledCollector(sourcecapture.Config{BudgetBytes: 1 << 20}, true)
	ctx, cancel := context.WithTimeout(sourcecapture.WithCollector(t.Context(), capture), 2*time.Second)
	defer cancel()
	decision, err := a.Aggregate(ctx, rpc.Request{Method: "m"})
	if err != nil || ctx.Err() != nil || !joined.Load() || processed.Load() != 2 || len(decision.Support) != 2 || decision.Representative.Name != "a" {
		t.Fatalf("freeze/cleanup: %+v %v processed=%d joined=%v", decision, err, processed.Load(), joined.Load())
	}
	if decision.Diagnostics == nil || !decision.Diagnostics.Incomplete || decision.Extensions == nil || len(decision.Extensions.Fields) != 1 || string(decision.Extensions.Fields[0].Value) != "1" || len(decision.Extensions.Fields[0].Sources) != 2 {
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
	a, _ := canonicalAggregator(t, plan, `"one"`, `"two"`, `"three"`)
	decision, err := a.Aggregate(t.Context(), rpc.Request{Method: "m", Params: []any{"pending"}})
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
				state.snap.Mode = rpc.CorroborationForwarded
				state.slots = state.slots[:1]
			}
			var results []adjudication.CanonicalResult
			state.processorRoute = func(context.Context, rpc.Request, json.RawMessage, rpc.AdmissionCaller) (adjudication.CanonicalResult, error) {
				evidence, err := json.Marshal(state.slots[len(results)].Src.Name())
				if err != nil {
					t.Fatal(err)
				}
				result, err := adjudication.NewCanonicalResult(json.RawMessage(`{"core":1}`), evidence)
				if err == nil {
					results = append(results, result)
				}
				return result, err
			}
			for i := range state.slots {
				original := ObservationFromEmission(state.slots[i].Emission)
				a.admitSlot(state, i)
				if len(results) != i+1 || !state.slots[i].complete || !reflect.ValueOf(state.candidates).IsZero() {
					t.Fatalf("local processing entered candidate table or failed: slot=%+v", state.slots[i])
				}
				compact, err := adjudication.NewCanonicalObservation(original, results[i])
				if err != nil {
					t.Fatal(err)
				}
				body := state.slots[i].result.Value()
				if string(body) != `{"core":1}` || state.slots[i].result != compact.Result() || state.slots[i].Evidence != nil {
					t.Fatal("local slot cloned the saved body or retained original material")
				}
				if i > 0 && state.slots[i].result == state.slots[0].result {
					t.Fatal("source-local results were interned across members")
				}
			}
			if state.canStop() {
				t.Fatal("local selection entered corroboration early-stop")
			}
			outcome, err := state.resolve()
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
	process := func(ctx context.Context, _ rpc.Request, raw json.RawMessage, _ rpc.AdmissionCaller) (adjudication.CanonicalResult, error) {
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
		return adjudication.NewCanonicalResult(raw, nil)
	}
	plan := adjudication.ReadPlan{Method: "m", Canonical: &adjudication.CanonicalRead{Process: process, Resolver: adjudication.CanonicalStrict("serial")}}
	plan.Bind = func(ctx context.Context, _ rpc.Request, _ *rpc.ReferenceEvidence, _ json.RawMessage, call rpc.AdmissionCaller) error {
		defer active.Add(-1)
		bindings.Add(1)
		_, err := call(ctx, "dependency", nil)
		return err
	}
	a := New(p, adjudication.Corroboration{Mode: rpc.CorroborationUnanimity, Floor: 2})
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	state := &invocationState{ctx: ctx, snap: a.corrob, plan: &plan, preparedMethod: "m", reference: &rpc.ReferenceEvidence{}, processorRoute: process, canonicalResolver: plan.Canonical.Resolver}
	done := make(chan struct{})
	go func() {
		a.collectVotingProcessed(state, p.VotingMembers(), pool.CollectOptions{Sources: p.VotingMembers(), DeferHealth: true})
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
				process := state.processorRoute
				state.processorRoute = func(ctx context.Context, req rpc.Request, raw json.RawMessage, caller rpc.AdmissionCaller) (adjudication.CanonicalResult, error) {
					if strings.Contains(string(raw), `"vendor":2`) {
						return adjudication.CanonicalResult{}, tc.cause
					}
					return process(ctx, req, raw, caller)
				}
			case "bind":
				state.reference = &rpc.ReferenceEvidence{}
				state.plan.Bind = func(_ context.Context, _ rpc.Request, _ *rpc.ReferenceEvidence, raw json.RawMessage, _ rpc.AdmissionCaller) error {
					if strings.Contains(string(raw), `"vendor":2`) {
						return tc.cause
					}
					return nil
				}
			}
			a.admitPhase(state)
			want := adjudication.FieldsExcluded
			if tc.unknown {
				want = adjudication.FieldsUnknown
			}
			if slot := state.slots[2]; slot.fields.State != want || len(slot.fields.Fields) != 0 || slot.Response.Answer.Result != nil || !slot.result.IsZero() {
				t.Fatalf("admission field state/material: %+v", slot)
			}
			if exit := a.resolvePhase(state, time.Now()); exit != nil {
				t.Fatal(exit.err)
			}
			decision, err := state.resolveValue()
			if err != nil {
				t.Fatal(err)
			}
			_, err = a.projectPhase(state, time.Now(), decision, err)
			if err != nil || state.slots[2].fields.State != want || state.evaluation == nil || state.evaluation.Diagnostics.Incomplete != tc.unknown {
				t.Fatalf("final projection lost local unknown: state=%v evaluation=%+v err=%v", state.slots[2].fields.State, state.evaluation, err)
			}
		})
	}
}

func TestRawResolverRetainsCompleteResponse(t *testing.T) {
	a, state := slotFixture(t)
	state.processorRoute, state.canonicalResolver, state.plan.Canonical = nil, nil, nil
	state.plan.Resolver = adjudication.Strict(rpc.CanonicalJSON)
	a.admitPhase(state)
	for _, slot := range state.slots {
		if slot.summary != nil || slot.Response.Validate() != nil || !strings.Contains(string(slot.Response.Answer.Result), "vendor") {
			t.Fatalf("raw resolver lost complete material: %+v", slot)
		}
	}
}
