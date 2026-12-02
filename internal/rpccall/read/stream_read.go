package read

import (
	"context"
	"errors"

	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/internal/sources/pool"
	"github.com/codermaybe/ethguard/rpc"
)

// collectVotingProcessed admits completed source values independently. A
// response only counts after its method's full validation/dependency work.
// The resolver always sees all frozen slots, including outstanding members.
func (a *Aggregator) collectVotingProcessed(state *invocationState, members []*pool.Source, opts pool.CollectOptions) {
	work, cancel := context.WithCancelCause(state.ctx)
	defer cancel(nil)
	stream, err := a.pool.StreamMemberResponses(work, state.preparedMethod, state.wireParams, opts)
	if err != nil {
		state.collectErr = err
		return
	}
	defer stream.Close()
	state.emissions = make([]pool.Emission, len(members))
	if state.processorRoute != nil {
		state.canonicalObservations = make([]adjudication.CanonicalObservation, len(members))
	}
	indices := make(map[string]int, len(members))
	for i, src := range members {
		indices[src.ID()] = i
		state.emissions[i] = pool.Emission{Src: src}
		if state.processorRoute != nil {
			state.canonicalObservations[i], _ = adjudication.NewCanonicalObservation(ObservationFromEmission(state.emissions[i]), adjudication.CanonicalResult{})
		}
	}
	type processed struct {
		index     int
		emission  pool.Emission
		canonical adjudication.CanonicalObservation
		fault     error
	}
	completed := make(chan processed, len(members))
	active := 0
	results := stream.Results()
	accepted := false
	for results != nil || active > 0 {
		select {
		case emission, ok := <-results:
			if !ok {
				results = nil
				continue
			}
			// A complete protocol answer remains locally assessable when
			// only our early-success cancellation raced with delivery. Do not
			// discard already received bytes as an unanswered minority.
			if accepted && state.ctx.Err() == nil && emission.Response.Exchange.Progress == rpc.ExchangeCompleted && emission.Response.Answer.Kind != rpc.AnswerUnassessed && errors.Is(emission.Response.Exchange.Cause, context.Canceled) {
				emission.Response.Exchange.Cause = nil
			}
			index := indices[emission.Src.ID()]
			active++
			local := *state
			go func(index int, emission pool.Emission, local invocationState) {
				local.ctx = work
				local.emissions = []pool.Emission{emission}
				local.canonicalObservations = nil
				local.internalFault = nil
				local.admitted = false
				a.admitPhase(&local)
				out := processed{index: index, emission: local.emissions[0], fault: local.internalFault}
				if len(local.canonicalObservations) > 0 {
					out.canonical = local.canonicalObservations[0]
				}
				completed <- out
			}(index, emission, local)
		case result := <-completed:
			active--
			if accepted && state.ctx.Err() == nil {
				if errors.Is(result.emission.Response.Exchange.Cause, context.Canceled) {
					result.emission.Response.Exchange.Cause = rpc.ErrDecisionComplete
				}
				if errors.Is(result.emission.Response.Answer.Interpretation.Cause, context.Canceled) {
					result.emission.Response.Answer.Interpretation = rpc.Interpretation{State: rpc.InterpretationUnassessed, Cause: rpc.ErrDecisionComplete}
				}
				if state.processorRoute != nil {
					result.canonical, _ = adjudication.NewCanonicalObservation(ObservationFromEmission(result.emission), result.canonical.Result())
				}
			}
			state.emissions[result.index] = result.emission
			if state.processorRoute != nil {
				state.canonicalObservations[result.index] = result.canonical
			}
			state.internalFault = errors.Join(state.internalFault, result.fault)
			if !accepted && state.internalFault == nil && state.snap.Mode != rpc.CorroborationUnanimity {
				if state.observations == nil {
					state.observations = make([]rpc.Observation, len(state.emissions))
					for i, e := range state.emissions {
						state.observations[i] = ObservationFromEmission(e)
					}
				} else {
					state.observations[result.index] = ObservationFromEmission(result.emission)
				}
				outcome, resolveErr := state.resolve()
				if outcome.Decision.Status == rpc.Corroborated && !errors.Is(resolveErr, rpc.ErrInvalidOutcome) && !errors.Is(resolveErr, rpc.ErrInvalidCanonicalResult) && outcome.Validate(state.observations) == nil {
					accepted = true
					cancel(rpc.ErrDecisionComplete)
				}
			}
		}
	}
	if err, cause := stream.Err(), stream.Cause(); err != nil && !errors.Is(cause, rpc.ErrDecisionComplete) {
		// The frozen context class and its reason are different facts. In
		// particular, WithCancelCause must still match context.Canceled.
		state.collectErr = err
		if !errors.Is(cause, err) {
			state.collectErr = errors.Join(err, cause)
		}
	} else if state.ctx.Err() != nil {
		state.collectErr = state.ctx.Err()
	} else {
		answered := false
		for _, e := range state.emissions {
			answered = answered || e.Response.Answer.Kind != rpc.AnswerUnassessed
			answered = answered || errors.Is(e.Response.Err(), rpc.ErrMalformedResponse) || errors.Is(e.Response.Err(), rpc.ErrAnchorMismatch)
		}
		if !answered {
			state.collectErr = pool.ErrAllSourcesDown
			for _, e := range state.emissions {
				if errors.Is(e.Response.Err(), pool.ErrChainIDMismatch) {
					state.collectErr = pool.ErrChainIDMismatch
					break
				}
			}
		}
	}
	state.admitted = true
}
