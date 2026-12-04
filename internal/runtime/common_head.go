package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/codermaybe/ethguard/internal/chainpath"
	objectheader "github.com/codermaybe/ethguard/internal/ethobject/header"
	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/internal/rpccall/read"
	"github.com/codermaybe/ethguard/internal/rpccall/sourcecapture"
	"github.com/codermaybe/ethguard/internal/sources/pool"
	"github.com/codermaybe/ethguard/rpc"
)

// A reference call has a bounded ancestry working set. Missing ancestry is an
// execution limit, never permission to reduce the fixed quorum. Ordinary head
// skew reuses the observed headers and usually requires no dependent request.
const maxReferenceAncestors = 256

type commonHeadRound struct {
	emissions      []pool.Emission
	tips           map[string]chainpath.PathNode
	objects        map[string]chainpath.PathNode
	target         chainpath.PathNode
	found          bool
	err            error
	parentFaults   []rpc.SourceFault
	parentResource error
	parentInternal error
}

// decodeReferenceNode uses the audited header owner, including its commitment
// check. Bare number/hash identities cannot establish ancestry or a new pin.
func decodeReferenceNode(raw json.RawMessage) (chainpath.PathNode, error) {
	_, header, err := objectheader.DecodeWithCanonical(raw)
	if err != nil {
		return chainpath.PathNode{}, fmt.Errorf("%w: reference header: %v", rpc.ErrMalformedResponse, err)
	}
	if !header.Number.IsUint64() {
		return chainpath.PathNode{}, fmt.Errorf("%w: reference height exceeds uint64", rpc.ErrMalformedResponse)
	}
	return chainpath.PathNode{Number: header.Number.Uint64(), Hash: header.Hash().Hex(), ParentHash: header.ParentHash.Hex()}, nil
}

