package ethadapter

import (
	"context"
	"fmt"
	"time"

	"github.com/codermaybe/ethguard"
	"github.com/codermaybe/ethguard/internal/client/adapterbridge"
	"github.com/codermaybe/ethguard/internal/subscription/bridge"
	ethereum "github.com/ethereum/go-ethereum"
)

func startSubscription[E, T any](c *Client, ctx context.Context, kind adapterbridge.SubscriptionKind, method string, ch chan<- T,
	check func(adapterbridge.InputLimits) (adapterbridge.InputShape, error), measure func() (uint64, bool), from func() error, clearInput func(),
	setup func(context.Context, *ethguard.Client) (nativeSubscription[E], error),
	convert func(E) ([]T, ConversionReport, error), audit func(E) *SubscriptionAudit,
) (ethereum.Subscription, error) {
	var started time.Time
	if c.observing() {
		started = time.Now()
	}
	var subscription *channelSubscription[T]
	if c != nil && c.core != nil {
		out := c.core.TryAdapterSubscription(ctx, adapterbridge.SubscriptionDeclaration{Kind: kind}, func(opCtx context.Context, core *ethguard.Client, scope adapterbridge.SubscriptionScope) error {
			// native AcquireResident releases setup A before it returns. The
			// scope's input token covers From until this work stack exits.
			defer clearInput()
			if err := scope.Prepare(check, from); err != nil {
				return err
			}
			if ch == nil {
				return fmt.Errorf("%w: nil subscription channel", ethguard.ErrInvalidRequest)
			}
			stream, err := scope.Stream()
			if err != nil {
				return err
			}
			fixed, err := stream.Reserve(stream.FixedBytes())
			if err != nil {
				return err
			}
			bound := false
			var flow *subscriptionFlow[E, T]
			defer func() {
				if !bound {
					if subscription != nil {
						subscription.Stop()
						subscription = nil
					}
					flow = nil
					fixed.Release()
				}
			}()
			var setupCtx context.Context
			if err := fixed.Process(opCtx, func() error {
				subscription = newChannelSubscription[T]()
				setupCtx, subscription.delivery = bridge.WithSetup(opCtx, subscription) //nolint:fatcontext // Construct this single setup context under the fixed processing permit before handing it to native setup.
				flow = &subscriptionFlow[E, T]{client: c, sub: subscription, stream: stream, fixed: fixed, controlled: true, method: method, started: started, channel: ch, convert: convert, audit: audit}
				return nil
			}); err != nil {
				return err
			}
			if err := scope.Bind(subscription, flow.runControlled); err != nil {
				return err
			}
			bound = true
			flow.native, err = setup(setupCtx, core)
			if err != nil {
				return err
			}
			if err := fixed.Process(opCtx, func() error {
				flow.basis = flow.native.Basis()
				if c.observing() {
					flow.observationCtx = context.WithoutCancel(ctx)
					flow.setupCtx = ctx
					flow.setupObserved = c.prepareSubscriptionObservation(method, &SubscriptionAudit{Phase: "setup", Basis: flow.basis}, ConversionReport{}, nil, nil)
				}
				return nil
			}); err != nil {
				return err
			}
			return scope.Commit()
		})
		if out.Handled {
			if out.Committed {
				return subscription, nil
			}
			// Try joins rollback and detach before returning normal setup
			// failure. Only an empty, fixed-size observation crosses that cut.
			if c.observing() {
				c.observeSubscription(ctx, method, started, &SubscriptionAudit{Phase: "setup"}, ConversionReport{}, out.CoreErr, out.AdapterErr)
			}
			if out.AdapterErr != nil {
				return nil, out.AdapterErr
			}
			return nil, out.CoreErr
		}
	}
	// Preserve ordinary From -> nil owner -> nil channel error precedence.
	var result ethereum.Subscription
	var resultErr error
	c.Core().ObserveAdapterSubscription(adapterbridge.SubscriptionDeclaration{Kind: kind}, func(core *ethguard.Client, observation adapterbridge.SubscriptionObservation) {
		var input adapterbridge.ObservationLease
		if observation != nil {
			bytes, overflow := measure()
			input = observation.Input(bytes, overflow, overflow)
		}
		defer releaseSubscriptionObservation(input)
		defer clearInput()
		preErr := from()
		result, resultErr = startChannelObserved(c, ctx, method, ch, preErr, func(setupCtx context.Context) (nativeSubscription[E], error) {
			return setup(setupCtx, core)
		}, convert, audit, observation)
	})
	return result, resultErr
}
