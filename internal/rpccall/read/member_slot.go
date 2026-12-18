package read

import (
	"context"
	"errors"
	"fmt"
	"github.com/codermaybe/ethguard/internal/jsonsafe"
	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/internal/rpcschema/response"
	"github.com/codermaybe/ethguard/internal/sources/pool"
	"github.com/codermaybe/ethguard/rpc"
)

// memberSlot is the sole retained member state. Before admission (and for raw
// resolvers), Emission owns the complete response. Compaction
// moves its facts to summary and clears Response/Evidence; the remaining
// Emission retains only dispatch metadata and its payload-free health handle.
// These two response representations are mutually exclusive.
// During collection each worker owns dependencyUsage until it sends its
// emission. The coordinator may inspect other fields but must not copy a slot.
type memberSlot struct {
	pool.Emission
	dependencyUsage dependencyUsage
	summary         *responseFacts
	processed       adjudication.ProcessedSlot
	extensions      response.ExtensionSample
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

// receive transfers a payload-free failure into the slot's existing compact
// representation. It never retains both a complete response and its summary.
func (slot *memberSlot) receive(emission pool.Emission) {
	slot.Emission = emission
	if emission.Summary != nil {
		slot.summary = &responseFacts{exchange: emission.Summary.Exchange, answer: emission.Summary.Answer}
		slot.Response = rpc.Response{}
		slot.Emission.Summary = nil
	}
}

func (slot *memberSlot) sourceFacts() rpc.SourceSummary {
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
		slots[i].receive(emission)
	}
	return slots
}

// These transient views adapt the stored slots to existing evidence/resolver
// seams. They borrow payloads; they never clone or retain another body.
func (state *invocationState) participants() []rpc.SourceRef {
	participants := make([]rpc.SourceRef, len(state.slots))
	for i := range state.slots {
		participants[i] = state.slots[i].Src.Ref()
	}
	return participants
}

func (state *invocationState) sourceFacts() []rpc.SourceSummary {
	sources := make([]rpc.SourceSummary, len(state.slots))
	for i := range state.slots {
		sources[i] = state.slots[i].sourceFacts()
	}
	return sources
}

