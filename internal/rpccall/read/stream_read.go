package read

import (
	"context"
	"errors"

	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/internal/sources/pool"
	"github.com/codermaybe/ethguard/rpc"
)

// collectVotingProcessed receives into one fixed member slot, performs all
// admission/binding/extraction synchronously (D=1), then releases the raw body.
// Evaluate reads the saved candidates. Once evidence is frozen, remaining I/O
// is joined for cleanup only and cannot change votes, diagnostics or provenance.
func (a *Aggregator) collectVotingProcessed(state *invocationState, members []*pool.Source, opts pool.CollectOptions) {
	parent := state.ctx
	work, cancel := context.WithCancelCause(parent)
	defer cancel(nil)
	state.initializeMemberSlots(members)
	stream, err := a.pool.StreamMemberResponses(work, state.preparedMethod, state.wireParams, opts)
	if err != nil {
		state.collectErr = err
		return
	}
	defer stream.Close()
	state.ctx = work
	defer func() { state.ctx = parent }()
	indices := make(map[string]int, len(members))
	for i, src := range members {
		indices[src.ID()] = i
	}
	frozen := false
	for emission := range stream.Results() {
		if frozen {
			// Preserve actual dispatch/timing facts for source evidence and
			// events. Response material stays beyond the observation cutoff;
			// health is finalized independently from the frozen slot.
			slot := &state.slots[indices[emission.Src.ID()]]
			slot.Attempted, slot.RTT = emission.Attempted, emission.RTT
			emission.FinalizeHealth(rpc.ErrDecisionComplete)
			continue
		}
		i := indices[emission.Src.ID()]
		state.slots[i].Emission = emission
		a.admitSlot(state, i)
		if state.canStop() {
			frozen = true
			state.freezeUnobserved()
			cancel(rpc.ErrDecisionComplete)
		}
	}
	if err, cause := stream.Err(), stream.Cause(); err != nil && !errors.Is(cause, rpc.ErrDecisionComplete) {
		state.collectErr = err
		if cause != nil && !errors.Is(err, cause) {
			state.collectErr = errors.Join(err, cause)
		}
	} else if parent.Err() != nil {
		state.collectErr = pool.ContextError(parent)
	} else {
		state.collectErr = unansweredRoundError(state.slots)
	}
}

// unansweredRoundError leaves admission failures to resolution. Only rounds
// without any answer fall back to a pool error, preferring identity mismatch.
func unansweredRoundError(slots []memberSlot) error {
	fallback := pool.ErrAllSourcesDown
	for _, slot := range slots {
		source := slot.sourceFacts()
		if source.Answer.Kind != rpc.AnswerUnassessed || adjudication.SourceResourceCause(source) != nil {
			return nil
		}
		cause := adjudication.SourceCause(source, false)
		if errors.Is(cause, rpc.ErrMalformedResponse) || errors.Is(cause, rpc.ErrAnchorMismatch) {
			return nil
		}
		if errors.Is(cause, pool.ErrChainIDMismatch) {
			fallback = pool.ErrChainIDMismatch
		}
	}
	return fallback
}
