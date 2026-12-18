package adjudication

import (
	"bytes"
	"encoding/json"
	"fmt"
	"sort"

	"github.com/codermaybe/ethguard/rpc"
)

// cluster is one equivalence class of admissible answers: every source whose
// response normalizes to the same key.
type cluster struct {
	value    json.RawMessage
	evidence json.RawMessage
	sources  []rpc.SourceRef
}

type strictFunc struct {
	compareKind string
	checked     CheckedProcessor
}

func (f strictFunc) MethodRule() MethodRule {
	return MethodRule{Resolver: RuleResolverStrict, CompareKind: f.compareKind, KeySource: RuleKeyCanonicalBytes, Result: RuleResultCanonical}
}

// skippedAnswer records the cause that kept an observed source out of a cluster.
type skippedAnswer struct {
	source rpc.SourceRef
	err    error
}

// verdictsFromSources uses only facts produced by the actual interpretation
// loop. A source not classified before an internal abort remains unassessed.
func verdictsFromSources(obs []rpc.SourceSummary, supported, dissented map[string]struct{}, skipped []skippedAnswer) []SourceVerdict {
	unusable := make(map[string]skippedAnswer, len(skipped))
	for _, item := range skipped {
		unusable[item.source.ID] = item
	}
	verdicts := initialSourceVerdicts(obs)
	for i := range verdicts {
		v := &verdicts[i]
		switch {
		case containsSourceID(supported, v.Source.ID):
			v.Kind, v.Method = rpc.VerdictSupported, rpc.Interpretation{State: rpc.InterpretationValidated}
		case containsSourceID(dissented, v.Source.ID):
			v.Kind, v.Method = rpc.VerdictDissented, rpc.Interpretation{State: rpc.InterpretationValidated}
		default:
			if skip, exists := unusable[v.Source.ID]; exists {
				if SourceCause(obs[i], true) == nil {
					v.Kind, v.Method = rpc.VerdictUnusable, rpc.Interpretation{State: rpc.InterpretationExcluded, Cause: skip.err}
				} else {
					unavailableSourceVerdict(v, obs[i])
				}
			}
		}
	}
	sortSourceVerdicts(verdicts)
	return verdicts
}

// verdictsFromRanked is the cluster-set entry of the statement builder: the
// winning cluster's members supported, the losing clusters' dissented. An
// empty cluster set — the shape a failed clustering reports — classifies
// every source as unusable instead of panicking on the absent winner.
func verdictsFromRanked(obs []rpc.SourceSummary, ranked []cluster, skipped []skippedAnswer) []SourceVerdict {
	support, reject := rankedSupportReject(ranked)
	supported := make(map[string]struct{}, len(support))
	for _, source := range support {
		supported[source.ID] = struct{}{}
	}
	dissented := make(map[string]struct{}, len(reject))
	for _, source := range reject {
		dissented[source.ID] = struct{}{}
	}
	return verdictsFromSources(obs, supported, dissented, skipped)
}

func containsSourceID(set map[string]struct{}, id string) bool {
	_, ok := set[id]
	return ok
}

// adjudicationCore compares ranked clusters against the fixed basis, commits the
// winning value, and records each source's verdict from the saved facts.
func adjudicationCore(
	c Corroboration,
	direct bool,
	obs []rpc.SourceSummary,
	ranked []cluster,
	skipped []skippedAnswer,
	clusterErr error,
) (Outcome, error) {
	decision, err := evaluateStrict(c, direct, obs, ranked, clusterErr)
	if clusterErr != nil && decision.Adjudication.Reason == rpc.ReasonUnassessed {
		required := c.Required(len(obs))
		if direct {
			required = 1
		}
		decision.Adjudication = rankedAdjudication(len(obs), required, nil)
	}
	decision.Value = bytes.Clone(decision.Value)
	return judgment(decision, verdictsFromRanked(obs, ranked, skipped), err)
}

// ResolveCandidates concludes an already admitted, size-ranked candidate set.
// The caller owns identity comparison and deterministic tie/member order; this
// boundary owns the same strict/resource rules and outcome validation as Resolve.
// It neither interprets nor manufactures response material or provenance.
// The projected source facts and candidate member slices are independently owned.
func ResolveCandidates(c Corroboration, obs []rpc.SourceSummary, candidates []rpc.CandidateGroup) (Outcome, error) {
	obs = append([]rpc.SourceSummary(nil), obs...)
	fail := func(err error) (Outcome, error) {
		failed := UnassessedSources(obs)
		failed.Decision.Adjudication.Required = c.Required(len(obs))
		failed.Decision.Adjudication.Reason = rpc.ReasonInternalFailure
		return completeOutcome(failed, err, obs, nil)
	}
	ranked := make([]cluster, len(candidates))
	for i, candidate := range candidates {
		if len(candidate.Sources) == 0 || i > 0 && len(candidate.Sources) > len(candidates[i-1].Sources) {
			return fail(invalidOutcome("empty or unranked candidate group"))
		}
		ranked[i].sources = append([]rpc.SourceRef(nil), candidate.Sources...)
	}
	var skipped []skippedAnswer
	grouped := make(map[string]bool, len(obs))
	for _, candidate := range candidates {
		for _, source := range candidate.Sources {
			grouped[source.ID] = true
		}
	}
	for _, input := range obs {
		if err := input.Answer.Validate(input.Exchange); err != nil {
			return fail(invalidOutcome("invalid candidate source facts"))
		}
		cause := SourceCause(input, false)
		if grouped[input.Source.ID] != (cause == nil) {
			return fail(invalidOutcome("candidate coverage differs from admitted sources"))
		}
		if cause != nil {
			skipped = append(skipped, skippedAnswer{source: input.Source, err: cause})
		}
	}
	var clusterErr error
	if len(ranked) == 0 {
		clusterErr = noValidResponse("strict", len(obs))
	}
	outcome, err := adjudicationCore(c, false, obs, ranked, skipped, clusterErr)
	return completeOutcome(outcome, err, obs, nil)
}

