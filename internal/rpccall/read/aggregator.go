// Package read resolves raw multi-source observations using method
// policies. It does not own connections or source health.
package read

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/internal/rpccall/sourcecapture"
	"github.com/codermaybe/ethguard/internal/sources/pool"
	"github.com/codermaybe/ethguard/internal/sources/transport"
	"github.com/codermaybe/ethguard/observe"
	"github.com/codermaybe/ethguard/rpc"
)

// Aggregator is the small orchestration seam between pool and method policy.
type Aggregator struct {
	processingGate      adjudication.ProcessingGate
	pool                *pool.Pool
	rec                 observe.Recorder
	collectTimeout      time.Duration
	projectors          map[string]adjudication.ObservationProjector
	fullCoreDiagnostics bool
	// corrob is the construction-time adjudication rule, copied into each
	// invocation alongside its fixed voting membership.
	corrob adjudication.Corroboration
	// stage establishes the plan's required reference within this invocation.
	stage ReferenceStage
	// plans own each registered method's execution declaration. Unknown
	// methods use a forwarding plan in the same pipeline.
	plans map[string]adjudication.ReadPlan
}

// Option tunes an Aggregator at construction time.
type Option func(*Aggregator)

// WithProcessingGate installs the Client's one shared leaf-processing gate.
func WithProcessingGate(gate adjudication.ProcessingGate) Option {
	return func(a *Aggregator) { a.processingGate = gate }
}

// WithFullCoreDiagnostics opts into retaining raw results and flattening full
// Core diagnostics. Normal reads only retain bounded extensions. This internal
// diagnostic path waits for complete collection, is intentionally expensive,
// and has no public Client option.
func WithFullCoreDiagnostics() Option {
	return func(a *Aggregator) { a.fullCoreDiagnostics = true }
}

// WithRecorder routes one observability event per aggregate decision into r.
func WithRecorder(r observe.Recorder) Option {
	return func(a *Aggregator) {
		if r != nil {
			a.rec = r
		}
	}
}

// WithCollectTimeout bounds the pool operation used by each aggregate call.
func WithCollectTimeout(timeout time.Duration) Option {
	return func(a *Aggregator) { a.collectTimeout = timeout }
}

// WithReferenceStage installs the reference establishment seam. The stage is
// coordinator calls it for the plan's declared moving-tag requirement, so
// reference rounds share the aggregator's invocation.
func WithReferenceStage(stage ReferenceStage) Option {
	return func(a *Aggregator) {
		if stage != nil {
			a.stage = stage
		}
	}
}

// WithProjectors binds each plan's declared projector ID to its projector.
// Multiple methods may share one projector ID. Nil projectors are skipped.
func WithProjectors(projectors map[string]adjudication.ObservationProjector) Option {
	return func(a *Aggregator) {
		for key, projector := range projectors {
			if projector != nil {
				a.projectors[key] = projector
			}
		}
	}
}

func New(p *pool.Pool, corrob adjudication.Corroboration, opts ...Option) *Aggregator {
	a := &Aggregator{pool: p, corrob: corrob, rec: observe.Nop, projectors: make(map[string]adjudication.ObservationProjector), plans: make(map[string]adjudication.ReadPlan)}
	for _, opt := range opts {
		opt(a)
	}
	return a
}

// Aggregate collects one request and resolves it according to its policy.
//
// The returned error reports why no classified decision was reached.
// Failures that did not prevent a decision — a partial pool-level collection
// error or individual attempted sources failing or timing out — are attached
// to Decision.Faults instead, keeping partial fan-outs diagnosable. A terminal
// collection error with no usable emission is returned directly so the pool's
// public sentinel is not masked by a policy's empty-input error.
//
// The phases run in fixed order over one invocation (see invocation.go):
// Prepare → Observe → Finalize. A moving-tag read's establishment rounds run inside the
// same invocation — one ID, one frozen basis, no nested aggregate.
func (a *Aggregator) Aggregate(ctx context.Context, req rpc.Request) (rpc.Decision, error) {
	return a.aggregate(ctx, req, false, ReceiveLimits{})
}

// AggregateWithLimits keeps the generic read's declared guarantee while using
// the root's already-reserved request, receive and processing shape.
func (a *Aggregator) AggregateWithLimits(ctx context.Context, req rpc.Request, limits ReceiveLimits) (rpc.Decision, error) {
	return a.aggregate(ctx, req, false, limits)
}

// AggregateStrict is the typed facade's entry point. It records the
// corroboration requirement on the invocation itself — not on the request,
// not on the context — so the resolved value of a determinism-claiming read
// must be Corroborated or the call fails closed. The requirement is
// invocation-scoped: it is set when the invocation is built here and read
// once at resolution; Forwarded mode and the pending-local route keep their
// documented exemptions (see resolveValue).
func (a *Aggregator) AggregateStrict(ctx context.Context, req rpc.Request, limits ReceiveLimits) (rpc.Decision, error) {
	return a.aggregate(ctx, req, true, limits)
}

