package read

import (
	"fmt"

	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/internal/sources/transport"
	"github.com/codermaybe/ethguard/rpc"
)

// ReceiveLimits is the root owner's immutable receive ceiling for one call.
// Both fields must be positive for a bounded call. The zero value preserves
// ordinary execution. These limits are not proof of resource admission.
type ReceiveLimits struct {
	ResponseLimit         int64
	IdentityResponseLimit int64
}

// checkReceiveLimits runs before preparation, serialization or reference I/O.
// Runtime owns admission; this check prevents an unsupported read shape from
// bypassing bounded reception through a reference or method callback.
func (a *Aggregator) checkReceiveLimits(state *invocationState, req rpc.Request) error {
	if state.limits == (ReceiveLimits{}) {
		return nil
	}
	if err := state.ctx.Err(); err != nil {
		return err
	}
	if err := a.pool.CheckBoundedRead(state.limits.ResponseLimit, state.limits.IdentityResponseLimit); err != nil {
		return err
	}
	if a.fullCoreDiagnostics || state.collector != nil {
		return fmt.Errorf("rpc: diagnostics have no bounded-read reservation: %w", transport.ErrBoundedReadUnsupported)
	}
	if state.plan.Workload != adjudication.WorkloadQuantityNoParams {
		return fmt.Errorf("rpc: read has no supported workload declaration: %w", transport.ErrBoundedReadUnsupported)
	}
	if len(req.Params) != 0 {
		return fmt.Errorf("rpc: quantity workload requires no parameters: %w", rpc.ErrInvalidRequest)
	}
	return state.plan.ValidateExecution()
}
