package read

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/internal/sources/pool"
	"github.com/codermaybe/ethguard/internal/sources/transport"
	"github.com/codermaybe/ethguard/rpc"
)

// The planned-read pipeline. The first four phases of the fixed phase order
// run here, driven by the plan's declarations:
//
//	Validate / Prepare
//	→ ReferenceRequirement
//	→ ReferenceStage (when the read needs its reference)
//	→ PrepareWithReference
//
// Collect, Admit, Resolve Outcome, and Project / Observe continue through
// the shared phase implementations, which read the plan's collection mode,
// admission hook, resolution entry, and recorded pin. A local failure in any
// planned phase — validation, pending rejection, a missing establishment
// stage, a failed establishment, a rejected rewrite — fails the read before
// any business fan-out.
//
// planPreparePhase returns a non-nil early exit when the read failed before
// producing a prepared request; otherwise the state carries the prepared
// request and the pin the rewrite recorded.
func (a *Aggregator) planPreparePhase(state *invocationState, started time.Time, req rpc.Request) *earlyExit {
	scope, gateErr := adjudication.BeginProcessing(state.ctx, a.processingGate)
	if gateErr != nil {
		return a.requestFailureExit(state, started, req, gateErr)
	}
	defer scope.Close()
	plan := state.plan
	// Own and validate the complete JSON before any semantic hook or query.
	owned, frozen, snapshot, err := state.snapshotRequest(req, scope)
	if err != nil {
		return a.prepareFailureExit(state, started, req, err, scope)
	}
	snapshotCurrent := !plan.ReferenceDefaultNeeded(owned)
	req = plan.ApplyReferenceDefault(owned)
	if err := state.checkRequestInput(req); err != nil {
		return a.prepareFailureExit(state, started, req, err, scope)
	}
	// Hooks read owned JSON values and return owned replacements, never caller
	// values or callbacks. Normalize their output before deriving references.
	if plan.Prepare != nil {
		var prepared rpc.Request
		var err error
		if state.limits.Request != (adjudication.RequestLimits{}) {
			if plan.PrepareBounded == nil {
				return a.prepareFailureExit(state, started, req, fmt.Errorf("rpc: request preparation has no bounded capability: %w", transport.ErrBoundedReadUnsupported), scope)
			}
			prepared, err = plan.PrepareBounded(state.ctx, req, state.limits.Request, scope)
		} else {
			prepared, err = plan.Prepare(state.ctx, req)
		}
		if err != nil {
			return a.prepareFailureExit(state, started, req, err, scope)
		}
		if prepared.Method != req.Method {
			return a.prepareFailureExit(state, started, req, fmt.Errorf("rpc: prepare changed method %q to %q: %w", req.Method, prepared.Method, rpc.ErrInvalidRequest), scope)
		}
		owned, frozen, snapshot, err = state.snapshotRequest(prepared, scope)
		if err != nil {
			return a.prepareFailureExit(state, started, prepared, err, scope)
		}
		req = owned
		snapshotCurrent = true
		if err := state.checkRequestInput(req); err != nil {
			return a.prepareFailureExit(state, started, req, err, scope)
		}
	}
	if plan.PendingReject != nil {
		if err := plan.PendingReject(req); err != nil {
			return a.prepareFailureExit(state, started, req, err, scope)
		}
	}
	// A non-empty local-only plan stays installed so its request checks cannot
	// be bypassed by the unknown-method forward fallback. Once those checks
	// pass, however, the plan is not executable: fail closed before reference
	// establishment or any provider fan-out.
	if err := plan.ValidateExecution(); err != nil {
		return a.prepareFailureExit(state, started, req, err, scope)
	}
	// ReferenceRequirement: the declaration and the request decide whether
	// this read needs its reference; a request without a moving tag never
	// establishes.
	if err := a.checkReferenceCapability(state, req); err != nil {
		return a.prepareFailureExit(state, started, req, err, scope)
	}
	request, needed := plan.ReferenceRequirement(req)
	// ReferenceStage: the one establishment path. The rounds run on this
	// invocation's frozen basis; the evidence belongs to that invocation.
	ref, refOK := rpc.ReferenceEvidence{}, false
	if needed {
		if exit := a.establishPlannedReference(state, started, req, request, &ref, &refOK, scope); exit != nil {
			return exit
		}
	}
	// PrepareWithReference: the rewrite reads the established evidence —
	// never a network callback — and records the pin it introduced.
	prepared, pin, err := plan.PrepareWithReference(req, ref, refOK, state.invocation.Basis())
	if err != nil {
		return a.prepareFailureExit(state, started, req, err, scope)
	}
	// Reuse the current snapshot unless defaults or the declared rewrite have
	// changed it. All re-encoding here consumes only library-owned JSON values.
	if pin != "" {
		snapshotCurrent = false
	}
	if !snapshotCurrent {
		prepared, frozen, snapshot, err = state.snapshotRequest(prepared, scope)
		if err != nil {
			return a.prepareFailureExit(state, started, req, err, scope)
		}
		if err := state.checkRequestInput(prepared); err != nil {
			return a.prepareFailureExit(state, started, prepared, err, scope)
		}
	}
	state.planPin = pin
	state.wireParams = frozen
	state.preparedJSON = snapshot
	// Freeze the invocation's routing facts once, from the final prepared
	// request and the invocation's captured mode: the pending-local route,
	// the business round's tip-freshness scope, and the processing route.
	// This is the last read of the prepared Go parameters — every later
	// phase reads these frozen facts, never the caller's or the prepared
	// request's mutable values.
	state.pendingLocal = planPendingLocalRoute(plan, prepared, state.snap)
	state.freshness = preparedTipFreshness(plan, prepared)
	state.preparedMethod = prepared.Method
	if refOK && plan.Reference.HashMethod != "" {
		state.preparedMethod = plan.Reference.HashMethod
	}
	if plan.Canonical != nil {
		state.processorRoute = plan.Canonical.Process
		state.canonicalResolver = plan.Canonical.Resolver
	} else if !state.forwarded() && !state.pendingLocal {
		if saved := adjudication.CanonicalReadFor(plan.Resolver); saved != nil {
			state.processorRoute = saved.Process
			state.canonicalResolver = saved.Resolver
		}
	}
	if state.callResolver == nil && state.processorRoute == nil {
		state.callResolver, _ = plan.Resolver.(adjudication.ProcessedCallResolver)
	}
	if state.processorRoute == nil && state.callResolver == nil {
		state.checkedResolver = adjudication.CheckedResolverFor(plan.Resolver)
	}
	// Routing and per-source processing share the final owned semantic fact;
	// wire and evidence borrow its matching JSON snapshot.
	if state.processorRoute != nil || state.plan.Read != nil || state.plan.Bind != nil {
		state.admissionRequest = prepared
		state.admissionRequest.Method = state.preparedMethod
	}
	return nil
}

