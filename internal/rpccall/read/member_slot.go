package read

import (
	"context"
	"errors"
	"fmt"
	"github.com/codermaybe/ethguard/internal/jsonsafe"
	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/internal/rpccall/fieldprojection"
	"github.com/codermaybe/ethguard/internal/rpcschema/response"
	"github.com/codermaybe/ethguard/internal/sources/pool"
	"github.com/codermaybe/ethguard/rpc"
)

// memberSlot is the sole retained member state. Before admission (and for raw
// resolvers), Emission owns the complete response. Compaction
// moves its facts to summary and clears Response/Evidence; the remaining
// Emission retains only dispatch metadata and its payload-free health handle.
// These two response representations are mutually exclusive.
type memberSlot struct {
	pool.Emission
	dependencyUsage *dependencyUsage
	summary         *responseFacts
	result          adjudication.CanonicalResult
	callResult      *adjudication.CallResult
	checkedResult   *adjudication.ProcessedValue
	extensions      adjudication.ExtensionSample
	complete        bool
	judged          bool
	relation        rpc.VerdictKind
}

// responseFacts contains no material-bearing Response. AnswerResult here is
// the observed protocol fact, even after a rejected raw body is released.
type responseFacts struct {
	exchange rpc.Exchange
	answer   rpc.AnswerSummary
}

func (slot memberSlot) sourceFacts() rpc.SourceSummary {
	facts := adjudication.SourceFacts(ObservationFromEmission(slot.Emission))
	if slot.summary != nil {
		facts.Exchange, facts.Answer = slot.summary.exchange, slot.summary.answer
	}
	return facts
}

func (slot *memberSlot) setInterpretation(method rpc.Interpretation) {
	if slot.summary != nil {
		slot.summary.answer.Interpretation = method
		return
	}
	slot.Response.Answer.Interpretation = method
}

func (slot *memberSlot) compactResponse() {
	facts := slot.sourceFacts()
	slot.summary = &responseFacts{exchange: facts.Exchange, answer: facts.Answer}
	slot.Response, slot.Evidence = rpc.Response{}, nil
}

func slotsFromEmissions(emissions []pool.Emission) []memberSlot {
	slots := make([]memberSlot, len(emissions))
	for i, emission := range emissions {
		slots[i].Emission = emission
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

func (state *invocationState) sourceFacts() []rpc.SourceSummary {
	sources := make([]rpc.SourceSummary, len(state.slots))
	for i, slot := range state.slots {
		sources[i] = slot.sourceFacts()
	}
	return sources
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
		obs[i], err = adjudication.CanonicalFromSummary(slot.sourceFacts(), slot.result)
		if err != nil {
			return nil, err
		}
	}
	return obs, nil
}

func (state *invocationState) callObservations() []adjudication.CallObservation {
	obs := make([]adjudication.CallObservation, len(state.slots))
	for i, slot := range state.slots {
		obs[i] = adjudication.CallObservation{Source: slot.sourceFacts(), Result: slot.callResult}
	}
	return obs
}

func (state *invocationState) checkedObservations() []adjudication.CheckedObservation {
	obs := make([]adjudication.CheckedObservation, len(state.slots))
	for i, slot := range state.slots {
		obs[i] = adjudication.CheckedObservation{Source: slot.sourceFacts(), Result: slot.checkedResult}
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
			slot.setInterpretation(verdict.Method)
			slot.relation, slot.judged = verdict.Kind, true
		}
	}
}

func (state *invocationState) verdicts() []adjudication.SourceVerdict {
	verdicts := make([]adjudication.SourceVerdict, 0, len(state.slots))
	for _, slot := range state.slots {
		if slot.judged {
			verdicts = append(verdicts, adjudication.SourceVerdict{Source: slot.Src.Ref(), Method: slot.sourceFacts().Answer.Interpretation, Kind: slot.relation})
		}
	}
	return verdicts
}

// decodePermit tracks a single Heavy-tier decode gate lease across
// same-source dependency pauses so it is always released once.
type decodePermit struct {
	gate    DecodeGate
	release func()
}

func (p *decodePermit) acquire(ctx context.Context) error {
	if p == nil || p.gate == nil {
		return nil
	}
	release, err := p.gate.Acquire(ctx)
	if err != nil {
		return err
	}
	p.release = release
	return nil
}

func (p *decodePermit) releaseIfHeld() {
	if p == nil || p.release == nil {
		return
	}
	release := p.release
	p.release = nil
	release()
}

