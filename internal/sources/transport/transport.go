// Package transport is the Port-only physical home of the connection seam:
// the Transport and Dialer interfaces pool consumes, and the neutral
// sentinels core packages classify on. It owns no adapter implementation —
// native adapters live in internal/sources/transport/{http,wss,ipc}.
package transport

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"time"

	"github.com/codermaybe/ethguard/rpc"
)

// Transport is one long-lived upstream connection. It deliberately exposes
// only a raw JSON-RPC call, the chain identity probe used by source admission,
// and lifecycle close. Each call returns
// communication progress and a distinct protocol answer in rpc.Response.
type Transport interface {
	Call(context.Context, string, ...any) rpc.Response
	ChainID(context.Context) (*big.Int, error)
	Close()
}

// BoundedCaller applies an invocation's local response ceiling before decoding.
// Implementations must make cancellation interrupt both header and body reads.
// A local rejection affects this call only and never poisons a shared connection.
type BoundedCaller interface {
	CallBounded(context.Context, int64, string, ...any) rpc.Response
}

// BoundedIdentityProber bounds the complete identity-probe response before
// decoding it. Its ceiling is independent of the subsequent business call.
type BoundedIdentityProber interface {
	ChainIDBounded(context.Context, int64) (*big.Int, error)
}

// ConnectionReadLimiter exposes a duplex connection's complete-message ceiling
// without dialing. Both its factory and established transport report the same
// resolved value so a local call ceiling can be checked before any network I/O.
type ConnectionReadLimiter interface {
	ConnectionReadLimit() int64
}

// ConnectionLifecycle reports actual reader retirement, including abort fanout
// and disposal of connection-owned receive buffers. Close only requests drain.
// Active unary writes remain owned by their calls; delivered stream events and
// responses retain their own owners after this signal closes.
type ConnectionLifecycle interface {
	Done() <-chan struct{}
}

// BodyLimitError preserves whether an oversized response crossed a local
// method ceiling or the transport's connection/protocol limit.
type BodyLimitError struct {
	Source LimitSource
	Limit  int64
}

type LimitSource string

const (
	LocalMethodCap LimitSource = "local_method_cap"
	WireLimit      LimitSource = "wire_limit"
)

func (e *BodyLimitError) Error() string {
	return fmt.Sprintf("transport: response exceeds %s limit %d", e.Source, e.Limit)
}
func (e *BodyLimitError) Is(target error) bool {
	return target == ErrBodyTooLarge || (e.Source == LocalMethodCap && target == rpc.ErrMemoryBudget)
}

// Dialer creates one long-lived Transport for an endpoint.
type Dialer interface {
	DialContext(context.Context, string) (Transport, error)
}

// BoundedReadDialer declares both BoundedCaller and BoundedIdentityProber
// support without opening a connection. Pool freezes the selected factory's
// declaration, then checks its actual Transport before any identity probe.
type BoundedReadDialer interface {
	Dialer
	SupportsBoundedReads() bool
}

// ErrBoundedReadUnsupported is a local adapter capability/configuration
// failure. It is neither exhausted memory nor evidence of a provider fault.
var ErrBoundedReadUnsupported = errors.New("transport: bounded read capability unavailable")

// BoundedSubscriberDialer declares subscription capability without opening a
// connection. Pool snapshots this property at construction, then checks the
// actual Transport's BoundedSubscriber capability when establishing a stream.
type BoundedSubscriberDialer interface {
	Dialer
	SupportsBoundedSubscriptions() bool
}

// Notification is one decoded JSON-RPC subscription notification.
type Notification struct {
	// SourceID and Generation are optional opaque correlation tags owned by the
	// stream creator. Empty SourceID and zero Generation leave the corresponding
	// tag unspecified. Transport may copy these tags onto notifications but does
	// not assign their namespace any business meaning.
	SourceID       string
	Generation     uint64
	Method         string
	SubscriptionID string
	Result         json.RawMessage
	Raw            json.RawMessage
	ReceivedAt     time.Time
	// Release returns raw-byte ownership after the receiver finishes decoding.
	Release func()
}

type NotificationPolicy struct {
	Messages               int
	Bytes, MaxMessageBytes uint64
	Reserve                func(uint64) (func(), error)
}
type BoundedSubscriber interface {
	SubscribeBounded(context.Context, NotificationPolicy, string, ...any) (Subscription, error)
}

// SubscriptionCallLimits bounds the setup and best-effort teardown exchanges.
// Their caller owns setup work and a separate resident teardown allowance until
// Unsubscribe returns. MaxIDBytes bounds the decoded server ID retained between
// those exchanges; MaxRequestBytes is checked before encoding that ID again.
type SubscriptionCallLimits struct {
	SetupResponseLimit, CleanupResponseLimit int64
	MaxIDBytes                               uint64
	MaxRequestBytes                          int64
}

// BoundedSubscriptionCaller closes the control-call gap in BoundedSubscriber.
// The controlled entry currently supports the fixed newHeads request shape.
type BoundedSubscriptionCaller interface {
	SubscribeWithLimits(context.Context, NotificationPolicy, SubscriptionCallLimits, string, ...any) (Subscription, error)
}

// Subscription is the transport-neutral lifecycle surface consumed by the
// subscription owner. Notifications retain their raw JSON for that owner to
// validate and project.
type Subscription interface {
	Events() <-chan Notification
	Err() <-chan error
	Unsubscribe()
}

// Subscriber is an optional transport capability. It deliberately lives
// beside Transport so adding subscriptions does not widen every unary fake
// and adapter in the repository.
type Subscriber interface {
	SubscribeCapability(context.Context, string, ...any) (Subscription, error)
}

// ErrConnectionClosed is the neutral sentinel for a call attempted on a
// transport after Close. Every adapter maps its own closed-connection error
// onto this sentinel so core packages classify the lifecycle without knowing
// the adapter. Close is idempotent, and calls already in flight are governed
// by their own context, not by Close.
var ErrConnectionClosed = errors.New("transport: connection closed")

// ErrBodyTooLarge classifies a response body that exceeded the capture or
// read byte-count limit. An oversized body is never handed to a decoder as if
// it were a complete JSON-RPC response: the transport fails the call with
// this error instead, so no adapter vouches for truncated bytes.
var ErrBodyTooLarge = errors.New("transport: response body exceeds limit")

// ErrNotificationBackpressure identifies a bounded notification queue overflow.
var ErrNotificationBackpressure = errors.New("transport: notification backpressure")