func (state *invocationState) snapshotRequest(req rpc.Request, scope *adjudication.ProcessingScope) (rpc.Request, []any, json.RawMessage, error) {
	var frozen []any
	var snapshot json.RawMessage
	var err error
	if state.limits.Request != (adjudication.RequestLimits{}) {
		frozen, snapshot, err = adjudication.FreezeParamsBoundedWithScope(req.Params, state.limits.Request, scope)
	} else {
		frozen, snapshot, err = adjudication.FreezeParamsWithScope(req.Params, scope)
	}
	if err != nil {
		return rpc.Request{}, nil, nil, err
	}
	owned := rpc.Request{Method: req.Method}
	if snapshot != nil {
		decoder := json.NewDecoder(bytes.NewReader(snapshot))
		decoder.UseNumber()
		if err := decoder.Decode(&owned.Params); err != nil {
			return rpc.Request{}, nil, nil, fmt.Errorf("decode request parameters: %v: %w", err, rpc.ErrInvalidRequest)
		}
	}
	return owned, frozen, snapshot, nil
}

// preparedTipFreshness reports whether the prepared business request still
// depends on the sampled latest tip. A moving tag rewritten by Prepare has
// become an explicit pin, so the business round is exempt: an explicit
// height/hash is valid regardless of the source's current tip. A request that
// never carried a moving tag is exempt for the same reason. Reference
// establishment is scoped separately by the runtime, where the requested tag
// is still known. This is a prepare-time query over the final prepared
// request; its result freezes into the invocation and is never recomputed
// from the parameters afterwards.
func preparedTipFreshness(plan *adjudication.ReadPlan, prepared rpc.Request) pool.TipFreshnessScope {
	request, needed := plan.ReferenceRequirement(prepared)
	if !needed || request.Kind != rpc.ReferenceLatest {
		return pool.TipFreshnessExempt
	}
	return pool.TipFreshnessLatest
}

