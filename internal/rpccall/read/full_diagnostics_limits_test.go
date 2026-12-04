package read

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"reflect"
	"testing"
	"time"

	"github.com/codermaybe/ethguard/internal/jsonsafe"
	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/internal/rpccall/fieldprojection"
	"github.com/codermaybe/ethguard/internal/rpccall/methods"
	"github.com/codermaybe/ethguard/internal/rpccall/sourcecapture"
	"github.com/codermaybe/ethguard/internal/sources/transport"
	"github.com/codermaybe/ethguard/observe"
	"github.com/codermaybe/ethguard/rpc"
)

func fullDiagnosticsLimits() adjudication.FieldAggregationLimits {
	return adjudication.FieldAggregationLimits{MaxPathBytes: 1 << 20, MaxLeaves: 1024, MaxValueBytes: 1 << 20, MaxSourceRefs: 4096, MaxProjectionBytes: 4096}
}

func assertFullDiagnosticsLimit(t *testing.T, d rpc.Decision, err error, n, q int, kind string) {
	t.Helper()
	var local *adjudication.FieldAggregationLimitError
	if !errors.Is(err, rpc.ErrMemoryBudget) || !errors.As(err, &local) || local.Kind != kind || d.Status != rpc.Unknown || d.Value != nil || d.Adjudication.Reason != rpc.ReasonResourceLimit || d.Adjudication.Basis != n || d.Adjudication.Required != q || len(d.Support) != 0 || len(d.Reject) != 0 || d.Representative != (rpc.SourceRef{}) {
		t.Fatalf("local diagnostic refusal lost its contract: %+v/%v", d, err)
	}
	count := 0
	for _, fault := range d.Faults {
		var limit *adjudication.FieldAggregationLimitError
		if errors.As(fault, &limit) {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("local refusal appears %d times in Faults: %v", count, d.Faults)
	}
}

func TestFullDiagnosticsDeclarationBeforeBasisAndPreparation(t *testing.T) {
	for _, kind := range []string{"missing", "disabled", "partial", "projection max", "overflow", "fleet workset overflow"} {
		t.Run(kind, func(t *testing.T) {
			p, _, dialer := receiveLimitsPool(t, 2)
			plan := receiveQuantityPlan(t)
			capture := sourcecapture.NewControlledCollector(sourcecapture.Config{BudgetBytes: 4096}, true)
			ctx := sourcecapture.WithCollector(t.Context(), capture)
			limits := declaredReadLimits()
			limits.EvidenceCollector, limits.FieldAggregation = capture, fullDiagnosticsLimits()
			opts := []Option{WithPlans(map[string]adjudication.ReadPlan{plan.Method: plan})}
			if kind != "disabled" {
				opts = append(opts, WithFullCoreDiagnostics())
			}
			want := error(rpc.ErrInvalidRequest)
			switch kind {
			case "missing":
				limits.FieldAggregation, want = adjudication.FieldAggregationLimits{}, transport.ErrBoundedReadUnsupported
			case "disabled":
				want = transport.ErrBoundedReadUnsupported
			case "partial":
				limits.FieldAggregation.MaxSourceRefs = 0
			case "projection max":
				limits.FieldAggregation.MaxProjectionBytes = uint64(jsonsafe.MaxBodyBytes) + 1
			case "overflow":
				limits.FieldAggregation.MaxValueBytes = math.MaxUint64
			case "fleet workset overflow":
				limits.MaxRetainedResponseBytes = math.MaxInt64
			}
			marshalCalls := 0
			d, err := New(p, adjudication.Corroboration{Floor: 2}, opts...).AggregateStrict(ctx, rpc.Request{Method: plan.Method, Params: []any{receiveLimitsMarshaler{&marshalCalls}}}, limits)
			if !errors.Is(err, want) || d.Status != rpc.Unknown || d.Adjudication.Basis != 2 || d.Adjudication.Required != 2 || d.Prepared != nil || d.Reference != nil || len(d.Sources) != 0 || len(d.Participants) != 0 || marshalCalls != 0 || dialer.dials.Load() != 0 {
				t.Fatalf("invalid declaration crossed preflight: %+v/%v marshal=%d dials=%d", d, err, marshalCalls, dialer.dials.Load())
			}
			if material := capture.Snapshot(); material.Bytes != 0 || material.Dropped != 0 || len(material.Raw) != 0 {
				t.Fatalf("rejected declaration wrote evidence: %+v", material)
			}
		})
	}
}

func TestFullDiagnosticsLocalLimitPreservesFactsAndHealth(t *testing.T) {
	for _, kind := range []string{"leaves", "value bytes", "source refs", "projection bytes"} {
		t.Run(kind, func(t *testing.T) {
			p, peer, _ := receiveLimitsPool(t, 2)
			plan := receiveQuantityPlan(t)
			gate := newReadProcessingGate()
			capture := sourcecapture.NewControlledCollector(sourcecapture.Config{BudgetBytes: 4096}, true)
			limits := declaredReadLimits()
			limits.FieldAggregation, limits.EvidenceCollector = fullDiagnosticsLimits(), capture
			switch kind {
			case "leaves":
				limits.FieldAggregation.MaxLeaves = 1
			case "value bytes":
				limits.FieldAggregation.MaxValueBytes = 4 // encoding of "0x1" needs five
			case "source refs":
				limits.FieldAggregation.MaxSourceRefs = 1
			case "projection bytes":
				limits.FieldAggregation.MaxProjectionBytes = 4
			}
			events := 0
			recorder := processingRecorder(func(event observe.DecisionEvent) {
				events++
				select {
				case gate.permits <- struct{}{}:
					<-gate.permits
				default:
					t.Error("diagnostic failure recorder held D")
				}
				if event.Status != "failed" || event.Faults != 1 || event.Conflict || len(event.Attempts) != 2 {
					t.Errorf("event rewrote local diagnostic failure: %+v", event)
				}
				for _, attempt := range event.Attempts {
					if attempt.Failed {
						t.Errorf("local diagnostic failure blamed source: %+v", attempt)
					}
				}
			})
			a := New(p, adjudication.Corroboration{Floor: 2}, WithFullCoreDiagnostics(), WithProcessingGate(gate), WithRecorder(recorder), WithPlans(map[string]adjudication.ReadPlan{plan.Method: plan}))
			d, err := a.AggregateStrict(sourcecapture.WithCollector(t.Context(), capture), rpc.Request{Method: plan.Method}, limits)
			assertFullDiagnosticsLimit(t, d, err, 2, 2, kind)
			if d.Prepared == nil || d.Prepared.Method != plan.Method || len(d.Sources) != 2 || len(d.Participants) != 2 || len(d.SourceFaults) != 0 || len(d.CollectionFaults) != 0 || events != 1 || len(gate.permits) != 0 || len(peer.businessCaps) != 2 {
				t.Fatalf("local limit rewrote round facts: %+v events=%d calls=%v", d, events, peer.businessCaps)
			}
			for _, source := range d.Sources {
				if !source.Attempted || source.Exchange.Progress != rpc.ExchangeCompleted || source.Exchange.Cause != nil || source.Answer.Interpretation.State != rpc.InterpretationValidated || source.Answer.Interpretation.Cause != nil || source.Relation != rpc.VerdictUnassessed {
					t.Fatalf("local limit blamed source: %+v", source)
				}
			}
			for _, member := range p.VotingMembers() {
				if health := member.Health(); health.Successes != 1 || health.Failures != 0 || health.ConsecutiveFailures != 0 {
					t.Fatalf("diagnostic work changed real successful transport health: %+v", health)
				}
			}
			if material := capture.Snapshot(); len(material.Raw) != 2 || material.Dropped != 0 {
				t.Fatalf("full local failure lost received evidence: %+v", material)
			}
		})
	}
}

func TestFullDiagnosticsLocalLimitKeepsReferenceAndPrepared(t *testing.T) {
	a, state := slotFixture(t, WithFullCoreDiagnostics())
	state.limits.FieldAggregation = fullDiagnosticsLimits()
	state.limits.FieldAggregation.MaxLeaves = 1
	state.reference = &rpc.ReferenceEvidence{Hash: "reference-hash", Height: 7, Status: rpc.Corroborated}
	state.preparedJSON = json.RawMessage(`["frozen"]`)
	a.admitPhase(state)
	exit := a.resolvePhase(state, time.Now())
	if exit == nil {
		t.Fatal("full limit did not stop before business resolution")
	}
	assertFullDiagnosticsLimit(t, exit.decision, exit.err, 3, 2, "leaves")
	if exit.decision.Reference == nil || exit.decision.Reference == state.reference || exit.decision.Reference.Hash != "reference-hash" || exit.decision.Reference.Status != rpc.Corroborated || exit.decision.Prepared == nil || string(exit.decision.Prepared.Params) != `["frozen"]` || len(exit.decision.Sources) != 3 || len(exit.decision.SourceFaults) != 0 {
		t.Fatalf("full limit discarded formed facts: %+v", exit.decision)
	}
	if err := (adjudication.Outcome{Decision: exit.decision, Verdicts: state.verdicts()}).ValidateSources(state.sourceFacts()); err != nil {
		t.Fatalf("resource outcome contradicts actual source facts: %v", err)
	}
}

func TestFullDiagnosticsProjectionChecksAllDeliveryPaths(t *testing.T) {
	for _, kind := range []string{"projector", "no projector", "empty accepted", "resolution error", "exact"} {
		t.Run(kind, func(t *testing.T) {
			gate := newReadProcessingGate()
			a, state := slotFixture(t, WithFullCoreDiagnostics(), WithProcessingGate(gate))
			state.processingGate = gate
			state.limits.FieldAggregation = fullDiagnosticsLimits()
			state.reference = &rpc.ReferenceEvidence{Hash: "kept", Status: rpc.Corroborated}
			state.preparedJSON = json.RawMessage(`[1]`)
			projector := &recordingEvaluationProjector{delegate: fieldprojection.NewStandardProjector([]fieldprojection.StandardField{{Path: "/core", Required: true}})}
			a.projectors[state.plan.ProjectorID] = projector
			a.admitPhase(state)
			if exit := a.resolvePhase(state, time.Now()); exit != nil {
				t.Fatal(exit.err)
			}
			d, err := state.resolveValue()
			if err != nil {
				t.Fatal(err)
			}
			state.limits.FieldAggregation.MaxProjectionBytes = uint64(len(d.Value) - 1)
			previous := errors.New("formed result could not meet another requirement")
			switch kind {
			case "no projector":
				delete(a.projectors, state.plan.ProjectorID)
			case "empty accepted":
				state.evaluation.Accepted = nil
			case "resolution error":
				err = previous
			case "exact":
				state.limits.FieldAggregation.MaxProjectionBytes++
			}
			d, err = a.projectPhase(state, time.Now(), d, err)
			if kind == "exact" {
				if err != nil || d.Status != rpc.Corroborated || projector.calls != 1 || d.Extensions == nil || len(d.Extensions.Fields) != 1 {
					t.Fatalf("exact projection budget changed success: %+v/%v calls=%d", d, err, projector.calls)
				}
				return
			}
			assertFullDiagnosticsLimit(t, d, err, 3, 2, "projection bytes")
			if projector.calls != 0 || d.Prepared == nil || string(d.Prepared.Params) != `[1]` || d.Reference == nil || d.Reference.Hash != "kept" || len(d.SourceFaults) != 0 || len(gate.permits) != 0 {
				t.Fatalf("projection limit was checked too late or lost facts: %+v calls=%d", d, projector.calls)
			}
			if kind == "resolution error" {
				found := false
				for _, fault := range d.Faults {
					found = found || errors.Is(fault, previous)
				}
				if !found {
					t.Fatal("projection refusal dropped the earlier resolution error")
				}
			}
			if err := (adjudication.Outcome{Decision: d, Verdicts: state.verdicts()}).ValidateSources(state.sourceFacts()); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestFullDiagnosticsReferenceProjectionLimit(t *testing.T) {
	for _, exact := range []bool{false, true} {
		p, _, dialer := receiveLimitsPool(t, 2)
		members := p.VotingMembers()
		refs := []rpc.SourceRef{members[0].Ref(), members[1].Ref()}
		ref := rpc.ReferenceEvidence{Hash: "kept-reference", Height: 16, Status: rpc.Corroborated, Participants: refs, Support: refs,
			Adjudication: rpc.Adjudication{Basis: 2, Required: 2, Reason: rpc.ReasonAccepted, Candidates: []rpc.CandidateGroup{{Sources: refs}}}}
		for _, source := range refs {
			ref.Sources = append(ref.Sources, rpc.SourceSummary{Attempted: true, Source: source, Exchange: rpc.Exchange{Progress: rpc.ExchangeCompleted, HTTPStatus: 200}, Answer: rpc.AnswerSummary{Kind: rpc.AnswerResult, Interpretation: rpc.Interpretation{State: rpc.InterpretationValidated}}, Relation: rpc.VerdictSupported})
		}
		stage := &limitsReferenceStage{scriptedStage: scriptedStage{ref: ref}}
		plan, err := methods.PlanFor(methods.MethodBlockNumber)
		if err != nil {
			t.Fatal(err)
		}
		limits := declaredReadLimits()
		limits.FieldAggregation = fullDiagnosticsLimits()
		limits.FieldAggregation.MaxProjectionBytes = uint64(len(`"0x10"`))
		if !exact {
			limits.FieldAggregation.MaxProjectionBytes--
		}
		a := New(p, adjudication.Corroboration{Floor: 2}, WithFullCoreDiagnostics(), WithReferenceStage(stage), WithPlans(map[string]adjudication.ReadPlan{plan.Method: plan}))
		d, err := a.AggregateStrict(t.Context(), rpc.Request{Method: plan.Method}, limits)
		if exact {
			if err != nil || d.Status != rpc.Corroborated || string(d.Value) != `"0x10"` {
				t.Fatalf("exact reference projection failed: %+v/%v", d, err)
			}
			continue
		}
		assertFullDiagnosticsLimit(t, d, err, 2, 2, "projection bytes")
		if d.Reference == nil || d.Reference.Status != rpc.Corroborated || len(d.Reference.Support) != 2 || d.Prepared == nil || d.Prepared.Method != plan.Method || len(d.Sources) != 2 || len(d.SourceFaults) != 0 || dialer.dials.Load() != 0 {
			t.Fatalf("reference facts lost or business network performed: %+v", d)
		}
		verdicts := make([]adjudication.SourceVerdict, len(d.Sources))
		for i, source := range d.Sources {
			if source.Relation != rpc.VerdictUnassessed || source.Answer.Interpretation.State != rpc.InterpretationValidated || d.Reference.Sources[i].Relation != rpc.VerdictSupported {
				t.Fatalf("projection rewrote reference or kept top-level votes: %+v", d)
			}
			verdicts[i] = adjudication.SourceVerdict{Source: source.Source, Method: source.Answer.Interpretation, Kind: source.Relation}
		}
		if err := (adjudication.Outcome{Decision: d, Verdicts: verdicts}).ValidateSources(ref.Sources); err != nil {
			t.Fatalf("reference projection outcome inconsistent: %v", err)
		}
	}
}

func TestFullDiagnosticsDoesNotClassifyArbitraryBudgetErrors(t *testing.T) {
	a, state := slotFixture(t, WithFullCoreDiagnostics())
	a.admitPhase(state)
	state.limits.FieldAggregation = fullDiagnosticsLimits()
	err := fmt.Errorf("unrelated failure: %w", rpc.ErrMemoryBudget)
	exit := a.unknownExit(state, time.Now(), err)
	if !errors.Is(exit.err, rpc.ErrMemoryBudget) || exit.decision.Adjudication.Reason == rpc.ReasonResourceLimit || state.localAggregationLimit != nil || len(exit.decision.SourceFaults) != 0 {
		t.Fatalf("arbitrary budget error became local diagnostic evidence: %+v/%v", exit.decision, exit.err)
	}
}

func TestFullDiagnosticsCancellationKeepsPriorityOverLocalLimit(t *testing.T) {
	a, state := slotFixture(t, WithFullCoreDiagnostics())
	a.admitPhase(state)
	state.limits.FieldAggregation = fullDiagnosticsLimits()
	state.limits.FieldAggregation.MaxProjectionBytes = 1
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	state.ctx = ctx
	// With no managed gate the pure length check still runs. Once a local
	// refusal is known, a canceled invocation must retain cancellation priority.
	d, err := a.projectPhase(state, time.Now(), rpc.Decision{Value: json.RawMessage(`{"core":1}`)}, nil)
	if !errors.Is(err, context.Canceled) || errors.Is(err, rpc.ErrMemoryBudget) || d.Status != rpc.Unknown || d.Value != nil || d.Adjudication.Reason != rpc.ReasonUnassessed || d.Adjudication.Basis != 3 || d.Adjudication.Required != 2 || len(d.SourceFaults) != 0 {
		t.Fatalf("local refusal replaced cancellation: %+v/%v", d, err)
	}
	if state.localAggregationLimit == nil {
		t.Fatal("fixture did not reach the competing local limit")
	}
}

func TestFullDiagnosticsLimitedOrdinaryDecisionEquivalence(t *testing.T) {
	// Share the same fixed sources so whole evidence equality also checks IDs,
	// field ordering, all accepted/residual values and the source ordering.
	a, state := slotFixture(t, WithFullCoreDiagnostics())
	run := func(limits adjudication.FieldAggregationLimits) rpc.Decision {
		copyState := *state
		copyState.slots = append([]memberSlot(nil), state.slots...)
		copyState.limits.FieldAggregation = limits
		a.admitPhase(&copyState)
		if exit := a.resolvePhase(&copyState, time.Now()); exit != nil {
			t.Fatal(exit.err)
		}
		d, err := copyState.resolveValue()
		if err != nil {
			t.Fatal(err)
		}
		d, err = a.projectPhase(&copyState, time.Now(), d, err)
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	ordinary, limited := run(adjudication.FieldAggregationLimits{}), run(fullDiagnosticsLimits())
	if !reflect.DeepEqual(ordinary, limited) {
		t.Fatalf("sufficient full limits changed complete decision:\nordinary=%+v\nlimited=%+v", ordinary, limited)
	}
}
