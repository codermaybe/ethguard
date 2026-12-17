package read

import (
	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/rpc"
)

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
