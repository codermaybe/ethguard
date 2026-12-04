package client

import (
	"context"
	"fmt"

	"github.com/codermaybe/ethguard/ethapi"
	"github.com/codermaybe/ethguard/internal/client/adapterbridge"
	"github.com/codermaybe/ethguard/internal/runtime"
	sub "github.com/codermaybe/ethguard/internal/subscription"
	"github.com/codermaybe/ethguard/internal/subscription/bridge"
)

// beginSubscription attaches built-in channel delivery before native setup
// starts and binds both forms of progress to one status entry.
func (c *Client) beginSubscription(ctx context.Context, method string) (context.Context, *sub.DeliveryStatus, error) {
	if c.runtime.CallMemoryEnabled() && method != "eth_subscribe:newHeads" && method != "eth_subscribe:logs" && method != "eth_subscribe:transactionReceipts" {
		if c.isClosed() {
			return ctx, nil, ErrPoolClosed
		}
		_, _, err := c.runtime.BeginCall(ctx, runtime.CallEntryUnsupported, method)
		return ctx, nil, err
	}
	setup := bridge.FromContext(ctx)
	if setup == nil {
		ctx, progress := c.subscriptionStatus.Start(ctx, method, false)
		return ctx, progress, nil
	}
	detach, ok := c.delivery.Attach(setup.Worker())
	if !ok {
		return ctx, nil, ErrPoolClosed
	}
	ctx, progress := c.subscriptionStatus.Start(ctx, method, true)
	setup.Bind(detach, progress)
	return ctx, progress, nil
}

// subscriptionSources captures the fixed bounded-subscription membership used by one
// subscription. The returned identities are stable for the pool lifetime;
// source health never changes this denominator.
func (c *Client) subscriptionSources() ([]sub.Source, error) {
	if c.isClosed() {
		return nil, ErrPoolClosed
	}
	return c.runtime.SubscriptionSources()
}

// SubscribeNewHead opens a typed stream of atomic path changes.
func (c *Client) SubscribeNewHead(ctx context.Context, policies ...sub.HeadSubscriptionPolicy) (*sub.HeadSubscription, error) {
	releaseObservation := c.observeSubscriptionSetup(adapterbridge.SubscriptionHeads, 0, false)
	defer releaseObservation()
	if c.adapter != nil {
		return nil, errAdapterOperation
	}
	if len(policies) > 1 {
		return nil, fmt.Errorf("%w: at most one subscription policy", ErrInvalidRequest)
	}
	policy := sub.DefaultHeadSubscriptionPolicy()
	if len(policies) == 1 {
		policy = policies[0]
	}
	if c.subscriptionAdapter != nil {
		return adapterSubscribe(c, ctx, adapterbridge.SubscriptionHeads, defaultAdapterHeadPolicy(policy), "eth_subscribe:newHeads", func(setupCtx context.Context, resources sub.Resources) (*sub.HeadSubscription, error) {
			return sub.NewHead(c.lifeCtx, setupCtx, c.subscriptionSources, policy, c.Mode(), resources)
		})
	}
	if c.runtime.CallMemoryEnabled() && c.isClosed() {
		return nil, ErrPoolClosed
	}
	resources, releaseSetup, err := c.runtime.BeginSubscriptionSetup(ctx, policy)
	if err != nil {
		return nil, err
	}
	defer releaseSetup()
	ctx, progress, err := c.beginSubscription(ctx, "eth_subscribe:newHeads")
	if err != nil {
		return nil, err
	}
	stream, err := sub.NewHeadObserved(c.lifeCtx, ctx, c.subscriptionSources, policy, c.Mode(), resources, c.subscriptionObservationOptions())
	if err != nil {
		progress.StopCore(err)
	}
	return stream, err
}

