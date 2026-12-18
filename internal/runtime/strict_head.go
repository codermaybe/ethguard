package runtime

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/internal/rpccall/read"
	"github.com/codermaybe/ethguard/internal/sources/pool"
	"github.com/codermaybe/ethguard/observe"
	"github.com/codermaybe/ethguard/rpc"
)

// taggedOriginTag keeps the establishment evidence's tag contract: latest
// rides as the default reference and records no tag.
func taggedOriginTag(tag string) string {
	if tag == string(rpc.ReferenceLatest) {
		return ""
	}
	return tag
}

// StrictHeadEstablishment runs the strict head establishment algorithm: one
// voting fan-out over a frozen member snapshot, strict clustering on the head
// identity under a corroboration snapshot, and the purpose's reference gate.
//
// It is the one implementation for strict head references. Both the
// establishment stage (reference rounds inside a business invocation) and the
// facade's ReferenceService (direct queries) drive it, so reference
// rounds and business rounds share members, thresholds, and error assembly.
// The engine owns the round: collection binding, verified head identities, and
// evidence projection; it deliberately does not own an invocation or a
// registry — there is no second aggregation coordinator here.
type StrictHeadEstablishment struct {
	pool    *pool.Pool
	rec     observe.Recorder
	timeout time.Duration
	// responseLimit is shared by initial heads and each ancestor reply.
	// Zero retains the existing unbounded-by-invocation transport path.
	responseLimit int64
	// identityResponseLimit is independent of reference body reception. Zero
	// preserves ordinary construction; bounded calls set it on a local copy.
	identityResponseLimit int64
}

// NewStrictHeadEstablishment builds the strict head establishment engine over
// one pool. A zero timeout selects the pool's conservative collect default.
func NewStrictHeadEstablishment(p *pool.Pool, rec observe.Recorder, timeout time.Duration) *StrictHeadEstablishment {
	return &StrictHeadEstablishment{pool: p, rec: rec, timeout: timeout}
}

// strictHeadRound carries the outcome of one establishment round: the
// reference evidence, every emission the round produced, the admission-time
// original response facts, and the pool-level collection verdict, so a
// caller with an invocation records the exact raw trail against it.
type strictHeadRound struct {
	reference  rpc.ReferenceEvidence
	emissions  []pool.Emission
	collectErr error
}

// establish runs one round for the requested tag. A nil member snapshot
// selects the pool's current voting members (direct facade calls); an
// explicit snapshot is the invocation's frozen basis (establishment stage).
// Every round uses fixed-basis voting with the caller's construction rule.
// A failed round returns partial evidence alongside the error: the faults stay
// on the reference the caller sees.
func (e *StrictHeadEstablishment) establish(ctx context.Context, members []*pool.Source, snap adjudication.Corroboration, tag string, purpose adjudication.ReferencePurpose) (strictHeadRound, error) {
	ctx, cancel := pool.OperationContext(ctx)
	defer cancel()
	started := time.Now()
	if members == nil {
		members = e.pool.VotingMembers()
	}
	common := e.collectCommon(ctx, members, snap, tag)
	return e.finishCommon(members, snap, tag, purpose, common, started)
}