// admitSlot is the only source-processing writer. The receiving coordinator
// calls it synchronously within this invocation. Heavy-tier reads acquire the
// shared decode gate around JSON decoding; dependency waits release its permit.
// Binding and complete extension extraction finish while a successful result's
// original body is alive; only then may its saved canonical value replace that body.
func (a *Aggregator) admitSlot(state *invocationState, i int) {
	if state.slots[i].complete {
		return
	}
	var errText string
	if state.sourceCapture != nil {
		errText = evidenceError(state.ctx, state.slots[i].Response.Err())
	}
	response := state.slots[i].Response
	bodyEligible := response.Exchange.Cause == nil && (response.Answer.Kind == rpc.AnswerResult && len(response.Answer.Result) > 0 || state.callResolver != nil && response.Answer.Kind == rpc.AnswerProtocolError)
	state.recordEvidence("response", state.preparedMethod, state.slots[i].Src.Ref(), response.Answer.Result, errText)
	if !bodyEligible || a.decodeGate == nil || state.plan == nil || state.plan.Workload != adjudication.WorkloadHeavy {
		a.admitSlotProcessing(state, i, nil)
		return
	}
	permit := &decodePermit{gate: a.decodeGate}
	if gateErr := permit.acquire(state.ctx); gateErr != nil {
		slot := &state.slots[i]
		method := slot.Response.Answer.Interpretation
		eligible := slot.Response.Answer.Kind == rpc.AnswerResult || state.callResolver != nil && slot.Response.Answer.Kind == rpc.AnswerProtocolError
		if eligible && slot.Response.Exchange.Cause == nil && method.State == rpc.InterpretationUnassessed && method.Cause == nil {
			state.recordAdmissionFault(i, pool.ProcessingWaitCanceled(gateErr))
		}
		state.slots[i].complete = true
		if state.processorRoute != nil || state.callResolver != nil || state.checkedResolver != nil {
			state.slots[i].compactResponse()
		}
		return
	}
	defer permit.releaseIfHeld()
	a.admitSlotProcessing(state, i, permit)
}

