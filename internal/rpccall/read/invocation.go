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
	"github.com/codermaybe/ethguard/rpc"
)

// One invocation has three ownership stages:
//
//  1. Prepare freezes membership and request facts, including reference rounds.
//  2. Observe receives into fixed member slots, serially admits/binds/extracts,
//     then releases raw bodies. Pure evaluation may freeze the observation cut.
//  3. Finalize joins remaining I/O, resolves saved candidates once, projects
//     evidence and accounts health. Late cleanup never changes frozen votes.
//
// The phase helpers below are steps within these stages. One invocation ID and
// frozen Basis span reference and business rounds. slots is the sole retained
// member state; resolver/event views are temporary and borrow their payloads.
type invocationState struct {
	processingGate adjudication.ProcessingGate
	ctx            context.Context
	invocation     adjudication.Invocation
	// plan is the explicit execution plan of one read: the plan value owns
	// every routing decision (prepare, reference, pending, collection,
	// resolution, projection).
	plan *adjudication.ReadPlan
	// planPin is the block reference the plan's rewrite introduced, recorded
	// at prepare time for the projection phase.
	planPin string
	snap    adjudication.Corroboration
	// reference is the evidence the establishment stage transferred for this
	// invocation: non-nil whenever the stage ran and formed anything, whether
	// the establishment succeeded or failed, nil when no round formed
	// anything. The decision's reference attaches a private copy of this
	// value, so the transferred evidence and every delivered decision stay
	// independently mutable.
	reference *rpc.ReferenceEvidence
	// sourceCapture is this invocation's material capture, resolved once at
	// entry. It is nil when no evidence configuration applies; the per-source
	// stages consult it instead of re-resolving the context.
	sourceCapture *sourcecapture.Capture
	// limits is the immutable receive capability supplied by the root owner.
	// It carries no lease; the owner releases only after final delivery.
	limits ReceiveLimits

	// preparedMethod is the real method of the prepared request. Preparation
	// must preserve the requested method, and every wire call, record, and
	// event reads this frozen string — never a plan field or the caller's
	// request. The prepared request's Go parameter values stay inside
	// planPreparePhase: they serve the plan's own prepare-time queries
	// (pending shape, reference requirement) and are dead afterwards.
	preparedMethod string
	// wireParams is the frozen parameter list the business fan-out sends:
	// the one controlled serialization from prepare, so the wire and the
	// recorded prepared-request fact stay the same bytes. preparedJSON is
	// the joined array snapshot carried on Decision.Prepared.
	wireParams   []any
	preparedJSON json.RawMessage

	// admissionRequest is the shared read-only semantic JSON view of the
	// frozen params, decoded once from the array snapshot.
	admissionRequest rpc.Request

	// pendingLocal is the invocation's frozen pending-local route: a pending
	// request shape on a pending-observation read resolves as a node-local
	// observation, except in Forwarded mode, where the pending shape still
	// forwards. Computed once from the prepared request at prepare time;
	// resolution and the processor-route decision read this fact instead of
	// re-reading the prepared parameters.
	pendingLocal bool
	// freshness is the business round's frozen tip-freshness scope, computed
	// once from the prepared request at prepare time: a rewritten pin and a
	// request that never carried a moving tag are exempt. Collection reads
	// this fact instead of re-deriving it from the parameters.
	freshness pool.TipFreshnessScope

	// processorRoute is the invocation's frozen processing route: non-nil
	// when this round resolves through the plan's canonical processor. The
	// contract is validated before network work and frozen in prepare. Every later phase (admission, resolution, faults, events,
	// health) consults this value instead of re-deriving it.
	processorRoute adjudication.CanonicalProcessor
	// canonicalResolver is the processed-only resolver validated with the plan.
	canonicalResolver adjudication.CanonicalOutcomeResolver
	// callResolver consumes eth_call method facts saved in the same member slots.
	callResolver adjudication.ProcessedCallResolver
	// internalFault records an internal contract failure of the canonical
	// seam (rpc.ErrInvalidCanonicalResult class). It terminates the round's
	// success regardless of quorum, stays out of the per-source fault tables,
	// and never blames a provider.
	internalFault error

	slots      []memberSlot
	candidates adjudication.CandidateTable
	collectErr error
	admitted   bool

	// evaluation/aggregateErr/aggregateFaults carry the field-aggregation
	// outcome; the error itself is kept so every return path can attach it to
	// Faults instead of dropping it silently.
	evaluation      *adjudication.Evaluation
	aggregateErr    error
	aggregateFaults []error
	// localAggregationLimit can only be set by this invocation's full-field
	// guards. A provider's arbitrary ErrMemoryBudget wrapper is not proof.
	localAggregationLimit *adjudication.FieldAggregationLimitError
}

