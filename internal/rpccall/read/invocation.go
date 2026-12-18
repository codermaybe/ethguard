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

// invocationState holds the frozen facts and per-member state for one read.
// Prepare captures membership and request facts, Observe collects and admits
// responses, and Finalize resolves the result and updates health. Slots are
// the sole retained per-member state; resolver and event views borrow their
// payloads.
type invocationState struct {
	ctx                  context.Context
	basis                adjudication.Basis
	requireCorroboration bool
	// plan supplies the policy for preparation, reference, collection,
	// resolution and projection.
	plan *adjudication.ReadPlan
	// planPin is the block reference the plan's rewrite introduced, recorded
	// at prepare time for the projection phase.
	planPin string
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
	return state.basis.Corroboration.Mode == rpc.CorroborationForwarded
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

func FreezeBasis(members []*pool.Source, rule adjudication.Corroboration) adjudication.Basis {
	refs := make([]rpc.SourceRef, 0, len(members))
	for _, member := range members {
		refs = append(refs, member.Ref())
	}
	return adjudication.FreezeBasis(refs, rule)
}

// observe admits voting responses as they arrive. Forwarding and symmetric
// collection return a batch, which uses the same per-slot admission writer.
func (a *Aggregator) observe(state *invocationState, members []*pool.Source) {
	indices := state.initializeMemberSlots(members)
	opts := pool.CollectOptions{
		Timeout:               a.collectTimeout,
		Sources:               members,
		DeferHealth:           true,
		ResponseLimit:         state.limits.ResponseLimit,
		IdentityResponseLimit: state.limits.IdentityResponseLimit,
	}
	if state.plan.Read != nil && state.reference != nil {
		opts.Read = func(ctx context.Context, src *pool.Source) pool.Emission {
			slot := &state.slots[indices[src.ID()]]
			remaining := state.limits.MaxRetainedResponseBytes
			var facts pool.ResponseSummary
			// Local refusals belong to this receive boundary, not the last
			// dependency's transport. Keep any actual answer already observed.
			localFailure := func(err error) {
				if facts.Answer.Kind == rpc.AnswerResult || facts.Answer.Kind == rpc.AnswerProtocolError {
					facts.Answer.Interpretation = rpc.Interpretation{Cause: err}
				} else {
					facts.Exchange.Cause = err
				}
			}
			call := func(ctx context.Context, method string, params []any) (json.RawMessage, error) {
				if err := slot.dependencyUsage.claim(ctx, state.limits.Request); err != nil {
					localFailure(err)
					return nil, err
				}
				ceiling := state.limits.DependencyCeiling()
				if state.limits.MaxRetainedResponseBytes > 0 {
					if remaining <= 0 {
						err := &transport.BodyLimitError{Source: transport.LocalMethodCap, Limit: 0}
						localFailure(err)
						return nil, err
					}
					if ceiling == 0 || remaining < ceiling {
						ceiling = remaining
					}
				}
				response := a.callDependency(ctx, state, src, method, params, ceiling)
				facts = pool.ResponseSummary{Exchange: response.Exchange, Answer: rpc.AnswerSummary{Kind: response.Answer.Kind, Cause: response.Answer.Cause, Interpretation: response.Answer.Interpretation}}
				raw, err := response.Answer.Result, response.Err()
				if err == nil && state.limits.MaxRetainedResponseBytes > 0 {
					if int64(len(raw)) > remaining {
						err := &transport.BodyLimitError{Source: transport.LocalMethodCap, Limit: remaining}
						localFailure(err)
						return nil, err
					}
					remaining -= int64(len(raw))
				}
				return raw, err
			}
			raw, judgment, err := state.plan.Read(ctx, state.admissionRequest, state.reference, call)
			if err == nil && state.limits.MaxRetainedResponseBytes > 0 && int64(len(raw)) > state.limits.MaxRetainedResponseBytes {
				err = &transport.BodyLimitError{Source: transport.LocalMethodCap, Limit: state.limits.MaxRetainedResponseBytes}
				localFailure(err)
			}
			if err != nil {
				if judgment.Cause != nil && (facts.Answer.Kind == rpc.AnswerResult || facts.Answer.Kind == rpc.AnswerProtocolError) {
					facts.Answer.Interpretation = judgment
				} else if facts.Exchange.Cause == nil && facts.Answer.Kind == rpc.AnswerUnassessed {
					// No dependency was started; there is no protocol answer.
					facts.Exchange.Cause = err
				}
				return pool.Emission{Summary: &facts}
			}
			// A composite result is a new, still-untrusted document. Never
			// use an individual dependency body as its successful result.
			return pool.Emission{Response: rpc.Response{Exchange: facts.Exchange, Answer: rpc.Answer{Kind: rpc.AnswerResult, Result: raw}}}
		}
	}
	forward := state.forwarded()
	if opts.Read != nil || !forward && state.plan.Corroborating() {
		a.collectVotingProcessed(state, indices, opts)
	} else {
		var emissions []pool.Emission
		if forward {
			emissions, state.collectErr = a.pool.Forward(state.ctx, state.preparedMethod, state.wireParams, opts)
		} else {
			emissions, state.collectErr = a.pool.Collect(state.ctx, state.preparedMethod, state.wireParams, opts)
		}
		for _, emission := range emissions {
			state.slots[indices[emission.Src.ID()]].receive(emission)
		}
		a.admitBatch(state)
	}
	if state.sourceCapture != nil && state.collectErr != nil {
		state.recordEvidence("collect", state.preparedMethod, rpc.SourceRef{}, nil, state.collectErr.Error())
	}
}

// finalizeHealth consumes the same recorded judgments as public evidence and
// events. Internal processing failures never assign provider blame.
func (state *invocationState) finalizeHealth() {
	for i := range state.slots {
		slot := &state.slots[i]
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
	if errors.Is(cause, rpc.ErrInvalidOutcome) || errors.Is(cause, rpc.ErrInvalidCanonicalResult) {
		judgment = rpc.InterpretationInternalFailure
		state.internalFault = errors.Join(state.internalFault, cause)
	} else if errors.Is(cause, context.Canceled) || errors.Is(cause, context.DeadlineExceeded) {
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
	slot := &state.slots[i]
	src := slot.Src
	return func(callCtx context.Context, method string, params []any) (json.RawMessage, error) {
		if err := slot.dependencyUsage.claim(callCtx, state.limits.Request); err != nil {
			return nil, err
		}
		hadPermit := permit != nil && permit.release != nil
		if hadPermit {
			permit.releaseIfHeld()
		}
		response := a.callDependency(callCtx, state, src, method, params, state.limits.DependencyCeiling())
		raw, callErr := response.Answer.Result, response.Err()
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

// callDependency executes one logical same-source dependency and records its
// returned raw/error fact once, before any decode permit is reacquired. The
// caller owns preflight claims, composite retention and decode-permit policy.
func (a *Aggregator) callDependency(ctx context.Context, state *invocationState, src *pool.Source, method string, params []any, ceiling int64) rpc.Response {
	response := a.pool.CallSourceWithLimits(ctx, src, method, params, ceiling, state.limits.IdentityResponseLimit)
	if state.sourceCapture != nil {
		state.recordEvidence("dependency", method, src.Ref(), response.Answer.Result, evidenceError(ctx, response.Err()))
	}
	return response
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
	if err := pool.ContextError(state.ctx); err != nil {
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
	basis := state.basis
	return rpc.Adjudication{Basis: basis.Size(), Required: basis.Required()}
}

// resolveValue resolves the decision through the read's resolution entry —
// the plan's declared semantics and the resolver's capabilities — then
// applies the corroboration-required gate. The requirement rides the
// invocation. A read that claims agreement must resolve
// Corroborated or fail closed.
func (state *invocationState) resolveValue() (rpc.Decision, error) {
	outcome, resolveErr := state.basis.Resolve(state.plan.Engine, state.pendingLocal, state.slotObservations())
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
		decision.Value = nil
		return decision, resolveErr
	}
	if state.forwarded() {
		decision.Status = rpc.Forwarded
	} else if state.plan != nil && state.plan.Corroborating() && state.requireCorroboration && !state.pendingLocal && decision.Status != rpc.Corroborated {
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
			samples := make([]response.ExtensionSample, count)
			next := 0
			for i := range state.slots {
				slot := &state.slots[i]
				if slot.complete && slot.judged && slot.relation == rpc.VerdictSupported && slot.extensions.Source.ID != "" {
					samples[next] = slot.extensions
					next++
				}
			}
			extensions, err := response.CollectExtensions(samples)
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
		state.slots[i].extensions = response.ExtensionSample{}
	}
	// The plan records its pin at rewrite time.
	decision.BlockRef = state.planPin
	state.attachFaults(&decision)
	recordSlots(a.rec, started, state.preparedMethod, decision, resolveErr, state.slots)
	return decision, resolveErr
}
