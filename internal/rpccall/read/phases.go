package read

import (
	"errors"
	"fmt"
	"time"

	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/rpc"
)

// planPreparePhase derives the wire request and response bindings from one
// owned request snapshot. A locally invalid request cannot trigger reference
// or business I/O. If the plan requires a reference, dispatch depends on
// evidence established for this invocation's frozen members and support rule.
// An early exit prevents business dispatch and retains any reference evidence.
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
	// The method may require an implicit reference even without a tag parameter.
	request, err := plan.ReferenceRequirement(req)
	if err != nil {
		return a.prepareFailureExit(state, started, req, err)
	}
	needed := request.Kind != ""
	var ref rpc.ReferenceEvidence
	if needed {
		if exit := a.establishPlannedReference(state, started, req, request); exit != nil {
			return exit
		}
		ref = *state.reference
	}
	// Any rewritten selector must stay bound to the established reference.
	pin, changed, err := frozen.PrepareWithReference(*plan, ref, needed, state.basis)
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
	// Routing and response admission must describe the same prepared request,
	// independent of later changes to caller-owned values.
	state.pendingLocal = planPendingLocalRoute(plan, prepared, state.basis.Corroboration)
	state.preparedMethod = prepared.Method
	if needed && plan.Reference.HashMethod != "" {
		state.preparedMethod = plan.Reference.HashMethod
	}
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
	evidence, err := a.stage.Establish(state.ctx, state.basis, request, state.limits)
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

// requestFailureExit reports the cause without inventing business-source
// faults. Reference attempts, if any, remain visible in the decision.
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
