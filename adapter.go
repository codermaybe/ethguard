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

// TryAdapterSubscription shares the native owner's complete setup and stream
// admission with the built-in channel adapter.
func (c *Client) TryAdapterSubscription(ctx context.Context, declaration adapterbridge.SubscriptionDeclaration, work func(context.Context, *Client, adapterbridge.SubscriptionScope) error) adapterbridge.SubscriptionOutcome {
	if c == nil || c.impl == nil {
		return adapterbridge.SubscriptionOutcome{}
	}
	var invoke func(context.Context, *client.Client, adapterbridge.SubscriptionScope) error
	if work != nil {
		invoke = func(ctx context.Context, view *client.Client, scope adapterbridge.SubscriptionScope) error {
			defer func() { work = nil }()
			return work(ctx, &Client{impl: view}, scope)
		}
	}
	return c.impl.TryAdapterSubscription(ctx, declaration, invoke)
}

// ObserveAdapterOperation records an ordinary built-in adapter operation.
func (c *Client) ObserveAdapterOperation(declaration adapterbridge.Declaration, work func(*Client)) {
	if work == nil {
		return
	}
	if c == nil || c.impl == nil {
		work(c)
		return
	}
	c.impl.ObserveAdapterOperation(declaration, func(view *client.Client) { work(&Client{impl: view}) })
}

// ObserveAdapterSubscription records ordinary setup and bridge ownership.
func (c *Client) ObserveAdapterSubscription(declaration adapterbridge.SubscriptionDeclaration, work func(*Client, adapterbridge.SubscriptionObservation)) {
	if work == nil {
		return
	}
	if c == nil || c.impl == nil {
		work(c, nil)
		return
	}
	c.impl.ObserveAdapterSubscription(declaration, func(view *client.Client, scope adapterbridge.SubscriptionObservation) {
		work(&Client{impl: view}, scope)
	})
}
