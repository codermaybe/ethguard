package ethguard

import (
	"context"

	"github.com/codermaybe/ethguard/internal/client"
	"github.com/codermaybe/ethguard/internal/client/adapterbridge"
)

// TryAdapterOperation is the built-in adapter's explicit shared-owner bridge.
// Its internal contract does not expose configuration or runtime capabilities.
func (c *Client) TryAdapterOperation(ctx context.Context, declaration adapterbridge.Declaration, work func(context.Context, *Client, adapterbridge.Scope) error, observe func(context.Context, CallResult, adapterbridge.Outcome)) adapterbridge.Outcome {
	if c == nil || c.impl == nil {
		return adapterbridge.Outcome{}
	}
	var invoke func(context.Context, *client.Client, adapterbridge.Scope) error
	if work != nil {
		invoke = func(ctx context.Context, view *client.Client, scope adapterbridge.Scope) error {
			return work(ctx, &Client{impl: view}, scope)
		}
	}
	return c.impl.TryAdapterOperation(ctx, declaration, invoke, observe)
}