func (state *invocationState) slotObservations() []adjudication.SlotObservation {
	obs := make([]adjudication.SlotObservation, len(state.slots))
	for i := range state.slots {
		slot := &state.slots[i]
		obs[i] = adjudication.SlotObservation{Source: slot.sourceFacts(), Value: slot.processed}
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

func verdictIndexByID(verdicts []adjudication.SourceVerdict) map[string]adjudication.SourceVerdict {
	index := make(map[string]adjudication.SourceVerdict, len(verdicts))
	for _, verdict := range verdicts {
		index[verdict.Source.ID] = verdict
	}
	return index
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
		// Capture the observed failure even when the method can vote on it.
		errText = evidenceError(state.ctx, adjudication.SourceCause(state.slots[i].sourceFacts(), false))
	}
	response := state.slots[i].Response
	bodyEligible := response.Exchange.Cause == nil && (response.Answer.Kind == rpc.AnswerResult && len(response.Answer.Result) > 0 || state.plan.Engine.AcceptsProtocolError() && response.Answer.Kind == rpc.AnswerProtocolError)
	state.recordEvidence("response", state.preparedMethod, state.slots[i].Src.Ref(), response.Answer.Result, errText)
	if !bodyEligible || a.decodeGate == nil || state.plan == nil || state.plan.Workload != adjudication.WorkloadHeavy {
		a.admitSlotProcessing(state, i, nil)
		return
	}
	permit := &decodePermit{gate: a.decodeGate}
	if gateErr := permit.acquire(state.ctx); gateErr != nil {
		slot := &state.slots[i]
		method := slot.Response.Answer.Interpretation
		eligible := slot.Response.Answer.Kind == rpc.AnswerResult || state.plan.Engine.AcceptsProtocolError() && slot.Response.Answer.Kind == rpc.AnswerProtocolError
		if eligible && slot.Response.Exchange.Cause == nil && method.State == rpc.InterpretationUnassessed && method.Cause == nil {
			state.recordAdmissionFault(i, pool.ProcessingWaitCanceled(gateErr))
		}
		state.slots[i].complete = true
		state.slots[i].compactResponse()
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
	if slot.summary != nil {
		if err := slot.summary.answer.Validate(slot.summary.exchange); err != nil {
			cause := fmt.Errorf("%w: invalid source summary: %w", rpc.ErrInvalidOutcome, err)
			cause = errors.Join(cause, slot.summary.exchange.Cause, slot.summary.answer.Cause, slot.summary.answer.Interpretation.Cause)
			slot.summary.exchange.Cause = cause
			slot.summary.answer.Interpretation = rpc.Interpretation{State: rpc.InterpretationInternalFailure, Cause: cause}
			state.internalFault = errors.Join(state.internalFault, cause)
			return
		}
	} else if err := slot.Response.Validate(); err != nil && !errors.Is(err, rpc.ErrNoResponse) {
		cause := fmt.Errorf("%w: invalid source response: %w", rpc.ErrInvalidOutcome, err)
		cause = errors.Join(cause, slot.Response.Exchange.Cause, slot.Response.Answer.Cause, slot.Response.Answer.Interpretation.Cause)
		slot.Response.Exchange.Cause = cause
		slot.Response.Answer.Interpretation = rpc.Interpretation{State: rpc.InterpretationInternalFailure, Cause: cause}
		state.internalFault = errors.Join(state.internalFault, cause)
		return
	}
	// The adapter handoff has already fixed internal failure ownership. It
	// remains a round failure for both full responses and composite summaries,
	// not a missing candidate that a later majority can repair.
	cause := adjudication.SourceCause(slot.sourceFacts(), false)
	if errors.Is(cause, rpc.ErrInvalidOutcome) || errors.Is(cause, rpc.ErrInvalidCanonicalResult) || errors.Is(cause, rpc.ErrInvalidResponseState) {
		state.internalFault = errors.Join(state.internalFault, cause)
		return
	}
	if slot.summary != nil {
		// There is no complete composite document to parse or process.
		return
	}
	// Processing and optional evidence consumers finish before compaction.
	// A valid revert has a protocol cause and saved execution facts, so the
	// resolver's explicit candidate policy controls whether facts are retained.
	defer func() {
		if adjudication.SourceCause(slot.sourceFacts(), state.plan.Engine.AcceptsProtocolError()) != nil {
			slot.processed = nil
			slot.extensions = response.ExtensionSample{}
		}
		slot.compactResponse()
	}()
	if slot.Response.CandidateErr(state.plan.Engine.AcceptsProtocolError()) != nil {
		return
	}
	var candidate []byte
	if slot.Response.Answer.Kind == rpc.AnswerResult {
		candidate = slot.Response.Answer.Result
	} else if state.plan.Engine.AcceptsProtocolError() {
		candidate, _ = slot.Response.Candidate(true)
	}
	value, err := jsonsafe.Parse(candidate)
	if err != nil {
		slot.Response.Answer.Interpretation = rpc.Interpretation{State: rpc.InterpretationRejected, Cause: fmt.Errorf("%w: %w", rpc.ErrMalformedResponse, err)}
		return
	}
	processed := state.plan.Engine.Process(state.ctx, state.admissionRequest, ObservationFromEmission(slot.Emission), value, a.sameSourceCaller(state, i, permit))
	if processed.Value == nil {
		method := processed.Source.Answer.Interpretation
		method.Cause = admissionCutoffCause(state.ctx, method.Cause)
		if errors.Is(method.Cause, rpc.ErrDecisionComplete) {
			method.State = rpc.InterpretationUnassessed
		}
		slot.Response.Answer.Interpretation = method
		if processed.Source.Answer.Interpretation.State == rpc.InterpretationInternalFailure {
			state.internalFault = errors.Join(state.internalFault, processed.Source.Answer.Interpretation.Cause)
		}
		if state.sourceCapture != nil && processed.Source.Answer.Interpretation.Cause != nil {
			state.recordEvidence("admission", state.preparedMethod, slot.Src.Ref(), nil, evidenceError(state.ctx, processed.Source.Answer.Interpretation.Cause))
		}
		return
	}
	slot.processed = processed.Value

	if state.plan != nil && state.plan.Bind != nil && state.reference != nil && slot.Response.Answer.Kind == rpc.AnswerResult {
		if err := state.plan.Bind(state.ctx, state.admissionRequest, state.reference, value, a.sameSourceCaller(state, i, permit)); err != nil {
			state.recordAdmissionFault(i, err)
			return
		}
	}
	// The processor and any same-source binding have both completed.
	slot.Response.Answer.Interpretation = rpc.Interpretation{State: rpc.InterpretationValidated}
	if slot.Response.Answer.Kind == rpc.AnswerResult && response.HasResult(state.preparedMethod) {
		extensions, err := response.ExtractExtensions(state.preparedMethod, slot.Src.Ref(), value)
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

	if interner, ok := state.plan.Engine.(adjudication.SlotInterner); ok && !state.forwarded() && !state.pendingLocal {
		interned, err := interner.Intern(&state.candidates, slot.sourceFacts(), slot.processed)
		if err != nil {
			state.internalFault = errors.Join(state.internalFault, err)
			slot.Response.Answer.Interpretation = rpc.Interpretation{State: rpc.InterpretationInternalFailure, Cause: err}
			return
		}
		slot.processed = interned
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

// canStop inspects saved candidates only. eth_call also waits when its saved
// evaluation withholds the data dimension.
func (state *invocationState) canStop() bool {
	if state.internalFault != nil || state.basis.Corroboration.Mode == rpc.CorroborationUnanimity || state.forwarded() || state.pendingLocal || state.ctx.Err() != nil {
		return false
	}
	rule := state.basis.Corroboration
	required := rule.Required(len(state.slots))
	completed := 0
	for i := range state.slots {
		if state.slots[i].complete {
			completed++
		}
	}
	// A corroborated result cannot reach the fixed support floor while fewer
	// than that many member observations have completed. Avoid building a
	// temporary view and invoking the engine until an early stop is possible.
	if completed < required {
		return false
	}
	decision, err := state.plan.Engine.Evaluate(&rule, state.slotObservations())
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
	for i := range state.slots {
		slot := &state.slots[i]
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

func (u *dependencyUsage) claim(ctx context.Context, limits adjudication.RequestLimits) error {
	if err := pool.ContextError(ctx); err != nil {
		return err
	}
	if limits == (adjudication.RequestLimits{}) {
		return nil
	}
	if u.calls >= limits.MaxDependencies {
		return fmt.Errorf("rpc: source dependency count exceeds reserved workset: %w", rpc.ErrMemoryBudget)
	}
	u.calls++
	return nil
}

// Publish the fixed slots and read-only index before starting source workers.
// Each source uses its counter serially in Read, then in coordinator Process/Bind.
func (state *invocationState) initializeMemberSlots(members []*pool.Source) map[string]int {
	state.slots = make([]memberSlot, len(members))
	indices := make(map[string]int, len(members))
	for i, src := range members {
		state.slots[i].Src = src
		indices[src.ID()] = i
	}
	return indices
}