// collectCommon drives IO only. The independent reference module owns path
// traversal and highest-supported selection; it has no pool or method imports.
func (e *StrictHeadEstablishment) collectCommon(ctx context.Context, members []*pool.Source, snap adjudication.Corroboration, tag string) commonHeadRound {
	r := commonHeadRound{emissions: make([]pool.Emission, len(members)), tips: make(map[string]chainpath.PathNode), objects: make(map[string]chainpath.PathNode)}
	ids := make([]string, len(members))
	indexes := make(map[string]int, len(members))
	for i, src := range members {
		ids[i], indexes[src.ID()], r.emissions[i] = src.ID(), i, pool.Emission{Src: src}
	}
	stream, err := e.pool.StreamMemberResponses(ctx, "eth_getBlockByNumber", []any{tag, false}, pool.CollectOptions{Sources: members, Timeout: e.timeout, TipFreshness: referenceTipFreshness(tag), DeferHealth: true, ResponseLimit: e.responseLimit, IdentityResponseLimit: e.identityResponseLimit})
	if err != nil {
		r.err = err
		return r
	}
	defer stream.Close()
	consume := func(emission pool.Emission) {
		index := indexes[emission.Src.ID()]
		release, err := acquireProcessing(ctx, e.processing)
		if err != nil {
			r.err = err
			cause := err
			response := &emission.Response
			if response.Exchange.Progress == rpc.ExchangeCompleted && response.Exchange.HTTPStatus < 400 && response.Exchange.Cause == nil && response.Answer.Kind == rpc.AnswerResult && response.Answer.Interpretation.State == rpc.InterpretationUnassessed && response.Answer.Interpretation.Cause == nil {
				cause = pool.ProcessingWaitCanceled(err)
				response.Answer.Interpretation = rpc.Interpretation{State: rpc.InterpretationUnassessed, Cause: cause}
			}
			r.emissions[index] = emission
			emission.FinalizeHealth(cause)
			return
		}
		defer release()
		if raw, candidateErr := emission.Response.Candidate(false); candidateErr == nil {
			node, decodeErr := decodeReferenceNode(raw)
			if decodeErr == nil && strings.HasPrefix(tag, "0x") {
				want, parseErr := rpc.ParseHexQuantity(tag)
				if parseErr != nil || node.Number != want {
					decodeErr = fmt.Errorf("%w: %w: reference returned height %d for %s", rpc.ErrMalformedResponse, rpc.ErrAnchorMismatch, node.Number, tag)
				}
			}
			if decodeErr != nil {
				emission.Response.Answer.Interpretation = rpc.Interpretation{State: rpc.InterpretationRejected, Cause: decodeErr}
			} else {
				r.tips[emission.Src.ID()], r.objects[node.Hash] = node, node
				emission.Response.Answer.Interpretation = rpc.Interpretation{State: rpc.InterpretationValidated}
			}
		}
		r.emissions[index] = emission
		release()
		emission.FinalizeHealth(emission.Response.Err())
	}
	required := snap.Required(len(members))
	if snap.Mode == rpc.CorroborationForwarded {
		required = 1
	}
	choose := func(closed bool) bool {
		if snap.Mode == rpc.CorroborationUnanimity && !closed {
			return false
		}
		release, err := acquireProcessing(ctx, e.processing)
		if err != nil {
			r.err = err
			return false
		}
		defer release()
		need := required
		if snap.Mode == rpc.CorroborationUnanimity {
			need = max(need, len(r.tips))
		}
		r.target, r.found = chainpath.HighestSupported(ids, need, func(id string) []chainpath.PathNode {
			tip, ok := r.tips[id]
			if !ok {
				return nil
			}
			return chainpath.Path(tip, r.objects)
		}, func(n chainpath.PathNode) (string, uint64) { return n.Hash, n.Number })
		return r.found
	}
	type lookupResult struct {
		node   chainpath.PathNode
		faults []rpc.SourceFault
		err    error
	}
	lookupCtx, stopLookup := context.WithCancel(ctx)
	defer stopLookup()
	lookup := make(chan lookupResult, 1)
	active := false
	queries := 0
	tried := make(map[string]bool)
	results := stream.Results()
	for {
		// Consume completions already available before selecting. This avoids
		// discarding known evidence without waiting for a blocked minority.
		for results != nil {
			select {
			case emission, ok := <-results:
				if !ok {
					results = nil
				} else {
					consume(emission)
				}
			default:
				goto evaluated
			}
		}
	evaluated:
		if ctx.Err() != nil {
			r.err = ctx.Err()
			break
		}
		if choose(results == nil) {
			break
		}
		if !active && len(r.tips) >= required && queries < maxReferenceAncestors && !strings.HasPrefix(tag, "0x") {
			release, gateErr := acquireProcessing(ctx, e.processing)
			if gateErr != nil {
				r.err = gateErr
				break
			}
			var frontier chainpath.PathNode
			found := false
			for _, id := range ids {
				tip, ok := r.tips[id]
				if !ok {
					continue
				}
				path := chainpath.Path(tip, r.objects)
				last := path[len(path)-1]
				if last.Number == 0 || last.ParentHash == "" || tried[last.ParentHash] {
					continue
				}
				if !found || last.Number > frontier.Number {
					frontier, found = last, true
				}
			}
			release()
			if found {
				tried[frontier.ParentHash] = true
				queries++
				active = true
				go func(frontier chainpath.PathNode) {
					node, faults, err := e.lookupParentWithFaults(lookupCtx, members, frontier)
					lookup <- lookupResult{node: node, faults: faults, err: err}
				}(frontier)
			}
		}
		if results == nil && !active {
			break
		}
		select {
		case <-ctx.Done():
			r.err = ctx.Err()
		case emission, ok := <-results:
			if !ok {
				results = nil
			} else {
				consume(emission)
			}
		case result := <-lookup:
			active = false
			r.recordParentLookup(result.node, result.faults, result.err)
		}
	}
	stopLookup()
	if active {
		result := <-lookup
		r.recordParentLookup(result.node, result.faults, result.err)
	}
	stream.Close()
	for emission := range stream.Results() {
		if r.found && ctx.Err() == nil && errors.Is(emission.Response.Exchange.Cause, context.Canceled) {
			if emission.Response.Exchange.Progress == rpc.ExchangeCompleted && emission.Response.Answer.Kind != rpc.AnswerUnassessed {
				emission.Response.Exchange.Cause = nil
			} else {
				emission.Response.Exchange.Cause = rpc.ErrDecisionComplete
			}
		}
		consume(emission)
	}
	if ctx.Err() != nil {
		r.err, r.found = ctx.Err(), false
	} else if r.parentInternal != nil {
		r.err, r.found = r.parentInternal, false
	} else if !r.found && r.parentResource != nil {
		r.err = r.parentResource
	}
	return r
}

