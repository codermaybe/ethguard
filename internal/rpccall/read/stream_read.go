package read

import (
	"context"

	"github.com/codermaybe/ethguard/internal/sources/pool"
	"github.com/codermaybe/ethguard/rpc"
)

// collectVotingProcessed receives into one fixed member slot, performs all
// admission/binding/extraction synchronously (D=1), then releases the raw body.
// Evaluate reads the saved candidates. Once evidence is frozen, remaining I/O
// is joined for cleanup only and cannot change votes, diagnostics or provenance.
func (a *Aggregator) collectVotingProcessed(state *invocationState, indices map[string]int, opts pool.CollectOptions) {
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
	frozen := false
	callerCutoff := false
	for emission := range stream.Results() {
		if !frozen && parent.Err() != nil {
			callerCutoff = true
			frozen = true
			state.freezeUnobserved()
		}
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
		state.slots[i].receive(emission)
		a.admitSlot(state, i)
		if parent.Err() != nil {
			callerCutoff = true
			frozen = true
			state.freezeUnobserved()
		}
		if !frozen && state.canStop() {
			frozen = true
			state.freezeUnobserved()
			cancel(rpc.ErrDecisionComplete)
		}
	}
	if !frozen && parent.Err() != nil {
		for i := range state.slots {
			if !state.slots[i].complete {
				callerCutoff = true
				break
			}
		}
		if callerCutoff {
			state.freezeUnobserved()
		}
	}
	if callerCutoff {
		// Caller cancellation may interrupt admission after a transport has
		// completed, so the cutoff is determined from the owner context, not
		// solely from the transport response cause. Fan-out deadlines use a
		// child context and remain source observations.
		state.collectErr = pool.ContextError(parent)
	}
}
