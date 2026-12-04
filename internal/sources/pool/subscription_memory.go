package pool

import (
	"context"
	"fmt"

	"github.com/codermaybe/ethguard/internal/jsonsafe"
	upstream "github.com/codermaybe/ethguard/internal/sources/transport"
	"github.com/codermaybe/ethguard/rpc"
)

// CheckSubscriptionRead checks the fixed subscription fleet without dialing.
// It retains membership and requires the connection owner of every duplex
// source; the stream will later own its separate retained capacity.
func (p *Pool) CheckSubscriptionRead(responseLimit, identityResponseLimit int64) error {
	if err := validateReadLimits(responseLimit, identityResponseLimit); err != nil {
		return err
	}
	if responseLimit == 0 || identityResponseLimit == 0 {
		return fmt.Errorf("pool: controlled subscriptions require positive response and identity limits: %w", rpc.ErrInvalidRequest)
	}
	p.mu.RLock()
	defer p.mu.RUnlock()
	if p.closed {
		return ErrClosed
	}
	found := false
	for _, source := range p.sources {
		if !source.supportsSubscriptions {
			continue
		}
		found = true
		if source.connectionReadLimit <= 0 {
			return fmt.Errorf("pool: controlled subscription source has no frozen duplex ceiling: %w", upstream.ErrBoundedReadUnsupported)
		}
		if err := checkBoundedReadMembers([]*Source{source}, responseLimit, identityResponseLimit); err != nil {
			return err
		}
	}
	if !found {
		return ErrNoSubscriptionSource
	}
	return nil
}

// CallWithLimits is a single same-source request preserving rpc.Response.
// The caller owns a complete round and its deadline; this seam neither retries
// a local failure nor projects away protocol errors needed by receipt voting.
func (s *Source) CallWithLimits(ctx context.Context, responseLimit, identityResponseLimit int64, method string, args ...any) rpc.Response {
	failed := func(err error) rpc.Response { return rpc.Response{Exchange: rpc.Exchange{Cause: err}} }
	if err := ctx.Err(); err != nil {
		return failed(err)
	}
	if err := validateReadLimits(responseLimit, identityResponseLimit); err != nil {
		return failed(err)
	}
	if responseLimit == 0 || identityResponseLimit == 0 {
		return failed(fmt.Errorf("pool: controlled same-source call requires both response limits: %w", rpc.ErrInvalidRequest))
	}
	if err := checkBoundedReadMembers([]*Source{s}, responseLimit, identityResponseLimit); err != nil {
		return failed(err)
	}
	release, err := s.acquireRequest(ctx)
	if err != nil {
		return failed(err)
	}
	response, rtt := collectWithSlot(ctx, s, method, args, release, responseLimit, identityResponseLimit)
	accountAttempt(s, response.Err(), rtt, Disposition(response, ctx.Err(), ctx.Err()).HealthDelta)
	return response
}

// SubscribeWithLimits uses an admitted setup round and a separately retained
// cleanup control owner. The transport must not retain the setup round itself.
// Both owners are supplied by the subscription before this method can dial.
func (s *Source) SubscribeWithLimits(ctx context.Context, policy upstream.NotificationPolicy, limits upstream.SubscriptionCallLimits, identityResponseLimit int64, kind string, args ...any) (upstream.Subscription, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := validateReadLimits(limits.SetupResponseLimit, identityResponseLimit); err != nil {
		return nil, err
	}
	if limits.SetupResponseLimit == 0 || identityResponseLimit == 0 || limits.CleanupResponseLimit <= 0 || limits.CleanupResponseLimit > jsonsafe.MaxBodyBytes || limits.MaxIDBytes == 0 || limits.MaxRequestBytes <= 0 || limits.MaxRequestBytes > jsonsafe.MaxBodyBytes {
		return nil, fmt.Errorf("pool: controlled subscription requires complete setup and cleanup limits: %w", rpc.ErrInvalidRequest)
	}
	if !s.supportsSubscriptions || s.connectionReadLimit <= 0 {
		return nil, upstream.ErrBoundedReadUnsupported
	}
	if err := checkBoundedReadMembers([]*Source{s}, limits.SetupResponseLimit, identityResponseLimit, limits.CleanupResponseLimit); err != nil {
		return nil, err
	}
	release, err := s.acquireRequest(ctx)
	if err != nil {
		return nil, err
	}
	defer release()
	client, err := s.clientForCall(ctx)
	if err != nil {
		if shouldRecordFailure(ctx, err) {
			s.recordFailedCall(err)
		}
		return nil, err
	}
	subscriber, ok := client.(upstream.BoundedSubscriptionCaller)
	if !ok {
		return nil, fmt.Errorf("pool: transport has no bounded subscription call capability: %w", upstream.ErrBoundedReadUnsupported)
	}
	if err := checkBoundedReadTransport(client); err != nil {
		return nil, err
	}
	if err := s.verifyChainID(ctx, client, identityResponseLimit); err != nil {
		s.noteFailedExchange(client, ctx, err)
		return nil, err
	}
	stream, err := subscriber.SubscribeWithLimits(ctx, policy, limits, kind, args...)
	if err != nil {
		s.noteFailedExchange(client, ctx, err)
	}
	return stream, err
}