func (e *StrictHeadEstablishment) finishCommon(members []*pool.Source, snap adjudication.Corroboration, tag string, purpose adjudication.ReferencePurpose, common commonHeadRound, started time.Time) (strictHeadRound, error) {
	emissions, collectErr := common.emissions, common.err
	if collectErr == nil {
		answered := false
		for _, emission := range emissions {
			answered = answered || emission.Response.Answer.Kind != rpc.AnswerUnassessed
			answered = answered || adjudication.SourceResourceCause(adjudication.SourceFacts(read.ObservationFromEmission(emission))) != nil
			answered = answered || errors.Is(emission.Response.Err(), rpc.ErrInvalidCanonicalResult) || errors.Is(emission.Response.Err(), rpc.ErrInvalidOutcome)
		}
		if !answered {
			collectErr = pool.ErrAllSourcesDown
			for _, emission := range emissions {
				if errors.Is(emission.Response.Err(), pool.ErrChainIDMismatch) {
					collectErr = pool.ErrChainIDMismatch
					break
				}
			}
		}
	}
	// collectCommon admits every candidate through the header owner's full
	// JSON safety and commitment checks, preserving rejected source bytes too.
	participants := make([]rpc.SourceRef, len(emissions))
	for i, emission := range emissions {
		participants[i] = emission.Src.Ref()
	}
	if common.found && collectErr == nil {
		outcome, paths, err := commonOutcome(common, snap)
		decision := attachReferenceParentFaults(outcome.Decision, common.parentFaults)
		decision.Participants = participants
		ref := evidenceFromDecision(decision, tag)
		ref.Hash, ref.Height, ref.Paths = common.target.Hash, common.target.Number, paths
		if err == nil {
			err = adjudication.ValidateReferenceEvidence(purpose, adjudication.FreezeBasis(participants, snap), tag, ref)
		}
		if errors.Is(err, rpc.ErrGuaranteeNotMet) {
			decision.Adjudication.Reason = rpc.ReasonGuaranteeNotMet
			ref.Adjudication.Reason = rpc.ReasonGuaranteeNotMet
			ref.Hash, ref.Height, ref.Paths = "", 0, nil
		}
		read.RecordRound(e.rec, started, anchorMethodName, decision, err, emissions, outcome.Verdicts)
		return strictHeadRound{reference: ref, emissions: emissions}, err
	}
	observations := make([]rpc.Observation, len(emissions))
	for i, emission := range emissions {
		observations[i] = read.ObservationFromEmission(emission)
	}
	slotOutcome := adjudication.UnassessedOutcome(observations)
	decision := slotOutcome.Decision
	decision.Participants = participants
	decision.Adjudication.Required = snap.Required(len(members))
	if errors.Is(collectErr, context.Canceled) || errors.Is(collectErr, context.DeadlineExceeded) {
		// Collection has already fixed this round's failure. Preserve admitted
		// source facts without adjudicating partial tips into success or shortage.
		decision = attachReferenceParentFaults(decision, common.parentFaults)
		decision = attachRoundFaults(decision, collectErr)
		reference := evidenceFromDecision(decision, tag)
		read.RecordRound(e.rec, started, anchorMethodName, decision, collectErr, emissions, slotOutcome.Verdicts)
		return strictHeadRound{reference: reference, emissions: emissions, collectErr: collectErr}, collectErr
	}
	if !read.RoundHasUsable(decision.Sources) {
		err := collectErr
		if err != nil {
			decision = attachRoundFaults(decision, collectErr)
		} else if malformed := read.FirstMalformedSource(decision.Sources); malformed != nil {
			err = fmt.Errorf("%w: %v", rpc.ErrMalformedResponse, malformed)
		}
		if err != nil {
			reference := evidenceFromDecision(decision, tag)
			read.RecordRound(e.rec, started, anchorMethodName, decision, err, emissions, slotOutcome.Verdicts)
			return strictHeadRound{reference: reference, emissions: emissions, collectErr: collectErr}, err
		}
	}

	outcome, resolveErr := referenceTipOutcome(common, observations, snap)
	// If a tip cluster met the rule, HighestSupported would already have
	// selected at least that tip. Without a common path this is a failure
	// conclusion, not a second attempt to establish a reference from raw JSON.
	decision = attachReferenceParentFaults(outcome.Decision, common.parentFaults)
	if !errors.Is(resolveErr, rpc.ErrInvalidOutcome) && !errors.Is(resolveErr, rpc.ErrInvalidCanonicalResult) && (common.parentInternal != nil || !common.found && common.parentResource != nil) {
		decision.Status, decision.Value = rpc.Unknown, nil
		decision.Adjudication.Reason = rpc.ReasonResourceLimit
		resolveErr = common.parentResource
		if common.parentInternal != nil {
			decision.Adjudication.Reason, resolveErr = rpc.ReasonInternalFailure, common.parentInternal
		}
	}
	verdicts := outcome.Verdicts
	decision.Participants = participants
	decision = attachRoundFaults(decision, collectErr)
	reference := evidenceFromDecision(decision, tag)
	read.RecordRound(e.rec, started, anchorMethodName, decision, resolveErr, emissions, verdicts)
	return strictHeadRound{reference: reference, emissions: emissions, collectErr: collectErr}, resolveErr
}