func (a *Aggregator) aggregate(ctx context.Context, req rpc.Request, requireCorroboration bool, limits ReceiveLimits) (rpc.Decision, error) {
	ctx, cancel := pool.OperationContext(ctx)
	defer cancel()
	started := time.Now()
	// Material collection rides the context's per-call collector, installed
	// by the operation entry that owns and later snapshots it. Aggregate
	// never creates a collector: one built here lives on a context that
	// never escapes the invocation, so its records would have no consumer —
	// an entry that declines collection (for example a view call without a
	// bound capture) therefore also declines recording here, and a direct
	// caller that wants material installs its own collector. Without a
	// collector no material is recorded and no business path changes.
	collector := sourcecapture.CollectorFromContext(ctx)
	if limits != (ReceiveLimits{}) && collector != limits.EvidenceCollector {
		// Reject before copying the voting basis or installing a collector on
		// an invocation. No failure material may enter an unauthorized owner.
		err := fmt.Errorf("rpc: evidence collector is not declared by this root: %w", transport.ErrBoundedReadUnsupported)
		n := a.pool.Len()
		decision := rpc.Decision{Status: rpc.Unknown, Adjudication: rpc.Adjudication{Basis: n, Required: a.corrob.Required(n)}}
		RecordRound(a.rec, started, req.Method, decision, err, nil, nil)
		return decision, err
	}
	if err := a.checkFullDiagnosticsDeclaration(limits); err != nil {
		n := a.pool.Len()
		decision := rpc.Decision{Status: rpc.Unknown, Adjudication: rpc.Adjudication{Basis: n, Required: a.corrob.Required(n)}}
		RecordRound(a.rec, started, req.Method, decision, err, nil, nil)
		return decision, err
	}
	// Freeze the construction rule and member identities before preparation
	// or any request. Health and scheduling cannot shrink this basis.
	snap := a.corrob
	members := a.pool.VotingMembers()
	// The plan is the only execution shape. A method outside the registry
	// rides the explicit forward plan: one bounded single-source attempt, the
	// first usable answer wins, and no agreement is claimed (decision 0002).
	plan, planned := a.plans[req.Method]
	if !planned {
		plan = forwardPlan(req.Method)
	}
	state := &invocationState{
		ctx:            ctx,
		processingGate: a.processingGate,
		plan:           &plan,
		snap:           snap,
		collector:      collector,
		limits:         limits,
	}
	state.invocation = beginInvocation(snap, members, collector, requireCorroboration)
	defer state.finalizeHealth()

	inputScope, inputErr := adjudication.BeginProcessing(ctx, a.processingGate)
	if inputErr != nil {
		exit := a.requestFailureExit(state, started, req, inputErr)
		return exit.decision, exit.err
	}
	var inputCheckErr error
	func() { defer inputScope.Close(); inputCheckErr = a.checkReceiveLimits(state, req) }()
	if err := inputCheckErr; err != nil {
		exit := a.requestFailureExit(state, started, req, err)
		return exit.decision, exit.err
	}
	if exit := a.planPreparePhase(state, started, req); exit != nil {
		return exit.decision, exit.err
	}
	if plan.ProjectReference != nil && state.reference != nil {
		if err := state.ctx.Err(); err != nil {
			exit := a.requestFailureExit(state, started, req, err)
			return exit.decision, exit.err
		}
		scope, gateErr := adjudication.BeginProcessing(state.ctx, a.processingGate)
		if gateErr != nil {
			exit := a.requestFailureExit(state, started, req, gateErr)
			return exit.decision, exit.err
		}
		defer scope.Close()
		ref := state.reference.Clone()
		value, err := plan.ProjectReference(ref)
		decision := rpc.Decision{Status: ref.Status, Value: value, Reference: &ref, BlockRef: ref.Hash, Sources: ref.Sources, Adjudication: ref.Adjudication, Participants: ref.Participants, Support: ref.Support, Reject: ref.Reject, Faults: ref.Faults, SourceFaults: ref.SourceFaults, CollectionFaults: ref.CollectionFaults, Prepared: preparedRequest(req.Method, state.preparedJSON)}
		if limitErr := state.limits.FieldAggregation.CheckProjectionBytes(len(value)); limitErr != nil {
			// The reference remains corroborated evidence; the top-level
			// projection formed no result and cannot retain supporter relations.
			outcome := adjudication.UnassessedSources(decision.Sources)
			decision.Sources = outcome.Decision.Sources
			if err != nil {
				decision.Faults = append(decision.Faults, err)
			}
			decision.Status, decision.Value = rpc.Unknown, nil
			decision.Support, decision.Reject = nil, nil
			decision.Adjudication = rpc.Adjudication{Basis: state.invocation.Basis().Size(), Required: state.invocation.Basis().Required(), Reason: rpc.ReasonResourceLimit}
			decision.Faults = append(decision.Faults, limitErr)
			err = limitErr
			if state.ctx.Err() != nil {
				err, decision.Adjudication.Reason = state.ctx.Err(), rpc.ReasonUnassessed
			}
		}
		scope.Close()
		RecordRound(a.rec, started, req.Method, decision, err, nil, nil)
		return decision, err
	}
	a.collectPhase(state, members)
	a.admitPhase(state)
	if exit := a.resolvePhase(state, started); exit != nil {
		return exit.decision, exit.err
	}
	decision, resolveErr := state.resolveValue()
	return a.projectPhase(state, started, decision, resolveErr)
}

