package streamrpc

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"time"

	"github.com/codermaybe/ethguard/internal/sources/transport"
	"github.com/codermaybe/ethguard/internal/sources/transport/jsonrpc/rpcwire"
	"github.com/codermaybe/ethguard/rpc"
)

// Subscription is the connection-side handle returned by Subscribe. It keeps the
// notification stream and the server-side subscription ID together so
// Unsubscribe can be idempotent and always releases both resources.
type Subscription struct {
	transport *Transport
	stream    *NotificationStream
	id        string
	limits    transport.SubscriptionCallLimits
	once      sync.Once
}

func (s *Subscription) Events() <-chan Notification { return s.stream.Events() }
func (s *Subscription) Err() <-chan error           { return s.stream.Err() }

func (s *Subscription) Unsubscribe() {
	s.once.Do(func() {
		s.stream.Unsubscribe()
		// Best effort: the stream is always closed locally even when the
		// server-side unsubscribe cannot be delivered because the socket died.
		if s.transport != nil {
			s.transport.unsubscribeServerWithLimits(s.id, s.limits)
		}
		if s.limits != (transport.SubscriptionCallLimits{}) {
			// Teardown is the last owner of the retained server ID. The stream's
			// pump has exited and removed its map binding before this cleanup.
			s.stream.mu.Lock()
			s.stream.owner.mu.Lock()
			s.stream.subscriptionID = ""
			s.stream.policy.Reserve = nil
			s.stream.owner.mu.Unlock()
			s.stream.mu.Unlock()
			s.id = ""
			s.transport = nil
		}
	})
}

func (t *Transport) unsubscribeServer(id string) {
	t.unsubscribeServerWithLimits(id, transport.SubscriptionCallLimits{})
}