// referenceTipOutcome groups only admitted Hash/Number identities. Original
// wire values and same-source proofs are delivery material, never comparison
// keys. Group members retain frozen observation order, including the first
// member's exclusive ownership of the representative and its proof.
func referenceTipOutcome(round commonHeadRound, obs []rpc.Observation, snap adjudication.Corroboration) (adjudication.Outcome, error) {
	facts := make([]rpc.SourceSummary, len(obs))
	groups := make([]rpc.CandidateGroup, 0, len(round.tips))
	indexes := make(map[struct {
		hash   string
		height uint64
	}]int, len(round.tips))
	for i, item := range obs {
		facts[i] = adjudication.SourceFacts(item)
		if err := item.Response.Validate(); err != nil && !errors.Is(err, rpc.ErrNoResponse) {
			failed := adjudication.UnassessedOutcome(obs)
			failed.Decision.Adjudication.Reason = rpc.ReasonInternalFailure
			failed.Decision.Adjudication.Required = snap.Required(len(obs))
			return failed, fmt.Errorf("%w: reference source %q: %w", rpc.ErrInvalidCanonicalResult, item.Source.ID, err)
		}
		if adjudication.SourceCause(facts[i], false) != nil {
			continue
		}
		tip, ok := round.tips[item.Source.ID]
		if !ok {
			failed := adjudication.UnassessedOutcome(obs)
			failed.Decision.Adjudication.Reason = rpc.ReasonInternalFailure
			failed.Decision.Adjudication.Required = snap.Required(len(obs))
			return failed, fmt.Errorf("%w: reference source %q has no verified tip", rpc.ErrInvalidCanonicalResult, item.Source.ID)
		}
		if len(item.Evidence) > 0 && !json.Valid(item.Evidence) {
			failed := adjudication.UnassessedOutcome(obs)
			failed.Decision.Adjudication.Reason = rpc.ReasonInternalFailure
			failed.Decision.Adjudication.Required = snap.Required(len(obs))
			return failed, fmt.Errorf("%w: reference source %q has invalid evidence", rpc.ErrInvalidCanonicalResult, item.Source.ID)
		}
		key := struct {
			hash   string
			height uint64
		}{tip.Hash, tip.Number}
		index, exists := indexes[key]
		if !exists {
			index = len(groups)
			indexes[key] = index
			groups = append(groups, rpc.CandidateGroup{})
		}
		groups[index].Sources = append(groups[index].Sources, item.Source)
	}
	sort.Slice(groups, func(i, j int) bool {
		if len(groups[i].Sources) != len(groups[j].Sources) {
			return len(groups[i].Sources) > len(groups[j].Sources)
		}
		left, right := round.tips[groups[i].Sources[0].ID], round.tips[groups[j].Sources[0].ID]
		if left.Hash != right.Hash {
			return left.Hash < right.Hash
		}
		return left.Number < right.Number
	})
	outcome, err := adjudication.ResolveCandidates(snap, facts, groups)
	if outcome.Decision.Adjudication.Reason != rpc.ReasonInternalFailure && outcome.Decision.Adjudication.Reason != rpc.ReasonResourceLimit {
		for _, item := range obs {
			if item.Source == outcome.Decision.Representative {
				outcome.Decision.Value = bytes.Clone(item.Response.Answer.Result)
				outcome.Decision.Provenance = bytes.Clone(item.Evidence)
				break
			}
		}
	}
	return outcome, err
}

// attachRoundFaults folds one completed round's fault tables into the
// decision, the way the pipeline's project phase does: collection failures
// ride both fault lists, each failed attempted source keeps its
// human-readable fault and its structured attribution.
func attachRoundFaults(decision rpc.Decision, collectErr error) rpc.Decision {
	if collectErr != nil {
		decision.Faults = append(decision.Faults, read.CollectFault(collectErr))
		decision.CollectionFaults = append(decision.CollectionFaults, read.CollectFault(collectErr))
	}
	return decision
}

// evidenceFromDecision maps one assembled round decision into the reference
// evidence every strict head caller sees: the decision's own fields, the
// requested tag contract (latest rides as the default reference with no tag),
// and the observation timestamp at assembly — after the round, before the
// evidence leaves the engine.
func evidenceFromDecision(decision rpc.Decision, tag string) rpc.ReferenceEvidence {
	origin := "strict-head"
	if tag != "" && tag != string(rpc.ReferenceLatest) {
		origin = "tagged-head"
	}
	return rpc.ReferenceEvidence{
		Sources: decision.Sources, Adjudication: decision.Adjudication,
		Tag:              taggedOriginTag(tag),
		Status:           decision.Status,
		Origin:           origin,
		ObservedAt:       time.Now(),
		Participants:     decision.Participants,
		Support:          decision.Support,
		Reject:           decision.Reject,
		Faults:           decision.Faults,
		SourceFaults:     decision.SourceFaults,
		CollectionFaults: decision.CollectionFaults,
	}
}
