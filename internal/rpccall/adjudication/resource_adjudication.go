package adjudication

import (
	"errors"
	"fmt"

	"github.com/codermaybe/ethguard/rpc"
)

// localRefusals borrows causes and counts terminal local unknowns. It owns no
// response material; a representative can only come from admitted answers.
type localRefusals struct {
	causes   []error
	internal error
}

func resourceRefusals(obs []rpc.SourceSummary, skipped []skippedAnswer) localRefusals {
	// Only raw processing failures need a temporary index. Saved-input queries
	// consume each summary directly without allocating a second source table.
	var processed map[string]rpc.Interpretation
	for _, skip := range skipped {
		if skip.cause != "response" {
			if processed == nil {
				processed = make(map[string]rpc.Interpretation)
			}
			verdict := SourceVerdict{}
			rejectVerdict(&verdict, skip.err)
			processed[skip.source.ID] = verdict.Method
		}
	}
	var result localRefusals
	for _, source := range obs {
		if method, ok := processed[source.Source.ID]; ok {
			source.Answer.Interpretation = method
		}
		result.observe(source)
	}
	return result
}

// sourceLocalRefusal reads only existing exchange and interpretation facts.
func sourceLocalRefusal(source rpc.SourceSummary) (resource, internal error) {
	cause := SourceCause(source, false)
	localCause := source.Exchange.Cause != nil || source.Answer.Interpretation.Cause != nil
	if source.Answer.Interpretation.State == rpc.InterpretationInternalFailure || localCause && (errors.Is(cause, rpc.ErrInvalidCanonicalResult) || errors.Is(cause, rpc.ErrInvalidOutcome)) {
		return nil, cause
	}
	return SourceResourceCause(source), nil
}

func (r *localRefusals) observe(source rpc.SourceSummary) {
	resource, internal := sourceLocalRefusal(source)
	if r.internal == nil {
		r.internal = internal
	}
	if resource != nil {
		r.causes = append(r.causes, resource)
	}
}

// resourceConclusion is shared by Strict and eth_call execution. Unassessed
// means the original resolver rule is sufficient. Known failures remain
// authoritative only when local unknowns cannot change the method's conclusion.
func resourceConclusion(c Corroboration, direct bool, required, groups, winner, local int) rpc.DecisionReason {
	if local == 0 {
		return rpc.ReasonUnassessed
	}
	conflict := groups > 1 && (direct || c.Mode == rpc.CorroborationUnanimity || winner+local < required)
	if conflict && c.Mode != rpc.CorroborationForwarded {
		return rpc.ReasonConflictingCandidates
	}
	if !direct && c.Mode != rpc.CorroborationUnanimity && winner >= required {
		return rpc.ReasonUnassessed
	}
	return rpc.ReasonResourceLimit
}

func (r localRefusals) err() error {
	cause := r.causes[0]
	if len(r.causes) > 1 {
		cause = errors.Join(r.causes...)
	}
	return fmt.Errorf("locally unavailable observations may change the result: %w", cause)
}

// resourceAdjudication protects the method's conclusion against observations
// lost locally. It is shared by final resolution and saved-input evaluation;
// it never commits a body or constructs provenance.
func resourceAdjudication(c Corroboration, direct bool, obs []rpc.SourceSummary, ranked []cluster, skipped []skippedAnswer, clusterErr error) (rpc.Decision, error, bool) {
	required := c.Required(len(obs))
	if direct || c.Mode == rpc.CorroborationForwarded {
		required = 1
	}
	if clusterErr != nil && !errors.Is(clusterErr, rpc.ErrNoValidResponse) {
		return resourceDecision(obs, ranked, required), clusterErr, true
	}
	refusals := resourceRefusals(obs, skipped)
	if refusals.internal != nil {
		decision := resourceDecision(obs, ranked, required)
		decision.Adjudication.Reason = rpc.ReasonInternalFailure
		return decision, refusals.internal, true
	}
	winner := 0
	if len(ranked) > 0 {
		winner = len(ranked[0].sources)
	}
	reason := resourceConclusion(c, direct, required, len(ranked), winner, len(refusals.causes))
	if reason == rpc.ReasonUnassessed {
		return rpc.Decision{}, nil, false
	}
	decision := resourceDecision(obs, ranked, required)
	decision.Adjudication.Reason = reason
	if reason == rpc.ReasonConflictingCandidates {
		return decision, fmt.Errorf("strict: known candidate split cannot be repaired: %w", rpc.ErrConflict), true
	}
	return decision, refusals.err(), true
}

// resourceDecision retains candidate judgments without allocating delivery material.
func resourceDecision(obs []rpc.SourceSummary, ranked []cluster, required int) rpc.Decision {
	decision := rpc.Decision{Adjudication: rankedAdjudication(len(obs), required, ranked)}
	if len(ranked) > 0 {
		decision.Representative = ranked[0].sources[0]
		decision.Support = ranked[0].sources
		for _, group := range ranked[1:] {
			decision.Reject = append(decision.Reject, group.sources...)
		}
	}
	return decision
}
