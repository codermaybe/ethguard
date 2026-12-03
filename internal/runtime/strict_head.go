package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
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
// The engine owns the round: collection binding, canonical head encoding, and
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
	processing            adjudication.ProcessingGate
	// Reference candidates contain only the hash/number identity already
	// checked by collectCommon. Business block bodies are not reference keys.
	head adjudication.CanonicalOutcomeResolver
}

// NewStrictHeadEstablishment builds the strict head establishment engine over
// one pool. A zero timeout selects the pool's conservative collect default.
func NewStrictHeadEstablishment(p *pool.Pool, rec observe.Recorder, timeout time.Duration) *StrictHeadEstablishment {
	return &StrictHeadEstablishment{pool: p, rec: rec, timeout: timeout, head: adjudication.CanonicalStrict(adjudication.RuleCompareMethodSpecific)}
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

// referenceTipFreshness maps an establishment tag to the scheduling scope the
// pool applies to that round. The sampler observes latest block numbers, so it
// can gate latest reads; safe and finalized views are not described by those
// samples and must not be paused as if latest were their freshness level.
func referenceTipFreshness(tag string) pool.TipFreshnessScope {
	if rpc.ReferenceKindForTag(tag) == rpc.ReferenceLatest {
		return pool.TipFreshnessLatest
	}
	return pool.TipFreshnessExempt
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
	return e.finishCommon(ctx, members, snap, tag, purpose, common, started)
}

func (e *StrictHeadEstablishment) finishCommon(ctx context.Context, members []*pool.Source, snap adjudication.Corroboration, tag string, purpose adjudication.ReferencePurpose, common commonHeadRound, started time.Time) (strictHeadRound, error) {
	release, gateErr := acquireProcessing(ctx, e.processing)
	if gateErr != nil {
		// The collected facts already belong to this round. Cancellation while
		// waiting for D withholds adjudication, not those observed source facts.
		// This fallback builds metadata only; it never decodes or copies bodies.
		outcome := read.RoundOutcome(common.emissions)
		decision := attachReferenceParentFaults(outcome.Decision, common.parentFaults)
		decision.Adjudication.Basis, decision.Adjudication.Required = len(members), snap.Required(len(members))
		decision.Adjudication.Reason = rpc.ReasonUnassessed
		decision.Participants = make([]rpc.SourceRef, len(members))
		for i, source := range members {
			decision.Participants[i] = source.Ref()
		}
		decision = attachRoundFaults(decision, common.err)
		reference := evidenceFromDecision(decision, tag)
		read.RecordRound(e.rec, started, anchorMethodName, decision, gateErr, common.emissions, outcome.Verdicts)
		return strictHeadRound{reference: reference, emissions: common.emissions, collectErr: common.err}, gateErr
	}
	defer release()
	emissions, collectErr := common.emissions, common.err
	if collectErr == nil {
		answered := false
		for _, emission := range emissions {
			answered = answered || emission.Response.Answer.Kind != rpc.AnswerUnassessed
			answered = answered || adjudication.SourceResourceCause(adjudication.SourceFacts(read.ObservationFromEmission(emission))) != nil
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
	// Admission's shape-reservation stage runs before resolution, exactly as
	// the pipeline's does: a malformed body can never win a cluster. The raw
	// response keeps its original bytes while admission records its judgment.
	read.RejectUnsafeJSON(emissions)
	observations := make([]rpc.Observation, len(emissions))
	participants := make([]rpc.SourceRef, 0, len(emissions))
	for i, emission := range emissions {
		observations[i] = read.ObservationFromEmission(emission)
		participants = append(participants, observations[i].Source)
	}

	decision := rpc.Decision{Status: rpc.Unknown, Participants: participants}
	slotOutcome := read.RoundOutcome(emissions)
	decision.Sources, decision.SourceFaults, decision.Faults = slotOutcome.Decision.Sources, slotOutcome.Decision.SourceFaults, slotOutcome.Decision.Faults
	decision.Adjudication = slotOutcome.Decision.Adjudication
	decision.Adjudication.Required = snap.Required(len(members))
	if common.found && collectErr == nil {
		outcome, paths, err := commonOutcome(common, snap)
		decision = attachReferenceParentFaults(outcome.Decision, common.parentFaults)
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
		release()
		read.RecordRound(e.rec, started, anchorMethodName, decision, err, emissions, outcome.Verdicts)
		return strictHeadRound{reference: ref, emissions: emissions}, err
	}
	if collectErr != nil && !read.RoundHasUsable(emissions) {
		// A terminal collection failure with nothing usable returns the pool's
		// own sentinel, with the round's faults attached.
		decision = attachRoundFaults(decision, collectErr)
		reference := evidenceFromDecision(decision, tag)
		release()
		read.RecordRound(e.rec, started, anchorMethodName, decision, collectErr, emissions, slotOutcome.Verdicts)
		return strictHeadRound{reference: reference, emissions: emissions, collectErr: collectErr}, collectErr
	}
	if collectErr == nil && !read.RoundHasUsable(emissions) {
		if malformed, malformedErr := read.RoundMalformedFault(emissions); malformed {
			err := fmt.Errorf("%w: %v", rpc.ErrMalformedResponse, malformedErr)
			reference := evidenceFromDecision(decision, tag)
			release()
			read.RecordRound(e.rec, started, anchorMethodName, decision, err, emissions, slotOutcome.Verdicts)
			return strictHeadRound{reference: reference, emissions: emissions, collectErr: collectErr}, err
		}
	}

	processed, processingErr := canonicalReferenceObservations(common, observations)
	outcome := slotOutcome
	resolveErr := processingErr
	if processingErr == nil {
		outcome, resolveErr = e.head.ResolveCanonicalCorroborated(snap, processed)
		if common.parentResource == nil && common.parentInternal == nil {
			outcome.Decision = restoreAnchorSourceValue(outcome.Decision, observations)
		}
	} else {
		outcome.Decision.Adjudication.Reason = rpc.ReasonInternalFailure
	}
	// The resolution's own decision does not carry the fan-out's membership;
	// every emission keeps the participant slot the pipeline's project phase
	// gives it.
	if contractErr := outcome.Validate(observations); contractErr != nil {
		resolveErr = errors.Join(contractErr, resolveErr)
		outcome = slotOutcome
		outcome.Decision.Adjudication.Reason = rpc.ReasonInternalFailure
	}
	decision = attachReferenceParentFaults(outcome.Decision, common.parentFaults)
	if ctx.Err() == nil && !errors.Is(resolveErr, rpc.ErrInvalidOutcome) && !errors.Is(resolveErr, rpc.ErrInvalidCanonicalResult) && (common.parentInternal != nil || !common.found && common.parentResource != nil) {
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
	if resolveErr != nil {
		release()
		read.RecordRound(e.rec, started, anchorMethodName, decision, resolveErr, emissions, verdicts)
		return strictHeadRound{reference: reference, emissions: emissions, collectErr: collectErr}, resolveErr
	}
	hash, height, err := blockRefFromDecision(decision)
	if err == nil {
		candidate := reference
		candidate.Hash, candidate.Height = hash, height
		refs := make([]rpc.SourceRef, len(members))
		for i, member := range members {
			refs[i] = member.Ref()
		}
		err = adjudication.ValidateReferenceEvidence(purpose, adjudication.FreezeBasis(refs, snap), tag, candidate)
		if err == nil {
			reference = candidate
		} else if errors.Is(err, rpc.ErrGuaranteeNotMet) {
			decision.Adjudication.Reason = rpc.ReasonGuaranteeNotMet
			reference.Adjudication.Reason = rpc.ReasonGuaranteeNotMet
		}
	}
	release()
	read.RecordRound(e.rec, started, anchorMethodName, decision, err, emissions, verdicts)
	return strictHeadRound{reference: reference, emissions: emissions, collectErr: collectErr}, err
}

// canonicalReferenceObservations encodes each already verified tip identity
// once. collectCommon owns header integrity and requested-height binding; this
// projection never decodes the source again or admits a minimal raw header.
// Original observations remain paired with their own processed identities.
func canonicalReferenceObservations(round commonHeadRound, obs []rpc.Observation) ([]adjudication.CanonicalObservation, error) {
	out := make([]adjudication.CanonicalObservation, len(obs))
	for i, item := range obs {
		var result adjudication.CanonicalResult
		if item.Response.Err() == nil {
			tip, ok := round.tips[item.Source.ID]
			if !ok {
				return nil, fmt.Errorf("%w: reference source %q has no verified tip", rpc.ErrInvalidCanonicalResult, item.Source.ID)
			}
			value, err := json.Marshal(struct {
				Hash   string `json:"hash"`
				Number string `json:"number"`
			}{Hash: tip.Hash, Number: fmt.Sprintf("0x%x", tip.Number)})
			if err != nil {
				return nil, err
			}
			result, err = adjudication.NewCanonicalResult(value, item.Evidence)
			if err != nil {
				return nil, err
			}
		}
		paired, err := adjudication.NewCanonicalObservation(item, result)
		if err != nil {
			return nil, err
		}
		out[i] = paired
	}
	return out, nil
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
