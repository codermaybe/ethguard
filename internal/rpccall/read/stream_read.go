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
	stream, err := a.pool.StreamMemberResponses(work, state.preparedMethod, state.wireParams, opts)
	if err != nil {
		state.collectErr = err
		return
	}
	defer stream.Close()
	state.ctx = work
	defer func() { state.ctx = parent }()
	state.slots = make([]memberSlot, len(members))
	indices := make(map[string]int, len(members))
	for i, src := range members {
		indices[src.ID()] = i
		state.slots[i] = memberSlot{Emission: pool.Emission{Src: src}, fields: adjudication.FieldSample{Source: src.Ref()}}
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
		if !a.fullCoreDiagnostics && state.canStop() {
			frozen = true
			state.freezeUnobserved()
			cancel(rpc.ErrDecisionComplete)
		}
	}
	if err, cause := stream.Err(), stream.Cause(); err != nil && !errors.Is(cause, rpc.ErrDecisionComplete) {
		state.collectErr = err
		if !errors.Is(cause, err) {
			state.collectErr = errors.Join(err, cause)
		}
	} else if parent.Err() != nil {
		state.collectErr = parent.Err()
	} else {
		answered := false
		for _, slot := range state.slots {
			answered = answered || slot.sourceFacts().Answer.Kind != rpc.AnswerUnassessed
			answered = answered || adjudication.SourceResourceCause(slot.sourceFacts()) != nil
			answered = answered || errors.Is(adjudication.SourceCause(slot.sourceFacts(), false), rpc.ErrMalformedResponse) || errors.Is(adjudication.SourceCause(slot.sourceFacts(), false), rpc.ErrAnchorMismatch)
		}
		if !answered {
			state.collectErr = pool.ErrAllSourcesDown
			for _, slot := range state.slots {
				if errors.Is(adjudication.SourceCause(slot.sourceFacts(), false), pool.ErrChainIDMismatch) {
					state.collectErr = pool.ErrChainIDMismatch
					break
				}
			}
		}
	}
	state.admitted = true
	if state.collector != nil && state.collectErr != nil {
		state.collector.Record("collect", state.preparedMethod, rpc.SourceRef{}, nil, state.collectErr.Error())
	}
}