// resolverPolicy is the policy whose validity contract classifies answers
// and attempts on the raw contract, including the RPC-error-body opt-in.
func (state *invocationState) resolverPolicy() adjudication.Resolver {
	if state.plan == nil {
		return nil
	}
	return state.plan.Resolver
}

// requiresAgreement uses the same execution capability that selects fixed-basis
// collection and corroborated resolution.
func (state *invocationState) requiresAgreement() bool {
	return state.plan != nil && state.plan.Corroborating()
}

// pendingLocalRoute is the invocation's frozen pending-local fact: computed
// once from the prepared request at prepare time, never re-derived from the
// parameters afterwards.
func (state *invocationState) pendingLocalRoute() bool {
	return state.pendingLocal
}

// forwarded reports the invocation's frozen corroboration mode: an explicit
// Forwarded snapshot forwards regardless of the method's declaration. Every
// phase reads this same construction rule.
func (state *invocationState) forwarded() bool {
	return state.snap.Mode == rpc.CorroborationForwarded
}

// resolve runs the plan's declared resolution semantics. The canonical route
// resolves through its processed-only resolver; the raw route reads the
// invocation's frozen pending fact instead of the prepared parameters. The outcome is the resolution's
// one production fact: mandatory per-source verdicts travel with it;
// every input has a judgment, including unassessed inputs on early exits.
func (state *invocationState) resolve() (adjudication.Outcome, error) {
	if state.processorRoute != nil {
		observations, err := state.canonicalObservations()
		if err != nil {
			return adjudication.UnassessedSources(state.sourceFacts()), err
		}
		if state.pendingLocal {
			return state.plan.Canonical.ResolvePending(observations)
		}
		return state.canonicalResolver.ResolveCanonicalCorroborated(state.snap, observations)
	}
	if state.callResolver != nil {
		return state.callResolver.ResolveCall(state.snap, state.callObservations())
	}
	return resolvePlannedInvocation(state.plan, state.snap, state.pendingLocal, state.observations())
}

// establishedReference returns a private copy of the evidence the
// establishment formed, or nil when no establishment ran or formed anything.
// The copy is what every decision attaches, so the transferred evidence and
// the delivered decisions never share mutable slices.
func (state *invocationState) establishedReference() *rpc.ReferenceEvidence {
	// A canceled managed invocation has no remaining writer. Transfer its
	// already owned evidence instead of cloning material without a permit.
	if state.processingGate != nil && state.ctx.Err() != nil {
		return state.reference
	}
	if state.reference == nil {
		return nil
	}
	clone := state.reference.Clone()
	return &clone
}

// earlyExit carries one degraded phase result: a classified decision plus the
// error that explains why no resolved value was reached.
type earlyExit struct {
	decision rpc.Decision
	err      error
}

// beginInvocation freezes the read invocation: one ID, the voting basis
// captured before any request, the corroboration snapshot, and the raw-data
// capture. The typed facade's corroboration requirement rides the invocation
// itself (AggregateStrict); nothing rides the context.
func beginInvocation(snap adjudication.Corroboration, members []*pool.Source, capture *sourcecapture.Capture, requireCorroboration bool) adjudication.Invocation {
	refs := make([]rpc.SourceRef, 0, len(members))
	for _, member := range members {
		refs = append(refs, member.Ref())
	}
	opts := []adjudication.InvocationOption{adjudication.WithInvocationCapture(capture)}
	if requireCorroboration {
		opts = append(opts, adjudication.WithRequiredCorroboration())
	}
	return adjudication.NewInvocation(adjudication.NewInvocationID(), adjudication.FreezeBasis(refs, snap), opts...)
}

