package adjudication

import (
	"bytes"
	"encoding/json"
	"math/big"
	"sort"

	"github.com/codermaybe/ethguard/rpc"
)

// medianFunc uses checked numeric keys for robust selection of
// variable results: values with no single true answer (gas prices, fee
// estimates) are resolved to the fleet's lower median instead of being voted
// into agreement.
//
// The normalized form must be a base-10 integer string, which the shared hex
// quantity normalizers produce. Resolution never claims Corroborated — agreeing
// on a moving value at one instant is coincidence, not corroboration of a
// deterministic truth — so every median decision is Selected at best. The
// choice resists manipulation the same way the tip gate does: dragging the
// median requires buying more than half of the fleet, and outliers stay on
// Reject as spread evidence.
type medianFunc struct {
	canonical bool
	checked   CheckedProcessor
}

// MethodRule reports median resolution. Median's contract is a base-10
// integer key, so the coarse class is quantity. This method does not
// participate in request handling.
func (f medianFunc) MethodRule() MethodRule {
	return MethodRule{Resolver: RuleResolverMedian, CompareKind: RuleCompareQuantity, Result: resultRule(f.canonical)}
}

type medianSample struct {
	source    rpc.SourceRef
	value     *big.Int
	raw       json.RawMessage
	evidence  json.RawMessage
	canonical json.RawMessage
}

func (f medianFunc) resolveSamples(obs []rpc.SourceSummary, samples []medianSample, verdicts []SourceVerdict, refusals localRefusals, material bool) (Outcome, error) {
	decision := rpc.Decision{Adjudication: rpc.Adjudication{Basis: len(obs), Required: 1, Reason: rpc.ReasonNoCandidate}}
	if len(samples) == 0 {
		if refusals.internal != nil {
			decision.Adjudication.Reason = rpc.ReasonInternalFailure
			return completeSourceOutcome(obs, decision, verdicts, refusals.internal)
		}
		if len(refusals.causes) > 0 {
			decision.Adjudication.Reason = rpc.ReasonResourceLimit
			return completeSourceOutcome(obs, decision, verdicts, refusals.err())
		}
		return completeSourceOutcome(obs, decision, verdicts, noValidResponse("median", len(obs)))
	}

	// Keep equal-valued samples in pool order. When the median value has
	// multiple raw spellings, the first source's spelling is the deterministic
	// winner rather than an artifact of an unstable sort. A canonical encoder
	// replaces that spelling in Value and still records this person.
	sort.SliceStable(samples, func(i, j int) bool { return samples[i].value.Cmp(samples[j].value) < 0 })
	medianValue := samples[(len(samples)-1)/2].value // lower median: never above the middle
	equal := make([]representativeCandidate, 0, len(samples))
	for _, candidate := range samples {
		if candidate.value.Cmp(medianValue) == 0 {
			equal = append(equal, representativeCandidate{
				source:    candidate.source,
				value:     candidate.raw,
				evidence:  candidate.evidence,
				canonical: candidate.canonical,
			})
		}
	}
	for _, s := range samples {
		if s.value.Cmp(medianValue) == 0 {
			decision.Support = append(decision.Support, s.source)
		} else {
			decision.Reject = append(decision.Reject, s.source)
		}
	}
	groups := make(map[string][]rpc.SourceRef)
	for _, sample := range samples {
		groups[sample.value.String()] = append(groups[sample.value.String()], sample.source)
	}
	keys := make([]string, 0, len(groups))
	for key := range groups {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		decision.Adjudication.Candidates = append(decision.Adjudication.Candidates, rpc.CandidateGroup{Sources: groups[key]})
	}
	decision.Adjudication.Reason = rpc.ReasonAccepted
	applyCandidateVerdicts(verdicts, decision.Support, decision.Reject)
	// Check the known median cluster's encoding before resource stability,
	// without copying any candidate body into a prospective delivery.
	var canonical []json.RawMessage
	if f.canonical {
		canonical = make([]json.RawMessage, len(equal))
		for i, candidate := range equal {
			canonical[i] = candidate.canonical
		}
		if err := checkCanonical(canonical); err != nil {
			if material && len(refusals.causes) == 0 && refusals.internal == nil {
				// Preserve the ordinary failed-encoding evidence contract.
				decision.Representative = equal[0].source
				decision.Provenance = bytes.Clone(equal[0].evidence)
			}
			decision.Adjudication.Reason = rpc.ReasonInternalFailure
			decision.Faults = append(decision.Faults, err)
			return completeSourceOutcome(obs, decision, verdicts, err)
		}
	}
	if refusals.internal != nil {
		decision.Adjudication.Reason = rpc.ReasonInternalFailure
		return completeSourceOutcome(obs, decision, verdicts, refusals.internal)
	}
	local := len(refusals.causes)
	if local > 0 {
		// Unknowns may add any signed integer or no admissible sample. The
		// all-low/all-high completions bound every such subset. Check k<=L
		// first: Go division truncates negative indices toward zero.
		k := len(samples)
		if k <= local || samples[(k-local-1)/2].value.Cmp(samples[(k+local-1)/2].value) != 0 {
			decision.Adjudication.Reason = rpc.ReasonResourceLimit
			return completeSourceOutcome(obs, decision, verdicts, refusals.err())
		}
	}
	decision.Status = rpc.Selected
	if material {
		rep := equal[0]
		decision.Provenance, decision.Representative = bytes.Clone(rep.evidence), rep.source
		if len(canonical) > 0 {
			decision.Value = bytes.Clone(canonical[0])
		} else {
			decision.Value = bytes.Clone(rep.value)
		}
	}
	return completeSourceOutcome(obs, decision, verdicts, nil)
}
