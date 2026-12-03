package adjudication

import (
	"errors"
	"fmt"

	"github.com/codermaybe/ethguard/rpc"
)

// ProcessedCallResolver is eth_call's optional saved-input seam. Processing
// belongs to the receiving coordinator; EvaluateCall and ResolveCall never
// invoke a normalizer or encoder. Standalone Resolver entry points remain valid.
type ProcessedCallResolver interface {
	ProcessCall(rpc.Observation) CallObservation
	EvaluateCall(Corroboration, []CallObservation) (rpc.Decision, error)
	ResolveCall(Corroboration, []CallObservation) (Outcome, error)
}

// CallObservation is a temporary read-only view of one member slot. The slot
// owns source/response facts; Result contains only the saved method facts.
// A nil Result denotes an unavailable, rejected, or not-yet-processed member.
type CallObservation struct {
	Observation rpc.Observation
	Result      *CallResult
}

// ProcessCall records ordinary source refusals in Interpretation. Internal
// contract failures remain explicitly internal, never a provider rejection.
// The compact success view may be installed only after same-source Bind ends.
func (p callRevertFunc) ProcessCall(item rpc.Observation) CallObservation {
	out := CallObservation{Observation: item}
	answer, cause, err := p.processCall(item)
	if err != nil {
		if errors.Is(err, rpc.ErrInvalidCanonicalResult) || errors.Is(err, rpc.ErrInvalidOutcome) {
			out.Observation.Response.Answer.Interpretation = rpc.Interpretation{State: rpc.InterpretationInternalFailure, Cause: err}
		} else {
			verdict := verdictsFromSources([]rpc.Observation{item}, nil, nil, []skippedAnswer{{source: item.Source, cause: cause, err: err}})[0]
			out.Observation.Response.Answer.Interpretation = verdict.Method
		}
		return out
	}
	out.Result = &answer.CallResult
	out.Observation.Response.Answer.Interpretation = rpc.Interpretation{State: rpc.InterpretationValidated}
	if item.Response.Answer.Kind == rpc.AnswerResult {
		out.Observation.Response.Answer.Result = answer.value
	}
	out.Observation.Evidence = nil
	return out
}

func (p callRevertFunc) EvaluateCall(c Corroboration, items []CallObservation) (rpc.Decision, error) {
	obs, admitted, skipped, err := savedCallInputs(items)
	decision, _, err := p.adjudicateSaved(c, false, obs, admitted, skipped, err, false)
	return decision, err
}

func (p callRevertFunc) ResolveCall(c Corroboration, items []CallObservation) (Outcome, error) {
	obs, admitted, skipped, err := savedCallInputs(items)
	decision, verdicts, err := p.adjudicateSaved(c, false, obs, admitted, skipped, err, true)
	return completeOutcome(obs, decision, verdicts, err)
}

func savedCallInputs(items []CallObservation) ([]rpc.Observation, []callAnswer, []skippedAnswer, error) {
	obs := make([]rpc.Observation, len(items))
	for i, item := range items {
		obs[i] = item.Observation
	}
	var admitted []callAnswer
	var skipped []skippedAnswer
	seen := make(map[string]int, len(items))
	for i, item := range items {
		source := item.Observation.Source
		if source.ID == "" {
			return obs, admitted, skipped, missingIdentity("call", "observation", i)
		}
		if first, duplicate := seen[source.ID]; duplicate {
			return obs, admitted, skipped, duplicateIdentity("call", "observation", source.ID, first, i)
		}
		seen[source.ID] = i
		response := item.Observation.Response
		cause := savedCallCause(response)
		if response.Answer.Interpretation.State == rpc.InterpretationInternalFailure {
			return obs, admitted, skipped, cause
		}
		if cause != nil {
			if item.Result != nil {
				return obs, admitted, skipped, fmt.Errorf("failed call observation %q carries processed facts: %w", source.ID, rpc.ErrInvalidCanonicalResult)
			}
			skipped = append(skipped, skippedAnswer{source: source, cause: "response", err: cause})
			continue
		}
		if item.Result == nil {
			return obs, admitted, skipped, fmt.Errorf("successful call observation %q has no processed facts: %w", source.ID, rpc.ErrInvalidCanonicalResult)
		}
		admitted = append(admitted, callAnswer{source: source, CallResult: *item.Result})
	}
	return obs, admitted, skipped, nil
}

// Read only facts after slot compaction; RPC errors can be admitted execution
// observations, so their protocol Cause is not itself a processing refusal.
func savedCallCause(response rpc.Response) error {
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
	if answer.Kind != rpc.AnswerResult && answer.Kind != rpc.AnswerProtocolError {
		if answer.Cause != nil {
			return answer.Cause
		}
		return rpc.ErrNoResponse
	}
	return nil
}
