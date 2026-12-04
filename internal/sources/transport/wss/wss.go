// Package wss implements EthGuard's minimal WebSocket JSON-RPC transport
// adapter. It is a raw-call connection with an opt-in bounded notification
// subscription capability. The shared streamrpc owner handles request-ID
// demultiplexing, per-call cancellation, notification budgets and lifecycle.
//
// The WebSocket wire itself — HTTP Upgrade handshake, frame codec, and
// connection lifecycle — lives in adapters/native and uses the Go standard
// library only; see docs/design/wss-wire-contract.md.
//
// Response frames are validated by internal/sources/transport/jsonrpc/rpcwire, the same project-owned
// codec the native HTTP adapter uses, so protocol errors keep the exact
// error-data presence (missing, null, value) the wire carried. This adapter
// does not change any adjudication semantics: method policy, quorum,
// reference, and typed projection stay above the Transport seam.
package wss

import (
	"context"
	"fmt"
	"net/url"
	"time"

	"github.com/codermaybe/ethguard/internal/sources/transport"
	"github.com/codermaybe/ethguard/internal/sources/transport/jsonrpc/streamrpc"
	"github.com/codermaybe/ethguard/internal/sources/transport/wss/adapters/native"
)

// DefaultReadLimit bounds one inbound message. It matches the audited HTTP
// response bound so no layer admits a body another layer would reject purely
// on size.
const DefaultReadLimit = native.DefaultReadLimit

const defaultHandshakeTimeout = 10 * time.Second

// ErrTransportClosed is returned for calls on a closed or broken transport.
// It wraps the neutral lifecycle sentinel so core packages classify the
// lifecycle without importing this adapter.
var ErrTransportClosed = streamrpc.ErrTransportClosed

// ErrNotificationBackpressure identifies a bounded notification queue
// overflow without changing unary transport errors.
var ErrNotificationBackpressure = streamrpc.ErrNotificationBackpressure

// Dialer dials one long-lived WebSocket JSON-RPC connection for ws and wss
// URLs.
type Dialer struct {
	// ReadLimit bounds one inbound frame. Zero selects DefaultReadLimit.
	ReadLimit int64
	// MessageTimeout starts at the first frame-header byte and covers all
	// fragments and interleaved controls. Zero keeps ordinary behavior.
	MessageTimeout time.Duration
	// HandshakeTimeout bounds the WebSocket handshake. Zero selects the
	// audited default.
	HandshakeTimeout time.Duration
	// PendingMessages/PendingBytes bound all pre-bind notifications on this
	// connection. Zero selects the finite transport defaults.
	PendingMessages int
	PendingBytes    uint64
	BeginMemory     func() transport.MemoryObservation
}

// NewDialer returns the raw WSS adapter factory. The composition root selects
// it for ws(s) endpoints, including those with an inferred transport.
func NewDialer() Dialer { return Dialer{} }

// DialContext implements transport.Dialer. The connection is established
// once; calls share it for the transport's lifetime. No automatic reconnect
// is attempted: a broken connection fails its pending calls and rejects new
// ones (the Geth reconnect semantics are a separate contract).
func (d Dialer) DialContext(ctx context.Context, rawURL string) (transport.Transport, error) {
	var observation transport.MemoryObservation
	if d.BeginMemory != nil {
		observation = d.BeginMemory()
	}
	transferred := false
	defer func() {
		if !transferred && observation != nil {
			observation.Release()
		}
	}()
	endpoint, err := url.Parse(rawURL)
	if err != nil {
		return nil, fmt.Errorf("wss: parse endpoint: %w", err)
	}
	switch endpoint.Scheme {
	case "ws", "wss":
	default:
		return nil, fmt.Errorf("wss: no known transport for URL scheme %q", endpoint.Scheme)
	}
	handshake := d.HandshakeTimeout
	if handshake <= 0 {
		handshake = defaultHandshakeTimeout
	}
	conn, err := native.DialRawWithMessageTimeout(ctx, rawURL, handshake, d.ReadLimit, d.MessageTimeout)
	if err != nil {
		return nil, err
	}
	transferred = true
	return &Transport{Transport: streamrpc.New(conn, streamrpc.Options{
		PendingMessages: d.PendingMessages, PendingBytes: d.PendingBytes, Memory: observation,
		ResponseLimit: d.ConnectionReadLimit(),
	})}, nil
}

// Transport binds the shared duplex RPC owner to the WebSocket wire.
type Transport struct{ *streamrpc.Transport }
type Notification = transport.Notification
type NotificationStream = streamrpc.NotificationStream
type Subscription = streamrpc.Subscription

var _ transport.Transport = (*Transport)(nil)
var _ transport.Dialer = Dialer{}