// unknownDecision builds the shared shape of the two degraded early-return
// decisions — everything the invocation knows without a resolved value. Each
// caller attaches its phase-specific fault lists after it.
func unknownDecision(reference *rpc.ReferenceEvidence, participants []rpc.SourceRef, prepared *rpc.PreparedRequest) rpc.Decision {
	return rpc.Decision{
		Status:       rpc.Unknown,
		Reference:    reference,
		Participants: participants,
		Prepared:     prepared,
	}
}

// sourceFaultOf renders one field-aggregation abstention with the source
// identity, matching the resolver faults' attribution shape.
func sourceFaultOf(m adjudication.MalformedSource) error {
	id := m.Source.ID
	if id == "" {
		id = m.Source.Name
	}
	return fmt.Errorf("source %q: malformed response: %v", id, m.Err)
}

// preparedRequest snapshots the frozen request fact observed at the policy
// boundary. The bytes come from the one controlled prepare-time
// serialization (rpc.FreezeParams), so the record and the wire never carry
// two marshaler executions of the same parameter.
func preparedRequest(method string, snapshot json.RawMessage) *rpc.PreparedRequest {
	return &rpc.PreparedRequest{Method: method, Params: snapshot}
}

func collectionFaultList(collectErr error) []error {
	if collectErr == nil {
		return nil
	}
	return []error{fmt.Errorf("collect: %w", collectErr)}
}

func emissionFacts(emissions []pool.Emission) []rpc.SourceSummary {
	sources := make([]rpc.SourceSummary, len(emissions))
	for i, emission := range emissions {
		sources[i] = adjudication.SourceFacts(ObservationFromEmission(emission))
	}
	return sources
}

func hasMalformedAdmission(emissions []pool.Emission) bool {
	return hasMalformedSources(emissionFacts(emissions))
}
func firstMalformedAdmission(emissions []pool.Emission) error {
	return firstMalformedSource(emissionFacts(emissions))
}

func hasMalformedSources(sources []rpc.SourceSummary) bool {
	for _, source := range sources {
		if errors.Is(adjudication.SourceCause(source, false), rpc.ErrMalformedResponse) {
			return true
		}
	}
	return false
}
func firstMalformedSource(sources []rpc.SourceSummary) error {
	for _, source := range sources {
		if cause := adjudication.SourceCause(source, false); errors.Is(cause, rpc.ErrMalformedResponse) {
			return cause
		}
	}
	return rpc.ErrMalformedResponse
}

// sourceAttemptClassifier projects recorded judgments without policy hooks.
func sourceAttemptClassifier(verdicts []adjudication.SourceVerdict) func(rpc.SourceSummary) bool {
	index := verdictIndexByID(verdicts)
	return func(source rpc.SourceSummary) bool {
		if verdict, ok := index[source.Source.ID]; ok {
			source.Answer.Interpretation = verdict.Method
		}
		disposition := pool.DispositionFacts(source.Exchange, source.Answer, nil, nil)
		if disposition.LocalExcluded || source.Answer.Interpretation.State == rpc.InterpretationInternalFailure {
			return true
		}
		if source.Answer.Interpretation.State == rpc.InterpretationRejected {
			return false
		}
		// A protocol answer outside the method domain is still an exchange.
		if source.Answer.Kind == rpc.AnswerProtocolError && source.Exchange.Cause == nil {
			return true
		}
		return disposition.HealthDelta >= 0
	}
}

func verdictIndexByID(verdicts []adjudication.SourceVerdict) map[string]adjudication.SourceVerdict {
	index := make(map[string]adjudication.SourceVerdict, len(verdicts))
	for _, verdict := range verdicts {
		index[verdict.Source.ID] = verdict
	}
	return index
}

func hasUsableEmission(emissions []pool.Emission) bool {
	return hasUsableSources(emissionFacts(emissions))
}

func hasUsableSources(sources []rpc.SourceSummary) bool {
	for _, source := range sources {
		if pool.DispositionFacts(source.Exchange, source.Answer, nil, nil).VoteEligible {
			return true
		}
	}
	return false
}