// recordParentLookup distinguishes supplier omissions from missing knowledge.
// A successful supplier completes this parent lookup even if peers were local
// refusals; those peers remain diagnostics and cannot poison a later conflict.
func (r *commonHeadRound) recordParentLookup(node chainpath.PathNode, faults []rpc.SourceFault, lookupErr error) {
	if lookupErr == nil {
		r.objects[node.Hash] = node
	}
	for _, fault := range faults {
		r.parentFaults = append(r.parentFaults, fault)
		if errors.Is(fault.Err, rpc.ErrInvalidCanonicalResult) || errors.Is(fault.Err, rpc.ErrInvalidOutcome) {
			r.parentInternal = errors.Join(r.parentInternal, fault.Err)
		} else if lookupErr != nil {
			r.parentResource = errors.Join(r.parentResource, fault.Err)
		}
	}
}

// commonOutcome judges the actual tip observations. It never substitutes an
// ancestor response for the source's original wire answer. The path witnesses
// separately explain why a higher tip supports the selected ancestor.
func commonOutcome(r commonHeadRound, snap adjudication.Corroboration) (adjudication.Outcome, []rpc.ReferencePath, error) {
	obs := make([]rpc.Observation, len(r.emissions))
	for i, emission := range r.emissions {
		obs[i] = read.ObservationFromEmission(emission)
	}
	outcome := adjudication.UnassessedOutcome(obs)
	if !r.found {
		return outcome, nil, r.err
	}
	outcome.Decision.Status = rpc.Corroborated
	outcome.Decision.Adjudication = rpc.Adjudication{Basis: len(obs), Required: snap.Required(len(obs)), Reason: rpc.ReasonAccepted}
	if snap.Mode == rpc.CorroborationForwarded {
		outcome.Decision.Status = rpc.Forwarded
		outcome.Decision.Adjudication.Required = 1
	}
	var paths []rpc.ReferencePath
	dissent := make(map[string]int)
	outcome.Decision.Adjudication.Candidates = []rpc.CandidateGroup{{}}
	for i, input := range obs {
		tip, valid := r.tips[input.Source.ID]
		if !valid {
			continue
		}
		path := chainpath.Path(tip, r.objects)
		witness := rpc.ReferencePath{Source: input.Source, TipHeight: tip.Number}
		var atHeight string
		for _, node := range path {
			witness.Hashes = append(witness.Hashes, node.Hash)
			if node.Number == r.target.Number {
				atHeight = node.Hash
				break
			}
		}
		verdict := &outcome.Verdicts[i]
		verdict.Method = rpc.Interpretation{State: rpc.InterpretationValidated}
		switch {
		case atHeight == r.target.Hash:
			verdict.Kind = rpc.VerdictSupported
			outcome.Decision.Support = append(outcome.Decision.Support, input.Source)
			outcome.Decision.Adjudication.Candidates[0].Sources = append(outcome.Decision.Adjudication.Candidates[0].Sources, input.Source)
			paths = append(paths, witness)
		case atHeight != "":
			verdict.Kind = rpc.VerdictDissented
			outcome.Decision.Reject = append(outcome.Decision.Reject, input.Source)
			index, ok := dissent[atHeight]
			if !ok {
				index = len(outcome.Decision.Adjudication.Candidates)
				dissent[atHeight] = index
				outcome.Decision.Adjudication.Candidates = append(outcome.Decision.Adjudication.Candidates, rpc.CandidateGroup{})
			}
			outcome.Decision.Adjudication.Candidates[index].Sources = append(outcome.Decision.Adjudication.Candidates[index].Sources, input.Source)
		default:
			verdict.Kind = rpc.VerdictExcluded
			verdict.Method = rpc.Interpretation{State: rpc.InterpretationExcluded, Cause: fmt.Errorf("source has no verified path to selected reference")}
		}
	}
	if err := outcome.Validate(obs); err != nil {
		return adjudication.UnassessedOutcome(obs), nil, errors.Join(rpc.ErrInvalidOutcome, err)
	}
	outcome.ProjectSources(obs)
	return outcome, paths, nil
}

