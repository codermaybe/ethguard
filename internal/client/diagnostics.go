package client

import (
	"context"

	"github.com/codermaybe/ethguard/internal/runtime"
	"github.com/codermaybe/ethguard/rpc"
)

// SourceSnapshot is a value copy of one configured member's identity and health.
// Error causes in Health are immutable shared values.
type SourceSnapshot = runtime.SourceSnapshot

// Sources returns configured members in construction order, including members
// currently paused by scheduling gates. Each call owns its returned slice.
func (c *Client) Sources() []SourceSnapshot {
	return c.runtime.Sources()
}

// Sample sends one raw diagnostic request to each currently eligible source.
// It uses the collection timeout and the default cooldown and latest-tip gates,
// accounts transport health, and returns source order without method admission,
// reference establishment, or adjudication. Evidence is empty. Observations are
// retained when collection also returns an error.
//
// Parameters are frozen before dispatch. Returned result and protocol-error
// bytes are complete and caller-owned; error causes are immutable shared values.
func (c *Client) Sample(ctx context.Context, method string, params ...any) ([]rpc.Observation, error) {
	if c.runtime.CallMemoryEnabled() {
		if c.isClosed() {
			return nil, ErrPoolClosed
		}
		_, _, err := c.runtime.BeginCall(ctx, runtime.CallEntryUnsupported, method)
		return nil, err
	}
	ctx, done := c.operationContext(ctx)
	defer done()
	if c.isClosed() {
		return nil, ErrPoolClosed
	}
	observations, err := c.runtime.Sample(ctx, method, params)
	return observations, mapLifecycleError(ctx, err)
}
