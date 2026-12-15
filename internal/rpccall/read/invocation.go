package read

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/internal/rpccall/sourcecapture"
	"github.com/codermaybe/ethguard/internal/rpcschema/response"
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
	ctx        context.Context
	invocation adjudication.Invocation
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

	// engine is the invocation's unified parsing, evaluation, and adjudication
	// contract, validated before network work and frozen in prepare.
	engine adjudication.ReadEngine
	// seam (rpc.ErrInvalidCanonicalResult class). It terminates the round's
	// success regardless of quorum, stays out of the per-source fault tables,
	// and never blames a provider.
	internalFault error

	slots      []memberSlot
	candidates adjudication.CandidateTable
	collectErr error

	// coreResolved freezes the main adjudication success before a later
	// typed guarantee gate can add an error to an otherwise formed result.
	coreResolved bool
}

// forwarded reports the invocation's frozen corroboration mode: an explicit
// Forwarded snapshot forwards regardless of the method's declaration. Every
// phase reads this same construction rule.
func (state *invocationState) forwarded() bool {
	return state.snap.Mode == rpc.CorroborationForwarded
}

// establishedReference returns a private copy of the evidence the
// establishment formed, or nil when no establishment ran or formed anything.
// The copy is what every decision attaches, so the transferred evidence and
// the delivered decisions never share mutable slices.
func (state *invocationState) establishedReference() *rpc.ReferenceEvidence {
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
// itself, independent of the context.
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

// observe admits voting responses as they arrive. Forwarding and symmetric
// collection return a batch, which uses the same per-slot admission writer.
func (a *Aggregator) observe(state *invocationState, members []*pool.Source) {
	opts := pool.CollectOptions{
		Timeout:               a.collectTimeout,
		Sources:               members,
		DeferHealth:           true,
		ResponseLimit:         state.limits.ResponseLimit,
		IdentityResponseLimit: state.limits.IdentityResponseLimit,
	}
	if state.plan.Read != nil && state.reference != nil {
		opts.Read = func(ctx context.Context, src *pool.Source) (json.RawMessage, error) {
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
				raw, err := a.pool.CallSourceWithLimits(ctx, src, method, params, ceiling, state.limits.IdentityResponseLimit)
				if state.sourceCapture != nil {
					state.recordEvidence("dependency", method, src.Ref(), raw, evidenceError(ctx, err))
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
	forward := state.forwarded() || state.engine.SingleSource()
	if opts.Read != nil || !forward && state.plan.Corroborating() {
		a.collectVotingProcessed(state, members, opts)
	} else {
		var emissions []pool.Emission
		if forward {
			emissions, state.collectErr = a.pool.Forward(state.ctx, state.preparedMethod, state.wireParams, opts)
		} else {
			emissions, state.collectErr = a.pool.Collect(state.ctx, state.preparedMethod, state.wireParams, opts)
		}
		state.slots = slotsFromEmissions(emissions)
		state.fillUnvisited(members)
		a.admitBatch(state)
	}
	if state.sourceCapture != nil && state.collectErr != nil {
		state.recordEvidence("collect", state.preparedMethod, rpc.SourceRef{}, nil, state.collectErr.Error())
	}
}

func (state *invocationState) fillUnvisited(members []*pool.Source) {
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
				state.slots = append(state.slots, memberSlot{Emission: pool.Emission{Src: member}})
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

// recordAdmissionFault writes one per-source stage failure to the raw
// material trail and gives the source the admission-stage attribution both
// routes produce.
func (state *invocationState) recordAdmissionFault(i int, cause error) {
	if state.sourceCapture != nil {
		state.recordEvidence("admission", state.preparedMethod, state.slots[i].Src.Ref(), nil, evidenceError(state.ctx, cause))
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

func (a *Aggregator) admitBatch(state *invocationState) {
	for i := range state.slots {
		a.admitSlot(state, i)
	}
}

// sameSourceCaller binds one emission's slot to the same-source dependency
// caller both routes share: the call goes to the source that supplied the
// primary response, and the raw material is recorded on the invocation's
// capture.
func (a *Aggregator) sameSourceCaller(state *invocationState, i int, permits ...*decodePermit) rpc.AdmissionCaller {
	var permit *decodePermit
	if len(permits) > 0 {
		permit = permits[0]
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
		hadPermit := permit != nil && permit.release != nil
		if hadPermit {
			permit.releaseIfHeld()
		}
		raw, callErr := a.pool.CallSourceWithLimits(callCtx, state.slots[i].Src, method, params, state.limits.DependencyCeiling(), state.limits.IdentityResponseLimit)
		if state.sourceCapture != nil {
			state.recordEvidence("dependency", method, state.slots[i].Src.Ref(), raw, evidenceError(callCtx, callErr))
		}
		if hadPermit {
			if reacquireErr := permit.acquire(callCtx); reacquireErr != nil {
				if callErr != nil {
					return nil, callErr
				}
				return nil, reacquireErr
			}
		}
		if callErr != nil {
			return nil, callErr
		}
		return raw, nil
	}
}

// resolvePhase gives internal faults priority even when quorum is in reach.
// Collection and admission errors terminate only rounds without usable answers.
func (a *Aggregator) resolvePhase(state *invocationState, started time.Time) *earlyExit {
	sources := state.sourceFacts()
	if state.internalFault != nil {
		return a.unknownExit(state, started, sources, state.internalFault, fmt.Errorf("canonical: %w", state.internalFault))
	}
	if RoundHasUsable(sources) {
		return nil
	}
	if err := state.collectErr; err != nil {
		return a.unknownExit(state, started, sources, err, nil)
	}
	if err := FirstMalformedSource(sources); err != nil {
		return a.unknownExit(state, started, sources, fmt.Errorf("%w: %w", rpc.ErrMalformedResponse, err), nil)
	}
	if err := state.ctx.Err(); err != nil {
		return a.unknownExit(state, started, sources, err, nil)
	}
	return nil
}

// unknownExit uses one unassessed outcome for faults, events and health. A
// canonical fault belongs to the decision and must never blame a provider.
func (a *Aggregator) unknownExit(state *invocationState, started time.Time, sources []rpc.SourceSummary, resolveErr, canonicalFault error) *earlyExit {
	outcome := adjudication.UnassessedSources(sources)
	state.recordVerdicts(outcome.Verdicts)
	decision := outcome.Decision
	decision.Reference = state.establishedReference()
	decision.Participants = state.participants()
	decision.Prepared = preparedRequest(state.preparedMethod, state.preparedJSON)
	decision.Adjudication = state.frozenThreshold()
	if canonicalFault != nil || errors.Is(resolveErr, rpc.ErrInvalidCanonicalResult) || errors.Is(resolveErr, rpc.ErrInvalidOutcome) {
		decision.Adjudication.Reason = rpc.ReasonInternalFailure
	} else if state.ctx.Err() == nil && errors.Is(resolveErr, rpc.ErrMemoryBudget) {
		for _, source := range sources {
			if adjudication.SourceResourceCause(source) != nil {
				decision.Adjudication.Reason = rpc.ReasonResourceLimit
				break
			}
		}
	}
	state.attachFaults(&decision)
	if canonicalFault != nil {
		decision.Faults = append(decision.Faults, canonicalFault)
	}
	recordSlots(a.rec, started, state.preparedMethod, decision, resolveErr, state.slots)
	return &earlyExit{decision: decision, err: resolveErr}
}

func (state *invocationState) frozenThreshold() rpc.Adjudication {
	basis := state.invocation.Basis()
	return rpc.Adjudication{Basis: basis.Size(), Required: basis.Required()}
}

// resolveValue resolves the decision through the read's resolution entry —
// the plan's declared semantics and the resolver's capabilities — then
// applies the corroboration-required gate. The requirement rides the
// invocation. A read that claims agreement must resolve
// Corroborated or fail closed.
func (state *invocationState) resolveValue() (rpc.Decision, error) {
	outcome, resolveErr := state.invocation.Resolve(state.engine, state.pendingLocal, state.slotObservations())
	decision := outcome.Decision
	if errors.Is(resolveErr, rpc.ErrInvalidOutcome) {
		state.internalFault = errors.Join(state.internalFault, resolveErr)
	}
	// Resolve projects sources in input order even for unordered verdicts.
	for i, source := range decision.Sources {
		slot := &state.slots[i]
		slot.setInterpretation(source.Answer.Interpretation)
		slot.relation, slot.judged = source.Relation, true
	}
	state.coreResolved = resolveErr == nil
	if resolveErr != nil {
		return decision, resolveErr
	}
	if state.forwarded() {
		decision.Status = rpc.Forwarded
	} else if state.plan != nil && state.plan.Corroborating() && state.invocation.RequireCorroboration() && !state.pendingLocal && decision.Status != rpc.Corroborated {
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
// request, winner extensions, block pin, and the fault lists.
// The observability event names the real prepared method, like every other
// phase — nothing reads the caller's request after preparation.
func (a *Aggregator) projectPhase(state *invocationState, started time.Time, decision rpc.Decision, resolveErr error) (rpc.Decision, error) {
	// Only this stage may build extensions from the final supported samples.
	decision.Extensions = nil
	decision.Reference = state.establishedReference()
	decision.Participants = state.participants()
	decision.Prepared = preparedRequest(state.preparedMethod, state.preparedJSON)
	if state.coreResolved && response.HasResult(state.preparedMethod) {
		count := 0
		for i := range state.slots {
			slot := &state.slots[i]
			if slot.complete && slot.judged && slot.relation == rpc.VerdictSupported && slot.extensions.Source.ID != "" {
				count++
			}
		}
		if count > 0 {
			samples := make([]adjudication.ExtensionSample, count)
			next := 0
			for i := range state.slots {
				slot := &state.slots[i]
				if slot.complete && slot.judged && slot.relation == rpc.VerdictSupported && slot.extensions.Source.ID != "" {
					samples[next] = slot.extensions
					next++
				}
			}
			extensions, err := adjudication.CollectExtensions(samples)
			if err != nil {
				state.internalFault = errors.Join(state.internalFault, err)
				exit := a.unknownExit(state, started, state.sourceFacts(), fmt.Errorf("collect extensions: %w", err), nil)
				return exit.decision, exit.err
			}
			decision.Extensions = &extensions
		}
	}
	// No source sample remains attached to the invocation after delivery.
	for i := range state.slots {
		state.slots[i].extensions = adjudication.ExtensionSample{}
	}
	// The plan records its pin at rewrite time.
	decision.BlockRef = state.planPin
	state.attachFaults(&decision)
	recordSlots(a.rec, started, state.preparedMethod, decision, resolveErr, state.slots)
	return decision, resolveErr
}
