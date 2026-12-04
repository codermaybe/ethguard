// Package streamrpc owns duplex JSON-RPC calls and bounded subscriptions.
// Physical connections own framing, write serialization and cancellation.
package streamrpc

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/codermaybe/ethguard/internal/sources/transport"
	"github.com/codermaybe/ethguard/internal/sources/transport/jsonrpc/rpcwire"
)

// WriteOutcome reports the disposition of one complete-message write.
// Its zero value is terminal; a failure never promises how much was sent.
type WriteOutcome uint8

const (
	// WriteFailed requires connection retirement and a non-nil error.
	WriteFailed WriteOutcome = iota
	// WriteSkipped is cancellation before writing, without damaging the connection.
	// Its error must match the caller's non-nil ctx.Err().
	WriteSkipped
	// WriteComplete means the complete message was written locally, with all
	// write-cancellation callbacks settled. Its error must be nil.
	WriteComplete
)

// MessageConn transfers independently owned complete messages. Read failure
// is terminal. Close unblocks reads, writes and write-gate waiters immediately;
// draining RPC calls belongs to Transport.Close. A failed write seals the
// physical write side before releasing its gate, including control writes.
// Complete does not promise remote receipt or execution.
type MessageConn interface {
	ReadMessage() ([]byte, error)
	WriteMessage(context.Context, []byte) (WriteOutcome, error)
	Close() error
}

// Options bounds notifications received before a subscription ID is known.
// Zero values select finite defaults.
type Options struct {
	Memory          transport.MemoryObservation
	PendingMessages int
	PendingBytes    uint64
	// ResponseLimit is the physical connection's complete-message ceiling.
	// Zero leaves bounded unary calls unavailable; ordinary Call is unchanged.
	ResponseLimit int64
}

var ErrTransportClosed = fmt.Errorf("streamrpc: transport closed: %w", transport.ErrConnectionClosed)
var ErrNotificationBackpressure = transport.ErrNotificationBackpressure

// New takes ownership of conn and starts its sole reader. The connection must
// already be established; no reconnect or replay occurs within this owner.
func New(conn MessageConn, opts Options) *Transport {
	t := &Transport{
		conn: conn, memory: opts.Memory, ids: rpcwire.NewIDGen(), pending: make(map[string]pendingCall),
		responseLimit: opts.ResponseLimit, done: make(chan struct{}),
		streams:              make(map[*NotificationStream]struct{}),
		subscriptionIDs:      make(map[string]*NotificationStream),
		pendingNotifications: make(map[string][]Notification),
		pendingMessagesLimit: opts.PendingMessages, pendingBytesLimit: opts.PendingBytes,
	}
	go t.readLoop()
	return t
}

type frameResult struct {
	frame json.RawMessage
	err   error
	// received records a complete associated frame, even when its local cap
	// prevented delivery to the protocol decoder.
	received bool
}

type pendingCall struct {
	waiter chan frameResult
	limit  int64
}