// collectPhase fans the prepared request out under the invocation's collection
// mode: forwarded, single-source, fixed-basis voting, or symmetric collection.
// The resolver's corroborated entry point selects fixed-basis collection;
// the tip-freshness scope is the invocation's frozen fact from prepare.
func (a *Aggregator) collectPhase(state *invocationState, members []*pool.Source) {
	opts := pool.CollectOptions{
		Timeout:               a.collectTimeout,
		Sources:               members,
		TipFreshness:          state.freshness,
		DeferHealth:           true,
		ResponseLimit:         state.limits.ResponseLimit,
		IdentityResponseLimit: state.limits.IdentityResponseLimit,
	}
	if state.plan.Read != nil && state.reference != nil {
		state.initializeMemberSlots(members)
		opts.Read = func(ctx context.Context, src *pool.Source) (json.RawMessage, error) {
			scope, gateErr := adjudication.BeginProcessing(ctx, a.processingGate)
			if gateErr != nil {
				return nil, gateErr
			}
			defer scope.Close()
			var usage *dependencyUsage
			for i, member := range members {
				if member == src {
					usage = state.slots[i].dependencyUsage
					break
				}
			}
			remaining := state.limits.MaxRetainedResponseBytes
			call := func(ctx context.Context, method string, params []any) (json.RawMessage, error) {
				if err := ctx.Err(); err != nil {
					return nil, err
				}
				if usage != nil {
					if err := usage.claim(state.limits.Request.MaxDependencies); err != nil {
						return nil, err
					}
				}
				ceiling := state.limits.DependencyCeiling()
				if state.limits.MaxRetainedResponseBytes > 0 {
					if remaining <= 0 {
						return nil, &transport.BodyLimitError{Source: transport.LocalMethodCap, Limit: 0}
					}
					if ceiling == 0 || remaining < ceiling {
						ceiling = remaining
					}
				}
				var raw json.RawMessage
				var errText string
				err := scope.Outside(func() error {
					var callErr error
					raw, callErr = a.pool.CallSourceWithLimits(ctx, src, method, params, ceiling, state.limits.IdentityResponseLimit)
					if state.sourceCapture != nil {
						errText = evidenceError(ctx, callErr)
					}
					return callErr
				})
				state.recordEvidenceInScope(scope, "dependency", method, src.Ref(), raw, errText)
				if err != nil && scope != nil {
					raw = nil
				}
				if err == nil && state.limits.MaxRetainedResponseBytes > 0 {
					if int64(len(raw)) > remaining {
						return nil, &transport.BodyLimitError{Source: transport.LocalMethodCap, Limit: remaining}
					}
					remaining -= int64(len(raw))
				}
				return raw, err
			}
			raw, err := state.plan.Read(ctx, state.admissionRequest, state.reference, call)
			if err == nil && state.limits.MaxRetainedResponseBytes > 0 && int64(len(raw)) > state.limits.MaxRetainedResponseBytes {
				return nil, &transport.BodyLimitError{Source: transport.LocalMethodCap, Limit: state.limits.MaxRetainedResponseBytes}
			}
			return raw, err
		}
	}
	switch {
	case opts.Read != nil:
		a.collectVotingProcessed(state, members, opts)
	case state.forwarded(), singleSourcePolicy(state.resolverPolicy()):
		// The frozen mode or the resolver's single-source declaration forwards.
		emissions, err := a.pool.Forward(state.ctx, state.preparedMethod, state.wireParams, opts)
		state.slots, state.collectErr = slotsFromEmissions(emissions), err
	case state.plan.Corroborating():
		// A corroborated read collects over the fixed voting basis — every
		// member occupies the denominator even when a scheduling gate
		// skipped its request (decisions 0025 and 0062).
		a.collectVotingProcessed(state, members, opts)
	default:
		emissions, err := a.pool.Collect(state.ctx, state.preparedMethod, state.wireParams, opts)
		state.slots, state.collectErr = slotsFromEmissions(emissions), err
	}
	// Forwarding may leave members unvisited; a pool closed before collection
	// may return no slots at all. Preserve the same frozen membership on every
	// route, with no attempt or communication cause invented for missing slots.
	if len(state.slots) < len(members) {
		seen := make(map[string]bool, len(state.slots))
		for _, emission := range state.slots {
			seen[emission.Src.ID()] = true
		}
		for _, member := range members {
			if !seen[member.ID()] {
				state.slots = append(state.slots, memberSlot{Emission: pool.Emission{Src: member}, fields: adjudication.FieldSample{Source: member.Ref()}})
			}
		}
	}

}

