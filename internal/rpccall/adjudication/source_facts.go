package adjudication

import (
	"context"
	"errors"

	"github.com/codermaybe/ethguard/internal/sources/transport"
	"github.com/codermaybe/ethguard/rpc"
)

// SourceFacts projects material-bearing input after its owner has checked the
// Response contract. The projection borrows immutable causes and owns no body.
func SourceFacts(item rpc.Observation) rpc.SourceSummary {
	a := item.Response.Answer
	return rpc.SourceSummary{Attempted: item.Attempted, Source: item.Source, Exchange: item.Response.Exchange,
		Answer: rpc.AnswerSummary{Kind: a.Kind, Cause: a.Cause, Interpretation: a.Interpretation}}
}

func sourceFacts(items []rpc.Observation) []rpc.SourceSummary {
	facts := make([]rpc.SourceSummary, len(items))
	for i, item := range items {
		facts[i] = SourceFacts(item)
	}
	return facts
}

// SourceCause projects a saved refusal without requiring released material.
// Protocol errors become candidates only for an explicitly opted-in resolver.
// Passing false also gives the final health/diagnostic cause of a source.
func SourceCause(source rpc.SourceSummary, includeProtocolError bool) error {
	a := source.Answer
	if err := a.Validate(source.Exchange); err != nil {
		return err
	}
	if source.Exchange.Cause != nil {
		return source.Exchange.Cause
	}
	if a.Interpretation.Cause != nil {
		return a.Interpretation.Cause
	}
	if a.Kind == rpc.AnswerResult || includeProtocolError && a.Kind == rpc.AnswerProtocolError {
		return nil
	}
	if a.Cause != nil {
		return a.Cause
	}
	return rpc.ErrNoResponse
}

// SourceResourceCause borrows the authoritative local resource refusal. A
// protocol answer, upstream HTTP failure, cancellation or internal contract
// failure cannot become an unknown resource vote merely by wrapping a cause.
func SourceResourceCause(source rpc.SourceSummary) error {
	// Protocol-error causes belong to the upstream answer. Only an exchange
	// refusal or an actual local interpretation can leave resource-unknown work.
	if source.Exchange.Cause == nil && source.Answer.Interpretation.Cause == nil {
		return nil
	}
	cause := SourceCause(source, false)
	if source.Answer.Interpretation.State == rpc.InterpretationInternalFailure ||
		errors.Is(cause, rpc.ErrInvalidCanonicalResult) || errors.Is(cause, rpc.ErrInvalidOutcome) ||
		errors.Is(cause, context.Canceled) || errors.Is(cause, context.DeadlineExceeded) ||
		errors.Is(cause, rpc.ErrDecisionComplete) || errors.Is(cause, transport.ErrBoundedReadUnsupported) || source.Exchange.HTTPStatus >= 400 {
		return nil
	}
	if errors.Is(cause, rpc.ErrMemoryBudget) {
		return cause
	}
	return nil
}
