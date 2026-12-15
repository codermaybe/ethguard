package read

import (
	"errors"
	"fmt"
	"time"

	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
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
// Observe, Resolve, and Project continue through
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
	plan := state.plan
	// Own and validate the complete JSON before any semantic hook or query.
	frozen, err := adjudication.FreezeRequest(req, state.limits.Request)
	if err != nil {
		return a.prepareFailureExit(state, started, req, err)
	}
	if err := frozen.ApplyReferenceDefault(*plan); err != nil {
		return a.prepareFailureExit(state, started, req, err)
	}
	req = frozen.Request()
	if err := state.checkRequestInput(frozen); err != nil {
		return a.prepareFailureExit(state, started, req, err)
	}
	changed, err := frozen.PrepareMethod(state.ctx, *plan)
	if err != nil {
		return a.prepareFailureExit(state, started, req, err)
	}
	if changed {
		req = frozen.Request()
		if err := state.checkRequestInput(frozen); err != nil {
			return a.prepareFailureExit(state, started, req, err)
		}
	}
	if err := plan.CheckPending(req); err != nil {
		return a.prepareFailureExit(state, started, req, err)
	}
	// ReferenceRequirement: the declaration and the request decide whether
	// this read needs its reference; a request without a moving tag never
	// establishes.
	request, needed := plan.ReferenceRequirement(req)
	// ReferenceStage: the one establishment path. The rounds run on this
	// invocation's frozen basis; the evidence belongs to that invocation.
	var ref rpc.ReferenceEvidence
	var basis adjudication.Basis
	if needed {
		if exit := a.establishPlannedReference(state, started, req, request); exit != nil {
			return exit
		}
		ref = *state.reference
		basis = state.invocation.Basis()
	}
	// PrepareWithReference: the rewrite reads the established evidence —
	// never a network callback — and records the pin it introduced.
	pin, changed, err := frozen.PrepareWithReference(*plan, ref, needed, basis)
	if err != nil {
		return a.prepareFailureExit(state, started, req, err)
	}
	prepared := frozen.Request()
	if changed {
		if err := state.checkRequestInput(frozen); err != nil {
			return a.prepareFailureExit(state, started, prepared, err)
		}
	}
	wire, snapshot, err := frozen.Wire()
	if err != nil {
		return a.prepareFailureExit(state, started, prepared, err)
	}
	state.planPin = pin
	state.wireParams = wire
	state.preparedJSON = snapshot
	// Freeze the invocation's routing facts once, from the final prepared
	// request and the invocation's captured mode: the pending-local route
	// and the processing route.
	// This is the last read of the prepared Go parameters — every later
	// phase reads these frozen facts, never the caller's or the prepared
	// request's mutable values.
	state.pendingLocal = planPendingLocalRoute(plan, prepared, state.snap)
	state.preparedMethod = prepared.Method
	if needed && plan.Reference.HashMethod != "" {
		state.preparedMethod = plan.Reference.HashMethod
	}
	state.engine = plan.Engine
	state.admissionRequest = prepared
	state.admissionRequest.Method = state.preparedMethod
	return nil
}

// establishPlannedReference keeps success and partial failure evidence in the
// same place. Refuse a second attempt before it could issue another RPC.
func (a *Aggregator) establishPlannedReference(state *invocationState, started time.Time, req rpc.Request, request rpc.ReferenceRequest) *earlyExit {
	if state.reference != nil {
		err := fmt.Errorf("anchor: reference already established: %w", rpc.ErrInvalidRequest)
		return a.phaseFailureExit(state, started, req, true, err)
	}
	if a.stage == nil {
		err := fmt.Errorf("reference: no establishment stage for a read that requires one: %w", rpc.ErrReferenceRequired)
		return a.phaseFailureExit(state, started, req, true, err)
	}
	evidence, err := a.stage.Establish(state.ctx, state.invocation, request, state.limits)
	state.reference = evidence
	if err != nil {
		// A failed establishment keeps its evidence visible to the decision:
		// the business fan-out never starts. The "anchor:" prefix identifies
		// the reference-establishment failure.
		err = fmt.Errorf("anchor: %w", err)
		return a.phaseFailureExit(state, started, req, true, err)
	}
	if evidence == nil {
		// The stage reported success without evidence: fail the read with the
		// documented sentinel rather than ride a fabricated empty reference.
		err := fmt.Errorf("anchor: %w", rpc.ErrReferenceRequired)
		return a.phaseFailureExit(state, started, req, true, err)
	}
	return nil
}

// prepareFailureExit records one planned prepare-phase failure: the raw-data
// trail gets the "prepare" record, and the decision carries the reference
// evidence captured so far.
func (a *Aggregator) prepareFailureExit(state *invocationState, started time.Time, req rpc.Request, err error) *earlyExit {
	if state.sourceCapture != nil {
		state.recordEvidence("prepare", req.Method, rpc.SourceRef{}, nil, err.Error())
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
func (a *Aggregator) phaseFailureExit(state *invocationState, started time.Time, req rpc.Request, reference bool, err error) *earlyExit {
	ref := state.establishedReference()
	decision := rpc.Decision{Status: rpc.Unknown, Reference: ref, Adjudication: state.frozenThreshold()}
	if errors.Is(err, rpc.ErrInvalidOutcome) || errors.Is(err, rpc.ErrInvalidCanonicalResult) {
		decision.Adjudication.Reason = rpc.ReasonInternalFailure
	} else if state.ctx.Err() == nil && errors.Is(err, rpc.ErrMemoryBudget) {
		if !reference || state.reference == nil || referenceResourceFailure(state.reference) {
			decision.Adjudication.Reason = rpc.ReasonResourceLimit
		}
	}
	state.attachFaults(&decision)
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