// finalizeHealth consumes the same recorded judgments as public evidence and
// events. Internal processing failures never assign provider blame.
func (state *invocationState) finalizeHealth() {
	for _, slot := range state.slots {
		cause := adjudication.SourceCause(slot.sourceFacts(), false)
		if !slot.judged && state.internalFault != nil {
			cause = state.internalFault
		}
		// Internal method failures carry their recorded cause all the way to
		// deferred accounting, including after the rejected body was released.
		slot.FinalizeHealth(cause)
	}
}

func singleSourcePolicy(policy adjudication.Resolver) bool {
	single, ok := policy.(adjudication.SingleSourceResolver)
	return ok && single.SingleSource()
}

// recordAdmissionFault writes one per-source stage failure to the raw
// material trail and gives the source the admission-stage attribution both
// routes produce.
func (state *invocationState) recordAdmissionFault(i int, cause error, scopes ...*adjudication.ProcessingScope) {
	for _, scope := range scopes {
		scope.Close()
	}
	if state.sourceCapture != nil {
		state.recordEvidence(state.ctx, "admission", state.preparedMethod, state.slots[i].Src.Ref(), nil, evidenceError(state.ctx, cause))
	}
	judgment := rpc.InterpretationRejected
	if errors.Is(cause, context.Canceled) || errors.Is(cause, context.DeadlineExceeded) {
		judgment = rpc.InterpretationUnassessed
	}
	state.slots[i].setInterpretation(rpc.Interpretation{State: judgment, Cause: fmt.Errorf("admission: %w", cause)})
}

// evidenceError distinguishes locally completed work from a caller cancellation
// in captured material. The underlying response and transport error stay intact.
func evidenceError(ctx context.Context, err error) string {
	if err == nil {
		return ""
	}
	if errors.Is(err, context.Canceled) && errors.Is(context.Cause(ctx), rpc.ErrDecisionComplete) {
		return rpc.ErrDecisionComplete.Error()
	}
	return err.Error()
}

// admitPhase rejects structurally unsafe JSON,
// and runs the invocation's frozen per-source stage. On the raw route that is
// structural check; on the canonical route it is the method's complete
// processor with a same-source caller. The stage runs before normalization and
// clustering: a malformed body cannot win a cluster, and dependent content is
// always fetched from the source that supplied the primary response. Both
// routes share the same serial admission writer and same-source caller.
func (a *Aggregator) admitPhase(state *invocationState) {
	if state.admitted {
		return
	}
	for i := range state.slots {
		a.admitSlot(state, i)
	}
	state.admitted = true
	if state.sourceCapture != nil && state.collectErr != nil {
		state.recordEvidence(state.ctx, "collect", state.preparedMethod, rpc.SourceRef{}, nil, state.collectErr.Error())
	}
}

// sameSourceCaller binds one emission's slot to the same-source dependency
// caller both routes share: the call goes to the source that supplied the
// primary response, and the raw material is recorded on the invocation's
// capture.
func (a *Aggregator) sameSourceCaller(state *invocationState, i int, scopes ...*adjudication.ProcessingScope) rpc.AdmissionCaller {
	var scope *adjudication.ProcessingScope
	if len(scopes) > 0 {
		scope = scopes[0]
	}
	if state.limits.Request != (adjudication.RequestLimits{}) && state.slots[i].dependencyUsage == nil {
		state.slots[i].dependencyUsage = &dependencyUsage{}
	}
	usage := state.slots[i].dependencyUsage
	return func(callCtx context.Context, method string, params []any) (json.RawMessage, error) {
		if err := callCtx.Err(); err != nil {
			return nil, err
		}
		if usage != nil {
			if err := usage.claim(state.limits.Request.MaxDependencies); err != nil {
				return nil, err
			}
		}
		var raw json.RawMessage
		var errText string
		callErr := scope.Outside(func() error {
			var err error
			raw, err = a.pool.CallSourceWithLimits(callCtx, state.slots[i].Src, method, params, state.limits.DependencyCeiling(), state.limits.IdentityResponseLimit)
			if state.sourceCapture != nil {
				errText = evidenceError(callCtx, err)
			}
			return err
		})
		state.recordEvidenceInScope(scope, "dependency", method, state.slots[i].Src.Ref(), raw, errText)
		if callErr != nil && scope != nil {
			raw = nil
		}
		return raw, callErr
	}
}

