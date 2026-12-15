package read

import (
	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/rpc"
)

// Every read runs one execution plan through the fixed invocation pipeline.
// Registered methods supply their plans; unknown methods use forwardPlan.

// forwardPlan is the explicit forward semantics for a method outside the
// registry: one bounded single-source attempt, the first usable answer wins,
// and no agreement is claimed (decision 0002). It rides the same fixed phase
// pipeline with an empty declaration set — no validation, no reference, no
// admission hook, no projection.
func forwardPlan(method string) adjudication.ReadPlan {
	return adjudication.ReadPlan{Method: method, Workload: adjudication.WorkloadSmall, Engine: adjudication.ForwardEngine()}
}

// WithPlans installs explicit contracts. Missing or mixed execution fails
// during local preparation; only unregistered methods use forwardPlan.
func WithPlans(plans map[string]adjudication.ReadPlan) Option {
	return func(a *Aggregator) {
		for method, plan := range plans {
			// The registry key owns the wire identity, including for injected plans.
			plan.Method = method
			a.plans[method] = plan
		}
	}
}

// planPendingLocalRoute is the plan's pending-local routing check, computed
// once at prepare time from the final prepared request: a pending request
// shape on a pending-observation method resolves as a node-local
// observation, except in Forwarded mode, where the pending shape still
// forwards. Its result freezes into the invocation; nothing recomputes it
// from the parameters after preparation.
func planPendingLocalRoute(plan *adjudication.ReadPlan, prepared rpc.Request, snap adjudication.Corroboration) bool {
	if plan.Pending.Mode != adjudication.PendingObserve {
		return false
	}
	if !pendingLocalShape(plan.Pending.Pos, prepared) {
		return false
	}
	return snap.Mode != rpc.CorroborationForwarded
}

// pendingLocalShape reports whether the prepared request addresses pending
// state at the declared position. It routes through the rpc package's single
// pending-grammar authority so the observe mode recognizes exactly the
// spellings the refuse path and the request validators recognize: raw
// strings, surrounding space, JSON strings, and EIP-1898 objects.
func pendingLocalShape(pos int, prepared rpc.Request) bool {
	if pos < 0 || pos >= len(prepared.Params) {
		return false
	}
	return rpc.IsPendingReference(prepared.Params[pos])
}