// establishPlannedReference runs the declared establishment once per
// invocation. A read that requires a reference without an installed stage
// fails before any fan-out. The evidence the stage transfers — success or a
// failure's partial evidence — becomes this invocation's reference fact: the
// coordinator attaches success evidence to the invocation exactly once, keeps
// failure evidence visible to the decision, and never starts the business
// round without its reference. A stage that reports success without evidence
// fails the read with the reference-required sentinel instead of fabricating
// an empty reference.
func (a *Aggregator) establishPlannedReference(state *invocationState, started time.Time, req rpc.Request, request rpc.ReferenceRequest, ref *rpc.ReferenceEvidence, refOK *bool, scopes ...*adjudication.ProcessingScope) *earlyExit {
	var scope *adjudication.ProcessingScope
	if len(scopes) > 0 {
		scope = scopes[0]
	}
	if a.stage == nil {
		err := fmt.Errorf("reference: no establishment stage for a read that requires one: %w", rpc.ErrReferenceRequired)
		return a.phaseFailureExit(state, started, req, true, err, scope)
	}
	var evidence *rpc.ReferenceEvidence
	err := scope.Outside(func() error {
		var err error
		if state.limits != (ReceiveLimits{}) {
			bounded, ok := a.stage.(BoundedReferenceStage)
			if !ok {
				return fmt.Errorf("reference: missing bounded establishment contract: %w", transport.ErrBoundedReadUnsupported)
			}
			evidence, err = bounded.EstablishBounded(state.ctx, state.invocation, request, state.limits)
		} else {
			evidence, err = a.stage.Establish(state.ctx, state.invocation, request)
		}
		return err
	})
	state.reference = evidence
	if err != nil {
		// A failed establishment keeps its evidence visible to the decision:
		// the business fan-out never starts. The "anchor:" prefix identifies
		// the reference-establishment failure.
		err = fmt.Errorf("anchor: %w", err)
		return a.phaseFailureExit(state, started, req, true, err, scope)
	}
	if evidence == nil {
		// The stage reported success without evidence: fail the read with the
		// documented sentinel rather than ride a fabricated empty reference.
		err := fmt.Errorf("anchor: %w", rpc.ErrReferenceRequired)
		return a.phaseFailureExit(state, started, req, true, err, scope)
	}
	completed, attachErr := state.invocation.WithReference(*evidence)
	if attachErr != nil {
		// The invocation refused a second reference: the stage's evidence
		// stays the decision's, and the read fails internally — the business
		// round never starts.
		return a.phaseFailureExit(state, started, req, true, fmt.Errorf("anchor: %w", attachErr), scope)
	}
	state.invocation = completed
	*ref, *refOK = *evidence, true
	return nil
}

// prepareFailureExit records one planned prepare-phase failure: the raw-data
// trail gets the "prepare" record, and the decision carries the reference
// evidence captured so far.
func (a *Aggregator) prepareFailureExit(state *invocationState, started time.Time, req rpc.Request, err error, scopes ...*adjudication.ProcessingScope) *earlyExit {
	for _, scope := range scopes {
		scope.Close()
	}
	if state.sourceCapture != nil {
		state.recordEvidence(state.ctx, "prepare", req.Method, rpc.SourceRef{}, nil, err.Error())
	}
	return a.requestFailureExit(state, started, req, err)
}

// requestFailureExit is the shared request-side failure exit of the prepare
// and establishment phases: no source was attempted, so the fault tables
// stay empty by contract, the returned error carries the cause, and the
// decision keeps the reference evidence captured so far.
func (a *Aggregator) requestFailureExit(state *invocationState, started time.Time, req rpc.Request, err error) *earlyExit {
	return a.phaseFailureExit(state, started, req, false, err)
}
func (a *Aggregator) phaseFailureExit(state *invocationState, started time.Time, req rpc.Request, reference bool, err error, scopes ...*adjudication.ProcessingScope) *earlyExit {
	ref := state.reference
	if state.processingGate == nil {
		ref = state.establishedReference()
	}
	// Terminal managed failure transfers the invocation-owned evidence; no
	// writer survives this exit, including when resumption was canceled.
	decision := rpc.Decision{Status: rpc.Unknown, Reference: ref, Adjudication: rpc.Adjudication{Basis: state.invocation.Basis().Size(), Required: state.invocation.Basis().Required()}}
	if errors.Is(err, rpc.ErrInvalidOutcome) || errors.Is(err, rpc.ErrInvalidCanonicalResult) {
		decision.Adjudication.Reason = rpc.ReasonInternalFailure
	} else if state.ctx.Err() == nil && errors.Is(err, rpc.ErrMemoryBudget) {
		if !reference || state.reference == nil || referenceResourceFailure(state.reference) {
			decision.Adjudication.Reason = rpc.ReasonResourceLimit
		}
	}
	state.attachFaults(&decision)
	for _, scope := range scopes {
		scope.Close()
	}
	RecordRound(a.rec, started, req.Method, decision, err, nil, nil)
	return &earlyExit{decision: decision, err: err}
}

// Reference establishment owns failures from parent lookups that are not tip
// observations. Consume its recorded reason instead of inventing an HTTP-less
// source summary from an arbitrary returned error chain.
func referenceResourceFailure(ref *rpc.ReferenceEvidence) bool {
	for ref != nil {
		if ref.Adjudication.Reason == rpc.ReasonResourceLimit {
			return true
		}
		for _, source := range ref.Sources {
			if adjudication.SourceResourceCause(source) != nil {
				return true
			}
		}
		ref = ref.RangeEnd
	}
	return false
}