// lookupParent races object suppliers, not votes. A slow supplier cannot
// consume the complete operation budget while another has the needed object.
// Every attempt is joined before returning and all object identities are
// checked against the already verified child commitment.
func (e *StrictHeadEstablishment) lookupParent(ctx context.Context, members []*pool.Source, child chainpath.PathNode) (chainpath.PathNode, error) {
	node, _, err := e.lookupParentWithFaults(ctx, members, child)
	return node, err
}

// Failed suppliers retain their own diagnostics without replacing the tip
// observations used as votes. Only local/internal refusals affect this round.
func (e *StrictHeadEstablishment) lookupParentWithFaults(ctx context.Context, members []*pool.Source, child chainpath.PathNode) (chainpath.PathNode, []rpc.SourceFault, error) {
	attempt, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	type result struct {
		node   chainpath.PathNode
		source rpc.SourceRef
		err    error
	}
	completed := make(chan result, len(members))
	for _, src := range members {
		go func(src *pool.Source) {
			raw, err := e.pool.CallSourceWithLimits(attempt, src, "eth_getBlockByHash", []any{child.ParentHash, false}, e.responseLimit, e.identityResponseLimit)
			capture := sourcecapture.CollectorFromContext(ctx)
			if capture != nil && err != nil {
				recordReferenceEvidence(ctx, e.processing, capture, "dependency", "eth_getBlockByHash", src.Ref(), raw, err.Error())
			}
			var node chainpath.PathNode
			if err == nil {
				var release func()
				release, err = acquireProcessing(ctx, e.processing)
				if err == nil {
					capture.Record("dependency", "eth_getBlockByHash", src.Ref(), raw, "")
					node, err = decodeReferenceNode(raw)
					release()
				} else {
					capture.Drop()
				}
			}
			if err == nil && (node.Hash != child.ParentHash || node.Number != child.Number-1) {
				err = fmt.Errorf("%w: ancestor does not match child", rpc.ErrAnchorMismatch)
			}
			completed <- result{node: node, source: src.Ref(), err: err}
		}(src)
	}
	var selected chainpath.PathNode
	var fault error
	var faults []rpc.SourceFault
	bySource := make(map[string]error)
	found := false
	for range members {
		result := <-completed
		if referenceParentRefusal(result.err) != nil {
			bySource[result.source.ID] = result.err
		}
		if result.err == nil && !found {
			selected, found = result.node, true
			cancel()
		} else if result.err != nil {
			fault = errors.Join(fault, result.err)
		}
	}
	for _, src := range members {
		if err := bySource[src.ID()]; err != nil {
			faults = append(faults, rpc.SourceFault{Source: src.Ref(), Err: err})
		}
	}
	if found {
		return selected, faults, nil
	}
	return chainpath.PathNode{}, faults, fault
}

func referenceParentRefusal(err error) error {
	var protocol rpc.ProtocolError
	if errors.As(err, &protocol) {
		return nil
	}
	if errors.Is(err, rpc.ErrInvalidCanonicalResult) || errors.Is(err, rpc.ErrInvalidOutcome) {
		return err
	}
	var status rpc.HTTPStatusError
	if errors.As(err, &status) && status.HTTPStatusCode() >= 400 {
		return nil
	}
	return adjudication.SourceResourceCause(rpc.SourceSummary{Exchange: rpc.Exchange{Cause: err}})
}

func attachReferenceParentFaults(decision rpc.Decision, faults []rpc.SourceFault) rpc.Decision {
	for _, fault := range faults {
		decision.SourceFaults = append(decision.SourceFaults, fault)
		decision.Faults = append(decision.Faults, fmt.Errorf("reference parent from %s: %w", fault.Source.ID, fault.Err))
	}
	return decision
}
