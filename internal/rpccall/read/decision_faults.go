package read

import "github.com/codermaybe/ethguard/rpc"

// attachFaults adds collection diagnostics. Source attribution is already
// projected by the authoritative Outcome.
func (state *invocationState) attachFaults(decision *rpc.Decision) {
	if state.collectErr != nil {
		decision.Faults = append(decision.Faults, CollectFault(state.collectErr))
		decision.CollectionFaults = collectionFaultList(state.collectErr)
	}
}