// resolvePhase assembles observations, aggregates fields, and adjudicates.
// A non-nil early exit reports the two degraded exits (collection failure
// with nothing usable, and every-delivered-response-malformed) plus the
// canonical route's internal-contract abort; otherwise the state carries the
// resolution outcome.
func (a *Aggregator) resolvePhase(state *invocationState, started time.Time) *earlyExit {
	scope, gateErr := adjudication.BeginProcessing(state.ctx, a.processingGate)
	if gateErr != nil {
		return a.unknownExit(state, started, gateErr)
	}
	defer scope.Close()
	// The canonical seam's internal contract fault terminates the round's
	// success before any resolution, even with quorum in reach. The decision
	// stays Unknown; the fault is named once on the decision outside the
	// per-source tables; the per-source statement comes from the invocation's
	// own records, so no raw hook re-runs to classify anyone; the other known
	// transport faults keep their attribution, and the internal fault itself
	// stays provider-neutral. The canonical fault joins the decision before
	// the observability event folds it, so the event's fault count equals the
	// returned decision's.
	if state.internalFault != nil {
		outcome := adjudication.UnassessedSources(state.sourceFacts())
		state.recordVerdicts(outcome.Verdicts)
		decision := unknownDecision(state.establishedReference(), state.participants(), preparedRequest(state.preparedMethod, state.preparedJSON))
		decision.Sources, decision.SourceFaults, decision.Faults = outcome.Decision.Sources, outcome.Decision.SourceFaults, outcome.Decision.Faults
		decision.Adjudication = rpc.Adjudication{Basis: state.invocation.Basis().Size(), Required: state.invocation.Basis().Required(), Reason: rpc.ReasonInternalFailure}
		state.attachFaults(&decision)
		decision.Faults = append(decision.Faults, fmt.Errorf("canonical: %w", state.internalFault))
		scope.Close()
		recordSlots(a.rec, started, state.preparedMethod, decision, state.internalFault, state.slots, state.verdicts())
		return &earlyExit{decision: decision, err: state.internalFault}
	}
	// Full diagnostics explicitly opt into retaining and flattening raw Core.
	// Default extension votes wait for the resolver's final method verdicts.
	if !state.forwarded() && a.fullCoreDiagnostics {
		common, err := adjudication.AggregateFieldsWithLimits(state.observations(), state.invocation.Basis().Required(), state.limits.FieldAggregation)
		if err != nil {
			state.aggregateErr = err
			if local, ok := err.(*adjudication.FieldAggregationLimitError); ok { //nolint:errorlint // Only the evaluator's directly owned limit error establishes local aggregation ownership; do not traverse source error chains.
				state.localAggregationLimit = local
				if state.ctx.Err() != nil {
					return a.unknownExit(state, started, state.ctx.Err(), scope)
				}
				return a.unknownExit(state, started, err, scope)
			}
		} else {
			state.evaluation = &common
			for _, m := range common.Malformed {
				state.aggregateFaults = append(state.aggregateFaults, fmt.Errorf("aggregate fields: %w", sourceFaultOf(m)))
			}
		}
	}
	if state.collectErr != nil && !hasUsableSources(state.sourceFacts()) {
		return a.unknownExit(state, started, state.collectErr, scope)
	}
	// Admission runs before clustering, so when every delivered response is
	// malformed there is no usable cluster from which Strict could preserve
	// the more specific malformed-response class. Keep that class visible to
	// typed callers instead of replacing it with ErrNoValidResponse.
	if state.collectErr == nil && !hasUsableSources(state.sourceFacts()) && hasMalformedSources(state.sourceFacts()) {
		admissionErr := firstMalformedSource(state.sourceFacts())
		return a.unknownExit(state, started, fmt.Errorf("%w: %v", rpc.ErrMalformedResponse, admissionErr), scope)
	}
	return nil
}

