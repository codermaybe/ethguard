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
// ReferenceStage drives this implementation for both business pins and
// standalone anchors. The engine owns collection binding, verified identities,
// evidence projection, and the concrete round's purpose gate on the caller's
// frozen Basis, including its one recorded outcome. It does not own a business
// invocation or a method registry.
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

// establish runs one round over the members resolved from the caller's frozen
// Basis. Collection uses its rule; the purpose gate uses the original identities
// rather than rebuilding a Basis from the pool's display identities. A failed
// round returns partial evidence alongside the error.
func (e *StrictHeadEstablishment) establish(ctx context.Context, members []*pool.Source, basis adjudication.Basis, tag string, purpose adjudication.ReferencePurpose) (strictHeadRound, error) {
	ownerCtx := ctx
	ctx, cancel := pool.OperationContext(ctx)
	defer cancel()
	started := time.Now()
	common := e.collectCommon(ctx, members, basis.Corroboration, tag)
	return e.finishCommon(ownerCtx, basis, tag, purpose, common, started)
}

func (e *StrictHeadEstablishment) finishCommon(ownerCtx context.Context, basis adjudication.Basis, tag string, purpose adjudication.ReferencePurpose, common commonHeadRound, started time.Time) (strictHeadRound, error) {
	snap := basis.Corroboration
	emissions, collectErr := common.emissions, common.err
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
			err = adjudication.ValidateReferenceEvidence(purpose, basis, tag, ref)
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
	decision.Adjudication.Required = basis.Required()
	callerCutoff := ownerCtx.Err() != nil && (errors.Is(collectErr, context.Canceled) || errors.Is(collectErr, context.DeadlineExceeded))
	if collectErr != nil && callerCutoff {
		// The owner context fixes this round's receive cutoff. Preserve internal
		// parent facts as diagnostics, but do not let a recorded failure replace
		// the already-observed caller termination.
		decision = attachReferenceParentFaults(decision, common.parentFaults)
		decision = attachRoundFaults(decision, collectErr, true)
		reference := evidenceFromDecision(decision, tag)
		read.RecordRound(e.rec, started, anchorMethodName, decision, collectErr, emissions, slotOutcome.Verdicts)
		return strictHeadRound{reference: reference, emissions: emissions, collectErr: collectErr}, collectErr
	}
	if collectErr != nil && (!internalReferenceFailure(collectErr) && common.parentInternal == nil && (common.found || common.parentResource == nil || errors.Is(collectErr, context.Canceled) || errors.Is(collectErr, context.DeadlineExceeded))) {
		// Collection has already fixed this round's failure. Preserve admitted
		// source facts without adjudicating partial tips into success or shortage.
		decision = attachReferenceParentFaults(decision, common.parentFaults)
		decision = attachRoundFaults(decision, collectErr, false)
		if internalReferenceFailure(collectErr) {
			decision.Status, decision.Value = rpc.Unknown, nil
			decision.Adjudication.Reason = rpc.ReasonInternalFailure
		}
		reference := evidenceFromDecision(decision, tag)
		read.RecordRound(e.rec, started, anchorMethodName, decision, collectErr, emissions, slotOutcome.Verdicts)
		return strictHeadRound{reference: reference, emissions: emissions, collectErr: collectErr}, collectErr
	}
	outcome, resolveErr := referenceTipOutcome(common, observations, snap)
	// If a tip cluster met the rule, HighestSupported would already have
	// selected at least that tip. Without a common path this is a failure
	// conclusion, not a second attempt to establish a reference from raw JSON.
	decision = attachReferenceParentFaults(outcome.Decision, common.parentFaults)
	if common.parentInternal != nil {
		// Supplier contract corruption is internal even when a different source
		// also caused collection to stop or the observed tips already adjudicate.
		decision.Status, decision.Value = rpc.Unknown, nil
		decision.Adjudication.Reason = rpc.ReasonInternalFailure
		resolveErr = common.parentInternal
	} else if internalReferenceFailure(collectErr) {
		// Keep verified initial-tip support and candidate groups as round evidence,
		// but let the internal handoff fault fail the reference establishment.
		decision.Status, decision.Value = rpc.Unknown, nil
		decision.Adjudication.Reason = rpc.ReasonInternalFailure
		resolveErr = collectErr
	} else if !errors.Is(resolveErr, rpc.ErrInvalidOutcome) && !errors.Is(resolveErr, rpc.ErrInvalidCanonicalResult) && !common.found && common.parentResource != nil {
		decision.Status, decision.Value = rpc.Unknown, nil
		decision.Adjudication.Reason = rpc.ReasonResourceLimit
		resolveErr = common.parentResource
	}
	verdicts := outcome.Verdicts
	decision.Participants = participants
	if common.parentInternal == nil && common.parentResource == nil {
		decision = attachRoundFaults(decision, collectErr, false)
	}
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
			// The source-stage owner already retained this response failure. It is
			// not allowed to erase independently verified tips from other members.
			if adjudication.SourceCause(facts[i], false) != nil {
				continue
			}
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
	if err != nil && internalReferenceFailure(err) && len(groups) > 0 {
		outcome = preserveInternalReferenceCandidates(obs, groups, snap)
	}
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

func preserveInternalReferenceCandidates(obs []rpc.Observation, groups []rpc.CandidateGroup, snap adjudication.Corroboration) adjudication.Outcome {
	outcome := adjudication.UnassessedOutcome(obs)
	candidates := make([]rpc.CandidateGroup, len(groups))
	for i, group := range groups {
		candidates[i].Sources = append([]rpc.SourceRef(nil), group.Sources...)
	}
	decision := &outcome.Decision
	decision.Adjudication = rpc.Adjudication{Basis: len(obs), Required: snap.Required(len(obs)), Reason: rpc.ReasonInternalFailure, Candidates: candidates}
	if len(candidates) > 0 {
		decision.Support = append([]rpc.SourceRef(nil), candidates[0].Sources...)
		decision.Representative = candidates[0].Sources[0]
		for _, group := range candidates[1:] {
			decision.Reject = append(decision.Reject, group.Sources...)
		}
	}
	for i := range outcome.Verdicts {
		for _, source := range decision.Support {
			if outcome.Verdicts[i].Source == source {
				outcome.Verdicts[i].Kind = rpc.VerdictSupported
				outcome.Verdicts[i].Method = rpc.Interpretation{State: rpc.InterpretationValidated}
				break
			}
		}
		for _, source := range decision.Reject {
			if outcome.Verdicts[i].Source == source {
				outcome.Verdicts[i].Kind = rpc.VerdictDissented
				outcome.Verdicts[i].Method = rpc.Interpretation{State: rpc.InterpretationValidated}
				break
			}
		}
	}
	outcome.ProjectSources(obs)
	return outcome
}

// attachRoundFaults folds one completed round's fault tables into the
// decision, the way the pipeline's project phase does: collection failures
// ride both fault lists, each failed attempted source keeps its
// human-readable fault and its structured attribution.
func attachRoundFaults(decision rpc.Decision, collectErr error, callerCutoff bool) rpc.Decision {
	if collectErr != nil {
		if internalReferenceFailure(collectErr) {
			hasInternalDiagnostic := false
			for _, fault := range decision.Faults {
				if internalReferenceFailure(fault) {
					hasInternalDiagnostic = true
					break
				}
			}
			if !hasInternalDiagnostic {
				decision.Faults = append(decision.Faults, fmt.Errorf("reference internal failure: %w", collectErr))
			}
			if callerCutoff {
				decision.Faults = append(decision.Faults, read.CollectFault(collectErr))
				decision.CollectionFaults = append(decision.CollectionFaults, read.CollectFault(collectErr))
			}
			return decision
		}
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
