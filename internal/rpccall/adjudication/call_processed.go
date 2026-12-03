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
	Source rpc.SourceSummary
	Result *CallResult
}

// ProcessCall records ordinary source refusals in Interpretation. Internal
// contract failures remain explicitly internal, never a provider rejection.
// The compact success view may be installed only after same-source Bind ends.
func (p callRevertFunc) ProcessCall(item rpc.Observation) CallObservation {
	out := CallObservation{Source: SourceFacts(item)}
	if err := item.Response.Validate(); err != nil && !errors.Is(err, rpc.ErrNoResponse) {
		out.Source.Answer.Interpretation = rpc.Interpretation{State: rpc.InterpretationInternalFailure, Cause: fmt.Errorf("%w: invalid source response: %w", rpc.ErrInvalidOutcome, err)}
		return out
	}
	answer, cause, err := p.processCall(item)
	if err != nil {
		if errors.Is(err, rpc.ErrInvalidCanonicalResult) || errors.Is(err, rpc.ErrInvalidOutcome) {
			out.Source.Answer.Interpretation = rpc.Interpretation{State: rpc.InterpretationInternalFailure, Cause: err}
		} else {
			verdict := verdictsFromSources([]rpc.SourceSummary{SourceFacts(item)}, nil, nil, []skippedAnswer{{source: item.Source, cause: cause, err: err}})[0]
			out.Source.Answer.Interpretation = verdict.Method
		}
		return out
	}
	out.Result = &answer.CallResult
	out.Source.Answer.Interpretation = rpc.Interpretation{State: rpc.InterpretationValidated}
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
	return completeSourceOutcome(obs, decision, verdicts, err)
}

func savedCallInputs(items []CallObservation) ([]rpc.SourceSummary, []callAnswer, []skippedAnswer, error) {
	obs := make([]rpc.SourceSummary, len(items))
	for i, item := range items {
		obs[i] = item.Source
	}
	var admitted []callAnswer
	var skipped []skippedAnswer
	seen := make(map[string]int, len(items))
	for i, item := range items {
		source := item.Source.Source
		if source.ID == "" {
			return obs, admitted, skipped, missingIdentity("call", "observation", i)
		}
		if first, duplicate := seen[source.ID]; duplicate {
			return obs, admitted, skipped, duplicateIdentity("call", "observation", source.ID, first, i)
		}
		seen[source.ID] = i
		response := item.Source
		cause := SourceCause(response, true)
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