// unknownExit assembles the shared degraded-resolution exit: the Unknown
// decision carrying the invocation's reference, participants and prepared
// fact, the shared fault-table assembly, one decision event, and the early
// exit pair. One unassessed outcome serves faults, events and health.
func (a *Aggregator) unknownExit(state *invocationState, started time.Time, resolveErr error, scopes ...*adjudication.ProcessingScope) *earlyExit {
	decision := unknownDecision(state.establishedReference(), state.participants(), preparedRequest(state.preparedMethod, state.preparedJSON))
	outcome := adjudication.UnassessedSources(state.sourceFacts())
	state.recordVerdicts(outcome.Verdicts)
	decision.Sources, decision.SourceFaults, decision.Faults = outcome.Decision.Sources, outcome.Decision.SourceFaults, outcome.Decision.Faults
	decision.Adjudication = rpc.Adjudication{Basis: state.invocation.Basis().Size(), Required: state.invocation.Basis().Required()}
	if state.localAggregationLimit != nil && state.ctx.Err() == nil {
		decision.Adjudication.Reason = rpc.ReasonResourceLimit
	} else if errors.Is(resolveErr, rpc.ErrInvalidCanonicalResult) || errors.Is(resolveErr, rpc.ErrInvalidOutcome) {
		decision.Adjudication.Reason = rpc.ReasonInternalFailure
	} else if state.ctx.Err() == nil && errors.Is(resolveErr, rpc.ErrMemoryBudget) {
		for _, source := range state.sourceFacts() {
			if adjudication.SourceResourceCause(source) != nil {
				decision.Adjudication.Reason = rpc.ReasonResourceLimit
				break
			}
		}
	}
	state.attachFaults(&decision)
	for _, scope := range scopes {
		scope.Close()
	}
	recordSlots(a.rec, started, state.preparedMethod, decision, resolveErr, state.slots, state.verdicts())
	return &earlyExit{decision: decision, err: resolveErr}
}

// resolveValue resolves the decision through the read's resolution entry —
// the plan's declared semantics and the resolver's capabilities — then
// applies the corroboration-required gate. The requirement rides the
// invocation (AggregateStrict); a read that claims agreement must resolve
// Corroborated or fail closed.
func (state *invocationState) resolveValue() (rpc.Decision, error) {
	scope, gateErr := adjudication.BeginProcessing(state.ctx, state.processingGate)
	if gateErr != nil {
		outcome := adjudication.UnassessedSources(state.sourceFacts())
		outcome.Decision.Adjudication.Required = state.invocation.Basis().Required()
		return outcome.Decision, gateErr
	}
	defer scope.Close()
	outcome, resolveErr := state.resolve()
	observations := state.sourceFacts()
	var contractErr error
	if state.processorRoute == nil && state.callResolver == nil {
		contractErr = outcome.Validate(state.observations())
	} else {
		contractErr = outcome.ValidateSources(observations)
	}
	if contractErr == nil {
		members := state.invocation.Basis().Members
		if len(members) != len(observations) {
			contractErr = fmt.Errorf("resolution input differs from frozen membership: %w", rpc.ErrInvalidOutcome)
		} else {
			frozen := make(map[string]rpc.SourceRef, len(members))
			for _, member := range members {
				frozen[member.ID] = member
			}
			for _, observation := range observations {
				if member, exists := frozen[observation.Source.ID]; !exists || member != observation.Source {
					contractErr = fmt.Errorf("resolution input changed a frozen member: %w", rpc.ErrInvalidOutcome)
					break
				}
			}
		}
	}
	if contractErr != nil {
		state.internalFault = errors.Join(state.internalFault, contractErr)
		outcome = adjudication.UnassessedSources(state.sourceFacts())
		outcome.Decision.Adjudication.Reason = rpc.ReasonInternalFailure
		outcome.Decision.Adjudication.Required = state.invocation.Basis().Required()
		outcome.Decision.Faults = append(outcome.Decision.Faults, contractErr)
		resolveErr = errors.Join(contractErr, resolveErr)
	}
	outcome.ProjectSummaries(observations)
	decision := outcome.Decision
	// Required belongs to the selected resolution contract. Corroborating
	// routes consume the frozen rule; other resolver classes retain their
	// own thresholds. Validation never repairs a claimed basis or bound.
	state.recordVerdicts(outcome.Verdicts)
	if resolveErr == nil && state.forwarded() {
		decision.Status = rpc.Forwarded
	}
	requiresAgreement := state.requiresAgreement()
	// All named conditions are pure queries, so hoisting them out of the
	// short-circuit chain below cannot change behavior; the remaining checks
	// keep their original order.
	gatedByForwarded := state.forwarded()
	pendingLocal := state.pendingLocalRoute()
	if requiresAgreement && state.invocation.RequireCorroboration() && !gatedByForwarded && !pendingLocal && resolveErr == nil && decision.Status != rpc.Corroborated {
		// Fail closed without rewriting the formed Status: the invocation
		// resolved, so the decision keeps the status its resolution earned
		// (typically Selected) and the unmet requirement surfaces as the
		// call error — the exact "failed call may still carry a non-Unknown
		// Status" case the Decision contract reserves for post-resolution
		// failures. Rewriting to Unknown here would break the no-rewrite
		// rule and pair Unknown with a formed Value and Support.
		decision.Adjudication.Reason = rpc.ReasonGuaranteeNotMet
		resolveErr = fmt.Errorf("typed read requires corroboration: %w", rpc.ErrGuaranteeNotMet)
	}
	return decision, resolveErr
}