// canonicalCore resolves clusters of already processed canonical values.
func (f canonicalEngine) canonicalCore(c Corroboration, cobs []SlotObservation) (Outcome, error) {
	ranked, skipped, err := rankCanonical(cobs, true)
	return adjudicationCore(c, false, slotSources(cobs), ranked, skipped, err)
}

func evaluateStrict(c Corroboration, direct bool, obs []rpc.SourceSummary, ranked []cluster, clusterErr error) (rpc.Decision, error) {
	if decision, err, handled := resourceAdjudication(c, direct, obs, ranked, clusterErr); handled {
		return decision, err
	}
	if clusterErr != nil {
		return rpc.Decision{}, clusterErr
	}
	if !direct {
		return c.adjudicate(len(obs), ranked, nil)
	}
	return strictAgreement(len(obs), ranked)
}

// strictAgreement implements decision 0006: every valid response must agree,
// and a lone response is Selected.
func strictAgreement(basis int, ranked []cluster) (rpc.Decision, error) {
	decision := winnerDecision(ranked, nil)
	decision.Adjudication = rankedAdjudication(basis, 1, ranked)
	decision.Adjudication.Reason = rpc.ReasonAccepted
	switch {
	case len(ranked) != 1:
		decision.Adjudication.Reason = rpc.ReasonConflictingCandidates
		return decision, fmt.Errorf("strict: %d disagreeing values: %w", len(ranked), rpc.ErrConflict)
	case len(ranked[0].sources) == 1:
		decision.Status = rpc.Selected // no corroboration, no Corroborated claim
	default:
		decision.Status = rpc.Corroborated
	}
	return decision, nil
}

// EvaluateCanonical is a pure support query over saved processing outcomes.
// It neither invokes method code nor clones a body, commits a result, emits
// evidence, or updates candidate ownership.
func (f canonicalEngine) evaluateCanonical(c Corroboration, cobs []SlotObservation) (rpc.Decision, error) {
	ranked, _, err := rankCanonical(cobs, false)
	return evaluateStrict(c, false, slotSources(cobs), ranked, err)
}

func rankCanonical(cobs []SlotObservation, material bool) ([]cluster, []skippedAnswer, error) {
	type group struct {
		body    *canonicalBody
		first   CanonicalResult
		sources []rpc.SourceRef
	}
	groups := make(map[candidateKey][]*group)
	var ordered []*group
	var skipped []skippedAnswer
	seen := make(map[string]int, len(cobs))
	for i, item := range cobs {
		id := item.Source.Source.ID
		if id == "" {
			return nil, skipped, missingIdentity("strict", "canonical observation", i)
		}
		if first, dup := seen[id]; dup {
			return nil, skipped, duplicateIdentity("strict", "canonical observation", id, first, i)
		}
		seen[id] = i
		if err := validateCanonicalSlot(item); err != nil {
			return nil, skipped, err
		}
		result := canonicalSlotValue(item)
		if result.isZero() {
			skipped = append(skipped, skippedAnswer{source: item.Source.Source, err: SourceCause(item.Source, false)})
			continue
		}
		body := result.body
		key := candidateKey{digest: body.digest, length: len(body.value)}
		var found *group
		for _, candidate := range groups[key] {
			if candidate.body == body || bytes.Equal(candidate.body.value, body.value) {
				found = candidate
				break
			}
		}
		if found == nil {
			found = &group{body: body, first: result}
			groups[key] = append(groups[key], found)
			ordered = append(ordered, found)
		}
		found.sources = append(found.sources, item.Source.Source)
	}
	if len(ordered) == 0 {
		return nil, skipped, noValidResponse("strict", len(cobs))
	}
	sort.Slice(ordered, func(i, j int) bool {
		if len(ordered[i].sources) != len(ordered[j].sources) {
			return len(ordered[i].sources) > len(ordered[j].sources)
		}
		return bytes.Compare(ordered[i].body.value, ordered[j].body.value) < 0
	})
	ranked := make([]cluster, len(ordered))
	for i, group := range ordered {
		ranked[i].sources = group.sources
		if material {
			ranked[i].value = group.body.value
			// Provenance remains the first member's; never a later donor's.
			ranked[i].evidence = json.RawMessage(group.first.evidence)
		}
	}
	return ranked, skipped, nil
}
