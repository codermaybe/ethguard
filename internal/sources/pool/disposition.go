package pool

import (
	"context"
	"errors"
	"fmt"

	upstream "github.com/codermaybe/ethguard/internal/sources/transport"
	"github.com/codermaybe/ethguard/rpc"
)

// checkedTransportResponse owns the complete adapter handoff. An impossible
// Response is internal data corruption, not a provider's malformed JSON answer.
// Discard its inconsistent payload instead of letting downstream summaries
// erase the defect or Response.Err replace the internal cause with a bare one.
func checkedTransportResponse(response rpc.Response) rpc.Response {
	if err := response.Validate(); err != nil && !errors.Is(err, rpc.ErrNoResponse) {
		cause := errors.Join(fmt.Errorf("%w: transport response: %w", rpc.ErrInvalidOutcome, err), response.Exchange.Cause, response.Answer.Cause, response.Answer.Interpretation.Cause)
		exchange := response.Exchange
		exchange.Cause = cause
		failed := rpc.Response{Exchange: exchange}
		if failed.Validate() != nil {
			failed.Exchange = rpc.Exchange{Cause: cause}
		}
		return failed
	}
	return response
}

// ProcessingWaitCanceled identifies cancellation before a completed Result
// received its first processing permit. Ordinary method cancellation retains
// its historical transport health. This is an internal ownership fact, not a
// replacement for the original context cause or an upstream failure.
func ProcessingWaitCanceled(cause error) error {
	if !errors.Is(cause, context.Canceled) && !errors.Is(cause, context.DeadlineExceeded) {
		return cause
	}
	return &processingWaitCanceled{cause: cause}
}

type processingWaitCanceled struct{ cause error }

func (*processingWaitCanceled) Error() string   { return "processing permit wait canceled" }
func (e *processingWaitCanceled) Unwrap() error { return e.cause }

// IsProcessingWaitCanceled reports the internal marker used when a completed
// response lost its first processing permit to cancellation. The marker is a
// source-side ownership fact and must not be rewritten as decision completion.
func IsProcessingWaitCanceled(cause error) bool {
	var canceled *processingWaitCanceled
	return errors.As(cause, &canceled)
}

func isProcessingWaitCanceled(cause error) bool {
	return IsProcessingWaitCanceled(cause)
}

func internalResponseCause(err error) bool {
	return errors.Is(err, rpc.ErrInvalidCanonicalResult) || errors.Is(err, rpc.ErrInvalidOutcome) || errors.Is(err, rpc.ErrInvalidResponseState)
}

// SourceDisposition is the single operational projection of source facts.
// HealthDelta is -1 (failure), 0 (neutral), or +1 (healthy exchange).
// VoteEligible means the answer may enter a method's declared value domain;
// it does not grant support or opt a method into protocol-error voting.
type SourceDisposition struct {
	Retryable     bool
	HealthDelta   int
	VoteEligible  bool
	LocalExcluded bool
}

// Disposition retains exchange/answer facts and makes no method decisions.
// Context errors are frozen by the caller at the accounting boundary, so a
// later cancellation cannot rewrite an already completed healthy exchange.
func Disposition(response rpc.Response, callerErr, taskErr error) SourceDisposition {
	if err := response.Validate(); err != nil {
		response = rpc.Response{Exchange: rpc.Exchange{Cause: err}}
	}
	summary := rpc.AnswerSummary{Kind: response.Answer.Kind, Cause: response.Answer.Cause, Interpretation: response.Answer.Interpretation}
	return DispositionFacts(response.Exchange, summary, callerErr, taskErr)
}

// DispositionFacts projects payload-free facts after the body has been released.
// It is also the authority for deferred accounting at the frozen completion point.
func DispositionFacts(exchange rpc.Exchange, answer rpc.AnswerSummary, callerErr, taskErr error) SourceDisposition {
	validationErr := answer.Validate(exchange)
	err := validationErr
	if err == nil {
		err = exchange.Cause
	}
	if err == nil {
		err = answer.Interpretation.Cause
	}
	if err == nil {
		err = answer.Cause
	}
	method := answer.Interpretation
	local := errors.Is(err, rpc.ErrMemoryBudget) && exchange.HTTPStatus < 400
	capability := errors.Is(err, upstream.ErrBoundedReadUnsupported)
	completed := errors.Is(err, rpc.ErrDecisionComplete)
	// Invalid Response state is an adapter handoff defect, not malformed
	// upstream JSON (which transports report through a valid AnswerInvalid).
	internal := method.State == rpc.InterpretationInternalFailure || internalResponseCause(err)
	result := SourceDisposition{LocalExcluded: local || capability || completed}
	methodCanceled := method.State == rpc.InterpretationUnassessed && isProcessingWaitCanceled(method.Cause)
	completedHealthy := exchange.Progress == rpc.ExchangeCompleted && exchange.Cause == nil && exchange.HTTPStatus < 400 && answer.Kind == rpc.AnswerResult
	if local || capability || completed || internal || methodCanceled && completedHealthy {
		return result
	}
	result.VoteEligible = validationErr == nil && exchange.Cause == nil && method.Cause == nil && (answer.Kind == rpc.AnswerResult || answer.Kind == rpc.AnswerProtocolError) && method.State != rpc.InterpretationExcluded
	result.Retryable = callerErr == nil && !errors.Is(err, ErrClosed) && !errors.Is(err, ErrChainIDMismatch) && !errors.Is(err, ErrSourceGated) && (answer.Kind == rpc.AnswerUnassessed || exchange.HTTPStatus == 429 || exchange.HTTPStatus >= 500)
	// Candidate selection cannot turn a legal protocol answer into an upstream
	// failure. Health keeps the original exchange/protocol cause; only an
	// explicitly malformed successful body refines that completed exchange.
	healthCause := validationErr
	if healthCause == nil {
		healthCause = exchange.Cause
	}
	if healthCause == nil {
		healthCause = answer.Cause
	}
	if healthCause == nil && errors.Is(method.Cause, rpc.ErrMalformedResponse) {
		healthCause = method.Cause
	}
	if healthCause == nil && answer.Kind == rpc.AnswerUnassessed {
		healthCause = rpc.ErrNoResponse
	}
	if isHealthyRPCResponse(healthCause) {
		result.HealthDelta = 1
		return result
	}
	if callerErr == nil && !errors.Is(healthCause, ErrClosed) && !errors.Is(healthCause, errWaitingForDial) && !(errors.Is(healthCause, context.Canceled) && errors.Is(taskErr, context.Canceled)) {
		result.HealthDelta = -1
	}
	return result
}