// projectPhase finishes the decision: reference, participants, prepared
// request, diagnostics, semantic projection, block pin, and the fault lists.
// The observability event names the real prepared method, like every other
// phase — nothing reads the caller's request after preparation.
func (a *Aggregator) projectPhase(state *invocationState, started time.Time, decision rpc.Decision, resolveErr error) (rpc.Decision, error) {
	scope, gateErr := adjudication.BeginProcessing(state.ctx, a.processingGate)
	if gateErr != nil {
		decision.Status, decision.Value, decision.Adjudication.Reason = rpc.Unknown, nil, rpc.ReasonUnassessed
		decision.Reference, decision.Participants, decision.Prepared = state.establishedReference(), state.participants(), preparedRequest(state.preparedMethod, state.preparedJSON)
		recordSlots(a.rec, started, state.preparedMethod, decision, gateErr, state.slots, state.verdicts())
		return decision, gateErr
	}
	defer scope.Close()
	// Errors may still carry a formed Core. Check before all projection and
	// initial delivery, including absent projectors and empty accepted fields.
	if err := state.limits.FieldAggregation.CheckProjectionBytes(len(decision.Value)); err != nil {
		state.localAggregationLimit = err.(*adjudication.FieldAggregationLimitError) //nolint:errorlint // A nonnegative projection length can only return the directly constructed local limit error from this check.
		state.aggregateErr = err
		if resolveErr != nil {
			state.aggregateFaults = append(state.aggregateFaults, resolveErr)
		}
		if state.ctx.Err() != nil {
			err = state.ctx.Err()
		}
		exit := a.unknownExit(state, started, err, scope)
		return exit.decision, exit.err
	}
	if !state.forwarded() && !a.fullCoreDiagnostics && a.extensionClassifier(state) != nil {
		samples := make([]adjudication.FieldSample, len(state.slots))
		for i := range state.slots {
			slot := &state.slots[i]
			if slot.judged && slot.complete && (slot.relation == rpc.VerdictUnusable || slot.relation == rpc.VerdictExcluded) {
				slot.fields.State, slot.fields.Fields = unobservedFieldState(slot.sourceFacts()), nil
			}
			samples[i] = slot.fields
		}
		common, err := adjudication.EvaluateExtensions(samples, state.invocation.Basis())
		if err != nil {
			state.aggregateErr = err
		} else {
			state.evaluation = &common
		}
	}
	decision.Reference = state.establishedReference()
	decision.Participants = state.participants()
	decision.Prepared = preparedRequest(state.preparedMethod, state.preparedJSON)
	if resolveErr == nil && state.evaluation != nil {
		var (
			projector adjudication.ObservationProjector
			ok        bool
		)
		// Resolve the plan's declared projector ID first, then use the
		// resolver's projection capability when no binding was found.
		// With neither, the decision has no observation extensions.
		if state.plan.ProjectorID != "" {
			projector, ok = a.projectors[state.plan.ProjectorID]
		}
		if !ok {
			projector, ok = state.plan.Resolver.(adjudication.ObservationProjector)
		}
		if ok {
			if extensions, projectionErr := projector.ProjectObservation(decision.Value, *state.evaluation); projectionErr == nil {
				decision.Extensions = &extensions
			} else {
				decision.Faults = append(decision.Faults, fmt.Errorf("projection: %w", projectionErr))
			}
		}
	}
	// The plan records its pin at rewrite time.
	decision.BlockRef = state.planPin
	state.attachFaults(&decision)
	scope.Close()
	recordSlots(a.rec, started, state.preparedMethod, decision, resolveErr, state.slots, state.verdicts())
	return decision, resolveErr
}