func (t *Transport) unsubscribeServerWithLimits(id string, limits transport.SubscriptionCallLimits) {
	if limits != (transport.SubscriptionCallLimits{}) && !subscriptionIDFits(id, limits) {
		t.abort(fmt.Errorf("streamrpc: subscription id cannot fit bounded teardown: %w: %w", rpc.ErrMemoryBudget, transport.ErrConnectionClosed))
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var ok bool
	if limits == (transport.SubscriptionCallLimits{}) {
		_ = t.Call(ctx, "eth_unsubscribe", id).Decode(&ok)
	} else {
		_ = t.CallBounded(ctx, limits.CleanupResponseLimit, "eth_unsubscribe", id).Decode(&ok)
	}
}

// Subscribe opens an eth namespace subscription and binds its notifications
// to a bounded stream. It is intentionally outside the unary Transport
// interface; callers must opt into the subscription capability explicitly.
func (t *Transport) Subscribe(ctx context.Context, kind string, args ...any) (*Subscription, error) {
	return t.subscribe(ctx, transport.NotificationPolicy{Messages: 256, Bytes: defaultNotificationBytes, MaxMessageBytes: defaultNotificationBytes}, kind, args...)
}
func (t *Transport) SubscribeBounded(ctx context.Context, p transport.NotificationPolicy, kind string, args ...any) (transport.Subscription, error) {
	sub, err := t.subscribe(ctx, p, kind, args...)
	if err != nil {
		return nil, err
	}
	return sub, nil
}
func (t *Transport) subscribe(ctx context.Context, policy transport.NotificationPolicy, kind string, args ...any) (*Subscription, error) {
	return t.subscribeWithLimits(ctx, policy, transport.SubscriptionCallLimits{}, kind, args...)
}

func (t *Transport) SubscribeWithLimits(ctx context.Context, policy transport.NotificationPolicy, limits transport.SubscriptionCallLimits, kind string, args ...any) (transport.Subscription, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if kind != "newHeads" || len(args) != 0 || !t.subscriptionLimitsSupported(limits) {
		return nil, transport.ErrBoundedReadUnsupported
	}
	sub, err := t.subscribeWithLimits(ctx, policy, limits, kind, args...)
	if err != nil {
		return nil, err
	}
	return sub, nil
}

func (t *Transport) subscriptionLimitsSupported(limits transport.SubscriptionCallLimits) bool {
	if limits.SetupResponseLimit <= 0 || limits.CleanupResponseLimit <= 0 || limits.SetupResponseLimit > rpcwire.MaxBodyBytes || limits.CleanupResponseLimit > rpcwire.MaxBodyBytes || limits.SetupResponseLimit > t.responseLimit || limits.CleanupResponseLimit > t.responseLimit || limits.MaxIDBytes == 0 || limits.MaxIDBytes > uint64(limits.SetupResponseLimit) || limits.MaxRequestBytes <= 0 || limits.MaxRequestBytes > rpcwire.MaxBodyBytes {
		return false
	}
	// The largest uint64 request ID plus the fixed eth_unsubscribe envelope
	// takes 84 bytes. Any source string byte needs at most six JSON bytes.
	return limits.MaxIDBytes <= (^uint64(0)-84)/6 && 6*limits.MaxIDBytes+84 <= uint64(limits.MaxRequestBytes)
}

func subscriptionIDFits(id string, limits transport.SubscriptionCallLimits) bool {
	length := uint64(len(id))
	return length > 0 && length <= limits.MaxIDBytes && length <= (^uint64(0)-84)/6 && limits.MaxRequestBytes > 0 && 6*length+84 <= uint64(limits.MaxRequestBytes)
}

func (t *Transport) subscribeWithLimits(ctx context.Context, policy transport.NotificationPolicy, limits transport.SubscriptionCallLimits, kind string, args ...any) (*Subscription, error) {
	t.mu.Lock()
	var release func()
	if !t.closed && !t.closing && t.memory != nil {
		release = t.memory.Retain()
	}
	t.mu.Unlock()
	if release != nil {
		defer release()
	}
	if kind == "" {
		return nil, fmt.Errorf("streamrpc: empty subscription kind")
	}
	// The setup context bounds eth_subscribe only. The stream remains alive
	// until Unsubscribe, owner Close, or a transport failure. It registers
	// with the pending placeholder from birth, so no other subscription's
	// notification can land here during the eth_subscribe round trip; the
	// first server push for this subscription (which can outrun the
	// response) buffers at the transport level and is flushed on bind.
	stream, err := t.openNotificationStreamPolicy(context.WithoutCancel(ctx), "", 0, policy, pendingSubscriptionID)
	if err != nil {
		return nil, err
	}
	var id string
	params := make([]any, 0, len(args)+1)
	params = append(params, kind)
	params = append(params, args...)
	response, written := t.callWithLimit(ctx, limits.SetupResponseLimit, "eth_subscribe", params...)
	if err := response.Decode(&id); err != nil {
		stream.Unsubscribe()
		if ctx.Err() != nil || limits != (transport.SubscriptionCallLimits{}) {
			err = t.cancelSubscribeSetupWithLimits(response, written, err, limits)
		}
		return nil, err
	}
	if id == "" {
		stream.Unsubscribe()
		if limits != (transport.SubscriptionCallLimits{}) {
			err := fmt.Errorf("streamrpc: bounded subscribe returned empty id: %w", transport.ErrConnectionClosed)
			t.abort(err)
			return nil, err
		}
		return nil, fmt.Errorf("streamrpc: eth_subscribe returned empty id")
	}
	if limits != (transport.SubscriptionCallLimits{}) && !subscriptionIDFits(id, limits) {
		stream.Unsubscribe()
		err := fmt.Errorf("streamrpc: subscription id cannot fit bounded teardown: %w: %w", rpc.ErrMemoryBudget, transport.ErrConnectionClosed)
		t.abort(err)
		return nil, err
	}
	if !stream.bindSubscriptionID(id) {
		stream.mu.Lock()
		cause := stream.terminal
		stream.mu.Unlock()
		stream.Unsubscribe()
		t.unsubscribeServerWithLimits(id, limits)
		if cause == nil {
			cause = ErrNotificationBackpressure
		}
		return nil, cause
	}
	return &Subscription{transport: t, stream: stream, id: id, limits: limits}, nil
}

// cancelSubscribeSetup retires only resources that the canceled call could
// have created. The response can retain an associated answer even when Decode
// returns the exchange's cancellation; consume that answer without replacing
// its communication facts.
func (t *Transport) cancelSubscribeSetup(response rpc.Response, written callWrite, cause error) error {
	return t.cancelSubscribeSetupWithLimits(response, written, cause, transport.SubscriptionCallLimits{})
}

func (t *Transport) cancelSubscribeSetupWithLimits(response rpc.Response, written callWrite, cause error, limits transport.SubscriptionCallLimits) error {
	if written.writeFailed {
		// write has already aborted. Even an associated subscription ID cannot
		// make that socket usable, and no unsubscribe may be written on it.
		return fmt.Errorf("streamrpc: subscribe setup: %w: %w", cause, transport.ErrConnectionClosed)
	}
	if !written.messageComplete || response.Answer.Kind == rpc.AnswerProtocolError {
		return cause
	}
	if response.Answer.Kind == rpc.AnswerResult {
		var id string
		if err := json.Unmarshal(response.Answer.Result, &id); err == nil && id != "" && (limits == (transport.SubscriptionCallLimits{}) || subscriptionIDFits(id, limits)) {
			t.unsubscribeServerWithLimits(id, limits)
			return cause
		}
	}
	// Once written, an unanswered request may have created a server-side
	// subscription with an unknown ID. Retiring the socket releases it.
	err := fmt.Errorf("streamrpc: subscribe setup: %w: %w", cause, transport.ErrConnectionClosed)
	t.abort(err)
	return err
}

// SubscribeCapability adapts the concrete stream subscription to the optional
// transport capability without widening the unary Transport interface.
func (t *Transport) SubscribeCapability(ctx context.Context, kind string, args ...any) (transport.Subscription, error) {
	sub, err := t.Subscribe(ctx, kind, args...)
	if err != nil {
		return nil, err
	}
	return sub, nil
}
