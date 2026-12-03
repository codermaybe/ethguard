package read

import (
	"errors"
	"fmt"

	"github.com/codermaybe/ethguard/internal/jsonsafe"
	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/internal/sources/pool"
	"github.com/codermaybe/ethguard/rpc"
)

// memberSlot is the sole retained member state. Emission carries communication
// facts and the final health handle; result shares a CandidateTable body after
// admission. No parallel raw/processed/observation arrays own source payloads.
type memberSlot struct {
	pool.Emission
	result     adjudication.CanonicalResult
	callResult *adjudication.CallResult
	fields     adjudication.FieldSample
	complete   bool
	judged     bool
	relation   rpc.VerdictKind
}

func slotsFromEmissions(emissions []pool.Emission) []memberSlot {
	slots := make([]memberSlot, len(emissions))
	for i, emission := range emissions {
		slots[i].Emission = emission
		if emission.Src != nil {
			slots[i].fields.Source = emission.Src.Ref()
		}
	}
	return slots
}

// These transient views adapt the stored slots to existing evidence/resolver
// seams. They borrow payloads; they never clone or retain another body.
func (state *invocationState) participants() []rpc.SourceRef {
	participants := make([]rpc.SourceRef, len(state.slots))
	for i, slot := range state.slots {
		participants[i] = slot.Src.Ref()
	}
	return participants
}

func (state *invocationState) emissions() []pool.Emission {
	emissions := make([]pool.Emission, len(state.slots))
	for i, slot := range state.slots {
		emissions[i] = slot.Emission
	}
	return emissions
}

func (state *invocationState) observations() []rpc.Observation {
	obs := make([]rpc.Observation, len(state.slots))
	for i, slot := range state.slots {
		obs[i] = ObservationFromEmission(slot.Emission)
	}
	return obs
}

func (state *invocationState) canonicalObservations() ([]adjudication.CanonicalObservation, error) {
	obs := make([]adjudication.CanonicalObservation, len(state.slots))
	for i, slot := range state.slots {
		var err error
		obs[i], err = adjudication.NewCanonicalObservation(ObservationFromEmission(slot.Emission), slot.result)
		if err != nil {
			return nil, err
		}
	}
	return obs, nil
}

func (state *invocationState) callObservations() []adjudication.CallObservation {
	obs := make([]adjudication.CallObservation, len(state.slots))
	for i, slot := range state.slots {
		obs[i] = adjudication.CallObservation{Observation: ObservationFromEmission(slot.Emission), Result: slot.callResult}
	}
	return obs
}

// Store only the final method judgment/relation in its owning slot. Source
// identities and responses are not retained in a parallel verdict array.
func (state *invocationState) recordVerdicts(verdicts []adjudication.SourceVerdict) {
	index := verdictIndexByID(verdicts)
	for i := range state.slots {
		slot := &state.slots[i]
		if verdict, ok := index[slot.Src.Ref().ID]; ok {
			slot.Response.Answer.Interpretation = verdict.Method
			slot.relation, slot.judged = verdict.Kind, true
		}
	}
}

func (state *invocationState) verdicts() []adjudication.SourceVerdict {
	verdicts := make([]adjudication.SourceVerdict, 0, len(state.slots))
	for _, slot := range state.slots {
		if slot.judged {
			verdicts = append(verdicts, adjudication.SourceVerdict{Source: slot.Src.Ref(), Method: slot.Response.Answer.Interpretation, Kind: slot.relation})
		}
	}
	return verdicts
}

func answerSummary(response rpc.Response) rpc.AnswerSummary {
	answer := response.Answer
	return rpc.AnswerSummary{Kind: answer.Kind, Cause: answer.Cause, Interpretation: answer.Interpretation}
}

// responseCause reads validated communication/interpretation facts after a
// failed body's release. Response.Err is for material-bearing wire responses;
// re-running its payload-presence check would erase the original refusal.
func responseCause(response rpc.Response) error {
	answer := response.Answer
	if err := (rpc.AnswerSummary{Kind: answer.Kind, Cause: answer.Cause, Interpretation: answer.Interpretation}).Validate(response.Exchange); err != nil {
		return err
	}
	if response.Exchange.Cause != nil {
		return response.Exchange.Cause
	}
	if answer.Interpretation.Cause != nil {
		return answer.Interpretation.Cause
	}
	if answer.Cause != nil {
		return answer.Cause
	}
	if answer.Kind == rpc.AnswerUnassessed {
		return rpc.ErrNoResponse
	}
	return nil
}

