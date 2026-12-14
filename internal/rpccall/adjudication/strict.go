package adjudication

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"sort"
	"strings"

	"github.com/codermaybe/ethguard/rpc"
)

// cluster is one equivalence class of admissible answers: every source whose
// response normalizes to the same key.
type cluster struct {
	key       string
	value     json.RawMessage
	evidence  json.RawMessage
	sources   []rpc.SourceRef
	canonical []json.RawMessage
}

type strictFunc struct {
	canonical       bool
	canonicalKey    bool
	corroboration   *Corroboration
	includeRPCError bool
	compareKind     string
	checked         CheckedProcessor
}

func (f strictFunc) MethodRule() MethodRule {
	return MethodRule{Resolver: RuleResolverStrict, CompareKind: f.compareKind, KeySource: f.keySource(), Result: resultRule(f.canonical)}
}

func (f strictFunc) keySource() string {
	if f.canonicalKey {
		return RuleKeyCanonicalBytes
	}
	return RuleKeyNormalizer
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
	obs []rpc.SourceSummary,
	ranked []cluster,
	skipped []skippedAnswer,
	clusterErr error,
	commit func(rpc.Decision, error, []cluster) (rpc.Decision, error),
) (rpc.Decision, []SourceVerdict, error) {
	if decision, err, handled := resourceAdjudication(c, false, obs, ranked, clusterErr); handled {
		return decision, verdictsFromRanked(obs, ranked, skipped), err
	}
	if clusterErr != nil {
		return rpc.Decision{Status: rpc.Unknown, Adjudication: rankedAdjudication(len(obs), c.Required(len(obs)), nil), Faults: nil}, verdictsFromRanked(obs, nil, skipped), clusterErr
	}
	decision, err := c.adjudicate(len(obs), ranked, nil)
	decision, err = commit(decision, err, ranked)
	return decision, verdictsFromRanked(obs, ranked, skipped), err
}

// canonicalCore resolves clusters of already processed canonical values.
func (f canonicalEngine) canonicalCore(c Corroboration, cobs []SlotObservation) (Outcome, error) {
	obs := observationsOfCanonical(cobs)
	ranked, skipped, err := clusterCanonical(cobs)
	decision, verdicts, err := adjudicationCore(c, obs, ranked, skipped, err, func(decision rpc.Decision, err error, ranked []cluster) (rpc.Decision, error) {
		// Group membership already requires exact canonical byte equality.
		// Only the delivered winner gets a new body; losers remain borrowed.
		decision.Value = bytes.Clone(ranked[0].value)
		return decision, err
	})
	return completeSourceOutcome(obs, decision, verdicts, err)
}

func observationsOfCanonical(cobs []SlotObservation) []rpc.SourceSummary {
	obs := make([]rpc.SourceSummary, len(cobs))
	for i, item := range cobs {
		obs[i] = item.Source
	}
	return obs
}

// strictAgreement implements decision 0006: every valid response must agree,
// and a lone response is Selected.
func strictAgreement(obs []rpc.SourceSummary, ranked []cluster, skipped []skippedAnswer, clusterErr error, commit func(rpc.Decision, error, []cluster) (rpc.Decision, error)) (rpc.Decision, []SourceVerdict, error) {
	if decision, err, handled := resourceAdjudication(Corroboration{}, true, obs, ranked, clusterErr); handled {
		return decision, verdictsFromRanked(obs, ranked, skipped), err
	}
	if clusterErr != nil {
		return rpc.Decision{Adjudication: rankedAdjudication(len(obs), 1, nil)}, verdictsFromRanked(obs, nil, skipped), clusterErr
	}
	winner := ranked[0]
	decision := winnerDecision(ranked, nil)
	decision.Adjudication = rankedAdjudication(len(obs), 1, ranked)
	decision.Adjudication.Reason = rpc.ReasonAccepted
	var ret error
	switch {
	case len(ranked) != 1:
		decision.Adjudication.Reason = rpc.ReasonConflictingCandidates
		ret = fmt.Errorf("strict: %d disagreeing values: %w", len(ranked), rpc.ErrConflict)
	case len(winner.sources) == 1:
		decision.Status = rpc.Selected // no corroboration, no Corroborated claim
	default:
		decision.Status = rpc.Corroborated
	}
	decision, ret = commit(decision, ret, ranked)
	return decision, verdictsFromRanked(obs, ranked, skipped), ret
}

// commitProcessed checks consistency when a checked key can group different
// canonical bodies. Rejected clusters contribute diagnostics only.
func commitProcessed(decision rpc.Decision, err error, ranked []cluster) (rpc.Decision, error) {
	for _, rejected := range ranked[1:] {
		if cerr := checkCanonical(rejected.canonical); cerr != nil {
			decision.Faults = append(decision.Faults, fmt.Errorf("rejected cluster: %w", encodingDiagnostic(rejected, cerr)))
		}
	}
	winner := ranked[0]
	committed, cerr := CommitCanonical(winner.canonical)
	if cerr != nil {
		decision.Status = rpc.Unknown
		decision.Value = nil
		decision.Faults = append(decision.Faults, encodingDiagnostic(winner, cerr))
		return decision, cerr
	}
	decision.Value = committed
	return decision, err
}

// encodingDiagnostic runs only for an inconsistent cluster. It summarizes
// the already encoded bytes without copying payloads or interpreting sources.
func encodingDiagnostic(cl cluster, err error) error {
	parts := make([]string, len(cl.sources))
	for i, source := range cl.sources {
		encoded := cl.canonical[i]
		digest := sha256.Sum256(encoded)
		parts[i] = fmt.Sprintf("source %q canonical length %d sha256 %x", source.ID, len(encoded), digest)
	}
	return fmt.Errorf("%w; encodings: %s", err, strings.Join(parts, "; "))
}

// clusterCanonical groups canonical result bodies and retains their delivery bytes.
func clusterCanonical(cobs []SlotObservation) ([]cluster, []skippedAnswer, error) {
	return rankCanonical(cobs, true)
}

// EvaluateCanonical is a pure support query over saved processing outcomes.
// It neither invokes method code nor clones a body, commits a result, emits
// evidence, or updates candidate ownership.
func (f canonicalEngine) evaluateCanonical(c Corroboration, cobs []SlotObservation) (rpc.Decision, error) {
	ranked, _, err := rankCanonical(cobs, false)
	if decision, resourceErr, handled := resourceAdjudication(c, false, observationsOfCanonical(cobs), ranked, err); handled {
		return decision, resourceErr
	}
	if err != nil {
		return rpc.Decision{}, err
	}
	return c.adjudicate(len(cobs), ranked, nil)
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
