package adjudication

import (
	"encoding/json"
	"errors"
	"fmt"

	"github.com/codermaybe/ethguard/rpc"
)

// ResolveLocalObservation resolves one observation set as a node-local
// pending observation (decision 0035): the first source with a normalizable
// answer stands with Selected status and its source as Support — unanimous
// agreement stays Selected, because agreement over pending state is
// coincidence of independent node views, not corroboration of a
// deterministic truth. No usable source fails Unknown with
// ErrNoValidResponse.
//
// The policy argument is the method's resolver value: normalization and the
// canonical encoder are the resolver's own, and the value domain includes
// structured RPC error bodies only when the resolver opted in. The plan
// selects this entry for its pending-local route.
func ResolveLocalObservation(normalize func(json.RawMessage) (string, error), policy Resolver, obs []rpc.Observation) (Outcome, error) {
	return resolveLocal(normalize, policy, obs, true)
}

func resolveLocal(normalize func(json.RawMessage) (string, error), policy Resolver, obs []rpc.Observation, pending bool) (Outcome, error) {
	includeProtocol := false
	if provider, ok := policy.(RPCErrorResolver); ok {
		includeProtocol = provider.IncludeRPCError()
	}
	verdicts := initialVerdicts(obs)
	decision := rpc.Decision{Adjudication: rpc.Adjudication{Basis: len(obs), Required: 1, Reason: rpc.ReasonNoCandidate}}
	for i, item := range obs {
		v := &verdicts[i]
		value, candidateErr := item.Response.Candidate(includeProtocol)
		if candidateErr != nil {
			if item.Response.CandidateErr(true) == nil {
				v.Kind, v.Method = rpc.VerdictUnusable, rpc.Interpretation{State: rpc.InterpretationExcluded, Cause: candidateErr}
			} else {
				unavailableVerdict(v, item.Response)
			}
			if reason, cause := localRefusal(SourceFacts(item)); cause != nil {
				decision.Adjudication.Reason = reason
				return completeOutcome(obs, decision, verdicts, cause)
			}
			continue
		}
		if _, err := normalize(value); err != nil {
			rejectVerdict(v, err)
			if reason, cause := localRefusal(v.Summary(item.Response)); cause != nil {
				decision.Adjudication.Reason = reason
				return completeOutcome(obs, decision, verdicts, cause)
			}
			continue
		}
		if canonical, err := CanonicalOf(policy, value); err == nil {
			value = canonical
		} else if !errors.Is(err, rpc.ErrNotCanonicalScalar) {
			rejectVerdict(v, err)
			if reason, _ := localRefusal(v.Summary(item.Response)); reason != rpc.ReasonUnassessed {
				decision.Adjudication.Reason = reason
			}
			return completeOutcome(obs, decision, verdicts, fmt.Errorf("local encode: %w", err))
		}
		v.Kind, v.Method = rpc.VerdictSupported, rpc.Interpretation{State: rpc.InterpretationValidated}
		decision.Status, decision.Value, decision.Support = rpc.Selected, value, []rpc.SourceRef{item.Source}
		decision.Adjudication.Reason = rpc.ReasonAccepted
		decision.Adjudication.Candidates = []rpc.CandidateGroup{{Sources: decision.Support}}
		if pending {
			decision.Provenance = append(json.RawMessage(nil), item.Evidence...)
		}
		return completeOutcome(obs, decision, verdicts, nil)
	}
	return completeOutcome(obs, decision, verdicts, noValidResponse("local", len(obs)))
}

// localRefusal protects the first-usable selection using only a visited source's
// actual facts. Later sources are not normalized or encoded for this query.
func localRefusal(source rpc.SourceSummary) (rpc.DecisionReason, error) {
	resource, internal := sourceLocalRefusal(source)
	if internal != nil {
		return rpc.ReasonInternalFailure, internal
	}
	if resource != nil {
		return rpc.ReasonResourceLimit, resource
	}
	return rpc.ReasonUnassessed, nil
}
