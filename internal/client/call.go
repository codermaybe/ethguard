package client

import (
	"context"

	"github.com/codermaybe/ethguard/internal/runtime"
	"github.com/codermaybe/ethguard/rpc"
)

// Call is the generic decision entry for declared executable reads. The
// allow-list is the existing catalog / read-plan registry — the single
// source of truth the typed methods drive — and the route check completes
// before any network contact: write methods (with a pointer to
// SendRawTransaction for eth_sendRawTransaction), unregistered, unimplemented,
// and subscription methods fail locally with ErrInvalidRequest. A declared
// read whose plan failed to compile is absent from the registry and fails
// closed the same way; the pool's Forward stays an internal execution
// capability, not a public bypass for unknown methods.
//
// A registered read keeps its own method contract through Call: selection,
// pending-local, and explicit single-source Forwarded semantics are the
// method's, and Call never upgrades them. The success JSON rides
// result.Decision.Value — Call adds no second business-value return — and
// CallResult.Err equals the trailing error. Call is not the typed safety
// entry: it applies no typed object decoding and makes no corroboration
// demand beyond the method's own contract.
func (c *Client) Call(ctx context.Context, method string, params ...any) (CallResult, error) {
	_, result, err := executeOperation(c, ctx, runtime.CallEntryGenericRead, method, func(e *execution) (struct{}, CallResult, error) {
		release, err := e.reservation.AcquireProcessing(e.ctx)
		if err != nil {
			return struct{}{}, CallResult{}, err
		}
		checked, err := func() (rpc.Decision, error) {
			defer release()
			return e.reservation.CheckInput(method, params)
		}()
		if err != nil {
			return struct{}{}, CallResult{Decision: decisionOf(checked)}, err
		}
		decision, err := c.runtime.Read(e.ctx, rpc.Request{Method: method, Params: params}, e.reservation)
		return struct{}{}, CallResult{Decision: decision}, err
	})
	return result, err
}