// SubscribeFilterLogs follows the committed Head path from its birth anchor.
// Each Next result is a complete path delta, including zero-match blocks.
// Numeric/hash filters select that live path without replaying old history;
// crossing toBlock does not stop reorg tracking. latest is live, while safe,
// finalized, pending and unknown filter extensions are rejected locally.
func (c *Client) SubscribeFilterLogs(ctx context.Context, q ethapi.FilterQuery, policies ...sub.LogsSubscriptionPolicy) (*sub.LogsSubscription, error) {
	var inputBytes uint64
	var inputOverflow bool
	if !c.runtime.CallMemoryEnabled() {
		inputBytes, inputOverflow = observedLogsInput(q)
	}
	releaseObservation := c.observeSubscriptionSetup(adapterbridge.SubscriptionLogs, inputBytes, inputOverflow)
	defer releaseObservation()
	if c.adapter != nil {
		return nil, errAdapterOperation
	}
	if len(policies) > 1 {
		return nil, fmt.Errorf("%w: at most one subscription policy", ErrInvalidRequest)
	}
	policy := sub.DefaultLogsSubscriptionPolicy()
	if len(policies) == 1 {
		policy = policies[0]
	}
	if c.subscriptionAdapter != nil {
		return adapterSubscribe(c, ctx, adapterbridge.SubscriptionLogs, defaultAdapterLogsPolicy(policy), "eth_subscribe:logs", func(setupCtx context.Context, resources sub.Resources) (*sub.LogsSubscription, error) {
			return sub.NewLogs(c.lifeCtx, setupCtx, c.subscriptionSources, q, policy, c.Mode(), resources)
		})
	}
	if c.runtime.CallMemoryEnabled() && c.isClosed() {
		return nil, ErrPoolClosed
	}
	resources, releaseSetup, err := c.runtime.BeginContentSubscriptionSetup(ctx, policy.Head, policy.MaxResponseBytes)
	if err != nil {
		return nil, err
	}
	defer releaseSetup()
	ctx, progress, err := c.beginSubscription(ctx, "eth_subscribe:logs")
	if err != nil {
		return nil, err
	}
	stream, err := sub.NewLogsObserved(c.lifeCtx, ctx, c.subscriptionSources, q, policy, c.Mode(), resources, c.subscriptionObservationOptions())
	if err != nil {
		progress.StopCore(err)
	}
	return stream, err
}

// SubscribeTransactionReceipts follows the committed Head path from birth.
// nil, unset, and empty transaction hashes select all live receipts. A nonempty
// filter selects complete, proven block receipts locally; no older history is
// replayed. Each Next result atomically includes retractions and empty blocks.
func (c *Client) SubscribeTransactionReceipts(ctx context.Context, q *ethapi.TransactionReceiptsQuery, policies ...sub.ReceiptsSubscriptionPolicy) (*sub.ReceiptsSubscription, error) {
	var inputBytes uint64
	var inputOverflow bool
	if !c.runtime.CallMemoryEnabled() {
		inputBytes, inputOverflow = observedReceiptsInput(q)
	}
	releaseObservation := c.observeSubscriptionSetup(adapterbridge.SubscriptionReceipts, inputBytes, inputOverflow)
	defer releaseObservation()
	if c.adapter != nil {
		return nil, errAdapterOperation
	}
	if len(policies) > 1 {
		return nil, fmt.Errorf("%w: at most one subscription policy", ErrInvalidRequest)
	}
	policy := sub.DefaultReceiptsSubscriptionPolicy()
	if len(policies) == 1 {
		policy = policies[0]
	}
	if c.subscriptionAdapter != nil {
		return adapterSubscribe(c, ctx, adapterbridge.SubscriptionReceipts, defaultAdapterReceiptsPolicy(policy), "eth_subscribe:transactionReceipts", func(setupCtx context.Context, resources sub.Resources) (*sub.ReceiptsSubscription, error) {
			return sub.NewReceipts(c.lifeCtx, setupCtx, c.subscriptionSources, q, policy, c.Mode(), resources)
		})
	}
	if c.runtime.CallMemoryEnabled() && c.isClosed() {
		return nil, ErrPoolClosed
	}
	resources, releaseSetup, err := c.runtime.BeginContentSubscriptionSetup(ctx, policy.Head, policy.MaxResponseBytes)
	if err != nil {
		return nil, err
	}
	defer releaseSetup()
	ctx, progress, err := c.beginSubscription(ctx, "eth_subscribe:transactionReceipts")
	if err != nil {
		return nil, err
	}
	stream, err := sub.NewReceiptsObserved(c.lifeCtx, ctx, c.subscriptionSources, q, policy, c.Mode(), resources, c.subscriptionObservationOptions())
	if err != nil {
		progress.StopCore(err)
	}
	return stream, err
}