func responseCandidate(response rpc.Response) bool {
	return pool.DispositionFacts(response.Exchange, answerSummary(response), nil, nil).VoteEligible
}

func (a *Aggregator) observationProjector(state *invocationState) adjudication.ObservationProjector {
	if state.plan == nil {
		return nil
	}
	if projector := a.projectors[state.plan.ProjectorID]; projector != nil {
		return projector
	}
	projector, _ := state.plan.Resolver.(adjudication.ObservationProjector)
	return projector
}

func (a *Aggregator) extensionClassifier(state *invocationState) adjudication.ExtensionClassifier {
	classifier, _ := a.observationProjector(state).(adjudication.ExtensionClassifier)
	return classifier
}

// unobservedFieldState uses the source owner's payload-free projection. Local
// exclusions leave unknown votes; provider/method refusals leave no field vote.
func unobservedFieldState(response rpc.Response) adjudication.FieldObservationState {
	if pool.DispositionFacts(response.Exchange, answerSummary(response), nil, nil).LocalExcluded {
		return adjudication.FieldsUnknown
	}
	return adjudication.FieldsExcluded
}

// admitSlot is the only source-processing writer. The receiving coordinator
// calls it synchronously (D=1), including same-source dependency work. Binding
// and bounded extension extraction finish while a successful result's original
// body is alive; only then may its saved canonical value replace that body.
func (a *Aggregator) admitSlot(state *invocationState, i int) {
	slot := &state.slots[i]
	if slot.complete {
		return
	}
	defer func() { slot.complete = true }()
	if slot.Src != nil {
		slot.fields.Source = slot.Src.Ref()
	}
	slot.fields.State = unobservedFieldState(slot.Response)
	if state.collector != nil {
		state.collector.Record("response", state.preparedMethod, slot.fields.Source, slot.Response.Answer.Result, evidenceError(state.ctx, slot.Response.Err()))
	}
	// Outside full diagnostics, cleanup releases invalid/rejected result bodies
	// and method evidence. Refusal facts and protocol error capabilities in
	// RPCError/Cause remain: they can still retain error.data and carry memory
	// cost. Clearing Answer.Result does not release all protocol error material.
	defer func() {
		if state.callResolver != nil && slot.callResult != nil && slot.Response.Exchange.Cause == nil && slot.Response.Answer.Interpretation.Cause == nil {
			return // A valid revert has a protocol Cause and saved execution facts.
		}
		if responseCause(slot.Response) != nil {
			slot.result = adjudication.CanonicalResult{}
			slot.callResult = nil
			slot.fields.Fields = nil
			slot.fields.State = unobservedFieldState(slot.Response)
			if !a.fullCoreDiagnostics {
				slot.Response.Answer.Result = nil
				slot.Evidence = nil
			}
		}
	}()
	if state.callResolver == nil && (slot.Response.Err() != nil || slot.Response.Answer.Result == nil) {
		return
	}
	if slot.Response.Answer.Kind == rpc.AnswerResult {
		if err := jsonsafe.Validate(slot.Response.Answer.Result); err != nil {
			slot.Response.Answer.Interpretation = rpc.Interpretation{State: rpc.InterpretationRejected, Cause: fmt.Errorf("%w: %v", rpc.ErrMalformedResponse, err)}
			return
		}
	}
	var savedCall adjudication.CallObservation
	if state.callResolver != nil {
		savedCall = state.callResolver.ProcessCall(ObservationFromEmission(slot.Emission))
		if savedCall.Result == nil {
			slot.Response.Answer.Interpretation = savedCall.Observation.Response.Answer.Interpretation
			if slot.Response.Answer.Interpretation.State == rpc.InterpretationInternalFailure {
				state.internalFault = errors.Join(state.internalFault, slot.Response.Answer.Interpretation.Cause)
			}
			if state.collector != nil && slot.Response.Answer.Interpretation.Cause != nil {
				state.collector.Record("admission", state.preparedMethod, slot.fields.Source, nil, evidenceError(state.ctx, slot.Response.Answer.Interpretation.Cause))
			}
			return
		}
		slot.callResult = savedCall.Result
	}
	if state.processorRoute != nil {
		result, err := state.processorRoute(state.ctx, state.admissionRequest, slot.Response.Answer.Result, a.sameSourceCaller(state, i))
		switch {
		case errors.Is(err, rpc.ErrInvalidCanonicalResult), err != nil && !result.IsZero(), err == nil && result.IsZero():
			if !errors.Is(err, rpc.ErrInvalidCanonicalResult) {
				err = fmt.Errorf("%w: processor returned an inconsistent result/error pair", rpc.ErrInvalidCanonicalResult)
			}
			state.internalFault = errors.Join(state.internalFault, err)
			slot.Response.Answer.Interpretation = rpc.Interpretation{State: rpc.InterpretationInternalFailure, Cause: err}
			return
		case err != nil:
			state.recordAdmissionFault(i, err)
			return
		}
		slot.result = result
	}

	if state.plan != nil && state.plan.Bind != nil && state.reference != nil && slot.Response.Answer.Kind == rpc.AnswerResult {
		if err := state.plan.Bind(state.ctx, state.admissionRequest, state.reference, slot.Response.Answer.Result, a.sameSourceCaller(state, i)); err != nil {
			state.recordAdmissionFault(i, err)
			return
		}
	}
	if state.processorRoute != nil || state.callResolver != nil {
		// The processor and any same-source binding have both completed.
		slot.Response.Answer.Interpretation = rpc.Interpretation{State: rpc.InterpretationValidated}
	}
	if slot.Response.Answer.Kind == rpc.AnswerResult && !state.forwarded() && !a.fullCoreDiagnostics {
		if classifier := a.extensionClassifier(state); classifier != nil {
			fields, err := adjudication.ExtractExtensions(slot.fields.Source, slot.Response.Answer.Result, classifier, adjudication.DefaultExtensionLimits())
			if err != nil {
				state.aggregateFaults = append(state.aggregateFaults, fmt.Errorf("extract extensions: %w", err))
			} else {
				slot.fields = fields
			}
		}
	}
	if state.processorRoute != nil {
		var paired adjudication.CanonicalObservation
		var err error
		if state.forwarded() || state.pendingLocal {
			paired, err = adjudication.CompactCanonicalObservation(ObservationFromEmission(slot.Emission), slot.result)
		} else {
			paired, err = state.candidates.Retain(ObservationFromEmission(slot.Emission), slot.result)
		}
		if err != nil {
			state.internalFault = errors.Join(state.internalFault, err)
			slot.Response.Answer.Interpretation = rpc.Interpretation{State: rpc.InterpretationInternalFailure, Cause: err}
			return
		}
		slot.result = paired.Result()
		if !a.fullCoreDiagnostics {
			slot.Response = paired.Observation().Response
			slot.Evidence = nil
		}
	}
	if state.callResolver != nil && !a.fullCoreDiagnostics {
		slot.Response = savedCall.Observation.Response
		slot.Evidence = nil
	}
}