func (a *Aggregator) admitSlotProcessing(state *invocationState, i int, permit *decodePermit) {
	slot := &state.slots[i]
	if slot.complete {
		return
	}
	defer func() { slot.complete = true }()
	if err := slot.Response.Validate(); err != nil && !errors.Is(err, rpc.ErrNoResponse) {
		state.internalFault = errors.Join(state.internalFault, fmt.Errorf("%w: invalid source response: %w", rpc.ErrInvalidOutcome, err))
		return
	}
	// Processing and optional evidence consumers finish before compaction.
	// A valid revert has a protocol cause and saved execution facts, so the
	// resolver's explicit candidate policy controls whether facts are retained.
	defer func() {
		if adjudication.SourceCause(slot.sourceFacts(), state.callResolver != nil) != nil {
			slot.result = adjudication.CanonicalResult{}
			slot.callResult = nil
			slot.checkedResult = nil
			slot.extensions = adjudication.ExtensionSample{}
		}
		if state.processorRoute != nil || state.callResolver != nil || state.checkedResolver != nil {
			slot.compactResponse()
		}
	}()
	if slot.Response.CandidateErr(state.callResolver != nil) != nil {
		return
	}
	var candidate []byte
	if slot.Response.Answer.Kind == rpc.AnswerResult {
		candidate = slot.Response.Answer.Result
	} else if state.callResolver != nil {
		candidate, _ = slot.Response.Candidate(true)
	}
	value, err := jsonsafe.Parse(candidate)
	if err != nil {
		slot.Response.Answer.Interpretation = rpc.Interpretation{State: rpc.InterpretationRejected, Cause: fmt.Errorf("%w: %w", rpc.ErrMalformedResponse, err)}
		return
	}
	var savedCall adjudication.CallObservation
	if state.callResolver != nil {
		savedCall = state.callResolver.ProcessCallChecked(ObservationFromEmission(slot.Emission), value)
		if savedCall.Result == nil {
			slot.Response.Answer.Interpretation = savedCall.Source.Answer.Interpretation
			if slot.Response.Answer.Interpretation.State == rpc.InterpretationInternalFailure {
				state.internalFault = errors.Join(state.internalFault, slot.Response.Answer.Interpretation.Cause)
			}
			if state.sourceCapture != nil && slot.Response.Answer.Interpretation.Cause != nil {
				state.recordEvidence("admission", state.preparedMethod, slot.Src.Ref(), nil, evidenceError(state.ctx, slot.Response.Answer.Interpretation.Cause))
			}
			return
		}
		slot.callResult = savedCall.Result
	}
	if state.processorRoute != nil {
		result, err := state.processorRoute(state.ctx, state.admissionRequest, value, a.sameSourceCaller(state, i, permit))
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
	if state.checkedResolver != nil {
		processed := state.checkedResolver.ProcessChecked(ObservationFromEmission(slot.Emission), value)
		if processed.Result == nil {
			slot.Response.Answer.Interpretation = processed.Source.Answer.Interpretation
			if processed.Source.Answer.Interpretation.State == rpc.InterpretationInternalFailure {
				state.internalFault = errors.Join(state.internalFault, processed.Source.Answer.Interpretation.Cause)
			}
			return
		}
		slot.checkedResult = processed.Result
	}

	if state.plan != nil && state.plan.Bind != nil && state.reference != nil && slot.Response.Answer.Kind == rpc.AnswerResult {
		if err := state.plan.Bind(state.ctx, state.admissionRequest, state.reference, value, a.sameSourceCaller(state, i, permit)); err != nil {
			state.recordAdmissionFault(i, err)
			return
		}
	}
	if state.processorRoute != nil || state.callResolver != nil || state.checkedResolver != nil {
		// The processor and any same-source binding have both completed.
		slot.Response.Answer.Interpretation = rpc.Interpretation{State: rpc.InterpretationValidated}
	}
	if slot.Response.Answer.Kind == rpc.AnswerResult && response.HasResult(state.preparedMethod) {
		// Raw custom resolvers perform method judgment later. Establish the
		// generated official-shape precondition before walking their unknowns.
		if state.processorRoute == nil && state.callResolver == nil && state.checkedResolver == nil {
			if err := response.ValidateResult(state.preparedMethod, value); err != nil {
				state.recordAdmissionFault(i, fmt.Errorf("%w: official response: %v", rpc.ErrMalformedResponse, err))
				return
			}
		}
		extensions, err := fieldprojection.Extract(state.preparedMethod, slot.Src.Ref(), value)
		if err != nil {
			if errors.Is(err, rpc.ErrInvalidOutcome) || errors.Is(err, rpc.ErrMemoryBudget) {
				state.internalFault = errors.Join(state.internalFault, err)
				slot.Response.Answer.Interpretation = rpc.Interpretation{State: rpc.InterpretationInternalFailure, Cause: err}
			} else {
				state.recordAdmissionFault(i, fmt.Errorf("%w: extension shape: %v", rpc.ErrMalformedResponse, err))
			}
			return
		}
		slot.extensions = extensions
	}

	if state.processorRoute != nil {
		paired, err := adjudication.NewCanonicalObservation(ObservationFromEmission(slot.Emission), slot.result)
		if err == nil && !state.forwarded() && !state.pendingLocal {
			paired, err = state.candidates.Retain(paired)
		}
		if err != nil {
			state.internalFault = errors.Join(state.internalFault, err)
			slot.Response.Answer.Interpretation = rpc.Interpretation{State: rpc.InterpretationInternalFailure, Cause: err}
			return
		}
		slot.result = paired.Result()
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
	} else if state.checkedResolver != nil {
		decision, err = state.checkedResolver.EvaluateChecked(state.snap, state.checkedObservations())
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

// One usage counter belongs to the existing member slot. Composite receiving,
// processing and Bind transfer it with that source instead of resetting quotas.
type dependencyUsage struct{ calls uint64 }

func (u *dependencyUsage) claim(maximum uint64) error {
	if u.calls >= maximum {
		return fmt.Errorf("rpc: source dependency count exceeds reserved workset: %w", rpc.ErrMemoryBudget)
	}
	u.calls++
	return nil
}

func (state *invocationState) initializeMemberSlots(members []*pool.Source) {
	previous := state.slots
	if len(state.slots) != len(members) {
		state.slots = make([]memberSlot, len(members))
	}
	for i, src := range members {
		var usage *dependencyUsage
		if i < len(previous) && previous[i].Src == src {
			usage = previous[i].dependencyUsage
		}
		if usage == nil && state.limits.Request != (adjudication.RequestLimits{}) {
			usage = &dependencyUsage{}
		}
		state.slots[i] = memberSlot{Emission: pool.Emission{Src: src}, dependencyUsage: usage}
	}
}
