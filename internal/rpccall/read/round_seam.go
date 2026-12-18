package read

import (
	"errors"
	"fmt"
	"time"

	"github.com/codermaybe/ethguard/internal/jsonsafe"
	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/internal/sources/pool"
	"github.com/codermaybe/ethguard/observe"
	"github.com/codermaybe/ethguard/rpc"
)

// The round classification seam. The read pipeline derives three statements
// from every completed fan-out: the observation each emission projects to, the
// fault tables the source answered (or was skipped) with, and the per-attempt
// classification for observability. Reference establishment needs the same
// statements without a second aggregation coordinator, so the statements live
// here once and both the pipeline and the establishment engine project rounds
// through this seam. It is evidence-only by contract: nothing here resolves,
// prepares, or touches a registry.
// ObservationFromEmission projects one emission into the observation the
// pipeline resolves against, retaining its response and method evidence.
func ObservationFromEmission(emission pool.Emission) rpc.Observation {
	return rpc.Observation{Attempted: emission.Attempted, Source: emission.Src.Ref(), Response: emission.Response, Evidence: emission.Evidence}
}

// RoundHasUsable reports whether a result or protocol answer remains eligible
// for resolution. Both reference and business reads use the admitted facts.
func RoundHasUsable(sources []rpc.SourceSummary) bool {
	for _, source := range sources {
		if pool.DispositionFacts(source.Exchange, source.Answer, nil, nil).VoteEligible {
			return true
		}
	}
	return false
}

// FirstMalformedSource preserves the first admission error in member order.
// Callers consult it only after ruling out usable answers and collection errors.
func FirstMalformedSource(sources []rpc.SourceSummary) error {
	for _, source := range sources {
		if cause := adjudication.SourceCause(source, false); errors.Is(cause, rpc.ErrMalformedResponse) {
			return cause
		}
	}
	return nil
}

// RecordRound projects the round's decision and existing source judgments into
// one event. Reference establishment and business reads share this projection;
// no resolver or method policy is invoked again. Silent recorders skip assembly.
func RecordRound(rec observe.Recorder, started time.Time, method string, decision rpc.Decision, resolveErr error, emissions []pool.Emission, verdicts []adjudication.SourceVerdict) {
	if rec == nil || rec == observe.Nop {
		return
	}
	state := invocationState{slots: slotsFromEmissions(emissions)}
	state.recordVerdicts(verdicts)
	recordSlots(rec, started, method, decision, resolveErr, state.slots)
}

// recordSlots consumes the member's authoritative facts after compaction.
func recordSlots(rec observe.Recorder, started time.Time, method string, decision rpc.Decision, resolveErr error, slots []memberSlot) {
	if rec == nil || rec == observe.Nop {
		return
	}
	event := observe.DecisionEvent{
		Method:   method,
		Duration: time.Since(started),
		Faults:   len(decision.Faults),
	}
	if resolveErr != nil {
		event.Status = "failed"
		event.Conflict = errors.Is(resolveErr, rpc.ErrConflict)
	} else {
		event.Status = decision.Status.String()
	}
	for i := range slots {
		slot := &slots[i]
		if !slot.Attempted {
			continue
		}
		event.Attempts = append(event.Attempts, observe.SourceEvent{
			Source: slot.Src.Name(),
			RTT:    slot.RTT,
			Failed: !attemptSucceeded(slot.sourceFacts()),
		})
	}
	rec.RecordDecision(event)
}

// attemptSucceeded classifies recorded judgments without re-running policy.
func attemptSucceeded(source rpc.SourceSummary) bool {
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

// CollectFault renders one fan-out-level failure the way decision faults
// spell it.
func CollectFault(err error) error {
	return fmt.Errorf("collect: %w", err)
}

// RejectUnsafeJSON refuses unsafe values without altering the protocol answer
// or its original bytes. Only delivered result answers undergo this check.
func RejectUnsafeJSON(emissions []pool.Emission) {
	for i := range emissions {
		response := &emissions[i].Response
		if response.Answer.Kind != rpc.AnswerResult || response.Err() != nil {
			continue
		}
		if err := jsonsafe.Validate(response.Answer.Result); err != nil {
			response.Answer.Interpretation = rpc.Interpretation{State: rpc.InterpretationRejected, Cause: fmt.Errorf("%w: %v", rpc.ErrMalformedResponse, err)}
		}
	}
}