// freezeUnobserved marks the observation cutoff without inventing late
// provider facts. Cleanup can join I/O and finalize its health separately.
func (state *invocationState) freezeUnobserved() {
	for i := range state.slots {
		slot := &state.slots[i]
		if slot.complete {
			continue
		}
		slot.Response.Exchange.Cause = rpc.ErrDecisionComplete
		slot.fields.State = adjudication.FieldsUnknown
	}
}

// canStop inspects saved candidates only. Raw/custom resolvers without a pure
// evaluator conservatively wait for all members. eth_call also waits when its
// saved evaluation withholds the data dimension. No raw hook or commit runs
// on an incremental arrival.
func (state *invocationState) canStop() bool {
	if state.internalFault != nil || state.snap.Mode == rpc.CorroborationUnanimity || state.forwarded() || state.pendingLocal || state.ctx.Err() != nil {
		return false
	}
	var decision rpc.Decision
	var err error
	if state.callResolver != nil {
		decision, err = state.callResolver.EvaluateCall(state.snap, state.callObservations())
	} else {
		evaluator, ok := state.canonicalResolver.(adjudication.CanonicalEvaluator)
		if !ok {
			return false
		}
		observations, pairingErr := state.canonicalObservations()
		if pairingErr != nil {
			state.internalFault = errors.Join(state.internalFault, pairingErr)
			return false
		}
		decision, err = evaluator.EvaluateCanonical(state.snap, observations)
	}
	if err != nil || decision.Status != rpc.Corroborated {
		return false
	}
	for _, dimension := range decision.Dimensions {
		if !dimension.Returned {
			return false
		}
	}
	// A lower-index unanswered member could replace the representative.
	// Freeze only once every preceding member's disposition is known.
	for _, slot := range state.slots {
		if !slot.complete {
			return false
		}
		if slot.Src.Ref() == decision.Representative {
			return true
		}
	}
	return false
}
