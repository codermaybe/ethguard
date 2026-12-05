package streamrpc

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"sync"

	"github.com/codermaybe/ethguard/internal/sources/transport"
	"github.com/codermaybe/ethguard/internal/sources/transport/jsonrpc/rpcwire"
	"github.com/codermaybe/ethguard/rpc"
)

// Transport is one duplex JSON-RPC connection. One reader goroutine decodes
// inbound frames; calls are safe for concurrent use.
type Transport struct {
	conn   MessageConn
	memory transport.MemoryObservation
	ids    *rpcwire.IDGen

	mu                                    sync.Mutex
	pending                               map[string]pendingCall
	streams                               map[*NotificationStream]struct{}
	subscriptionIDs                       map[string]*NotificationStream
	pendingNotifications                  map[string][]Notification
	pendingNotificationOrder              []string
	setupStreams                          map[*NotificationStream]bool
	pendingMessagesLimit, pendingMessages int
	pendingBytesLimit, pendingBytes       uint64
	closing                               bool
	closed                                bool
	responseLimit                         int64
	done                                  chan struct{}
	readerExited                          bool
	fanouts                               int
	doneClosed                            bool

	socketOnce sync.Once
}

var _ transport.Transport = (*Transport)(nil)

// Call performs one unary exchange on the shared socket. Only a frame
// associated with this request can advance it beyond Started.
func (t *Transport) Call(ctx context.Context, method string, args ...any) rpc.Response {
	response, _ := t.call(ctx, method, args...)
	return response
}

// CallBounded limits this call's complete response after association under the
// pending lock. A local excess rejects only this call and leaves the wire usable.
func (t *Transport) CallBounded(ctx context.Context, limit int64, method string, args ...any) rpc.Response {
	if err := ctx.Err(); err != nil {
		return rpc.Response{Exchange: rpc.Exchange{Cause: err}}
	}
	if limit <= 0 || limit > rpcwire.MaxBodyBytes || t.responseLimit <= 0 || limit > t.responseLimit {
		return rpc.Response{Exchange: rpc.Exchange{Cause: fmt.Errorf("streamrpc: local response ceiling %d exceeds connection capability %d: %w", limit, t.responseLimit, transport.ErrBoundedReadUnsupported)}}
	}
	response, _ := t.callWithLimit(ctx, limit, method, args...)
	return response
}

func (t *Transport) ConnectionReadLimit() int64 { return t.responseLimit }

// Done closes only after the sole reader and its terminal cleanup have exited.
func (t *Transport) Done() <-chan struct{} { return t.done }

// callWrite records only this call's physical write path. Its zero value is
// deliberately not WriteFailed: admission and encoding can stop before a write.
type callWrite struct {
	messageComplete bool
	writeFailed     bool
}

// call also reports physical request-write progress for subscription
// setup cleanup. ExchangeStarted alone cannot supply this fact: execution
// starts before acquiring the writer, and does not promise delivery.
func (t *Transport) call(ctx context.Context, method string, args ...any) (rpc.Response, callWrite) {
	return t.callWithLimit(ctx, 0, method, args...)
}

func (t *Transport) callWithLimit(ctx context.Context, limit int64, method string, args ...any) (rpc.Response, callWrite) {
	exchange := rpc.Exchange{}
	failed := func(err error) rpc.Response {
		if cerr := ctx.Err(); cerr != nil {
			err = cerr
		}
		exchange.Cause = err
		return rpc.Response{Exchange: exchange}
	}
	if err := ctx.Err(); err != nil {
		return failed(err), callWrite{}
	}
	t.mu.Lock()
	closed := t.closed || t.closing
	var release func()
	if !closed && t.memory != nil {
		release = t.memory.Retain()
	}
	t.mu.Unlock()
	if release != nil {
		defer release()
	}
	if closed {
		return failed(ErrTransportClosed), callWrite{}
	}
	id := t.ids.Next()
	body, err := rpcwire.EncodeRequest(id, method, args)
	if err != nil {
		return failed(fmt.Errorf("streamrpc: encode request: %w", err)), callWrite{}
	}
	waiter := make(chan frameResult, 1)
	t.mu.Lock()
	if t.closed || t.closing {
		t.mu.Unlock()
		return failed(ErrTransportClosed), callWrite{}
	}
	t.pending[string(id)] = pendingCall{waiter: waiter, limit: limit}
	t.mu.Unlock()
	exchange.Progress = rpc.ExchangeStarted
	complete := func(frame frameResult, cause error) rpc.Response {
		if frame.received {
			exchange.Progress = rpc.ExchangeCompleted
		}
		if frame.err != nil {
			return failed(frame.err)
		}
		exchange.Progress = rpc.ExchangeCompleted
		if cerr := ctx.Err(); cerr != nil {
			cause = cerr
		}
		exchange.Cause = cause
		return rpcwire.CompleteCall(frame.frame, id, exchange)
	}
	written, err := t.write(ctx, body)
	if written.writeFailed {
		// The pending entry was registered before writing and this call has
		// not removed it. Either the reader delivered under mu, or the first
		// abort took ownership of that entry under mu and will deliver its
		// error, even if it is still closing the physical connection. Wait
		// for that sole owner rather than racing a non-blocking drain.
		return complete(<-waiter, err), written
	}
	if err != nil {
		t.removePending(string(id))
		return failed(err), written
	}
	select {
	case frame := <-waiter:
		return complete(frame, nil), written
	case <-ctx.Done():
		// Synchronize removal with read-loop association. An already associated
		// frame remains a fact even when cancellation wins final error delivery.
		t.mu.Lock()
		delete(t.pending, string(id))
		select {
		case frame := <-waiter:
			t.mu.Unlock()
			return complete(frame, nil), written
		default:
			t.mu.Unlock()
			t.drainCloseIfSettled()
			return failed(ctx.Err()), written
		}
	}
}

var errWriteContract = errors.New("streamrpc: invalid MessageConn write result")

// write validates the physical owner's disposition against one cancellation
// snapshot. Only an explicitly skipped, canceled write leaves the socket usable.
func (t *Transport) write(ctx context.Context, body []byte) (callWrite, error) {
	outcome, err := t.conn.WriteMessage(ctx, body)
	canceled := ctx.Err()
	switch {
	case outcome == WriteComplete && err == nil:
		return callWrite{messageComplete: true}, nil
	case outcome == WriteSkipped && canceled != nil && errors.Is(err, canceled):
		return callWrite{}, err
	case outcome == WriteFailed && err != nil:
		// A physical failure never promises how much of the request was sent.
	default:
		contractErr := fmt.Errorf("%w: outcome=%d, error=%v", errWriteContract, outcome, err)
		if err != nil {
			err = errors.Join(contractErr, err)
		} else {
			err = contractErr
		}
	}
	writeErr := fmt.Errorf("streamrpc: write request: %w: %w", err, transport.ErrConnectionClosed)
	t.abort(writeErr)
	return callWrite{writeFailed: true}, writeErr
}

// drainCloseIfSettled marks the transport closed and closes the socket when
// a requested close has drained its last pending response. The drain
// condition is the one Close-vs-pending rule both the delivered-response and
// the close paths apply.
func (t *Transport) drainCloseIfSettled() {
	t.mu.Lock()
	closeSocket := t.closing && !t.closed && len(t.pending) == 0
	if closeSocket {
		t.closed = true
	}
	t.mu.Unlock()
	if closeSocket {
		t.closeSocket()
	}
}

func (t *Transport) removePending(id string) {
	t.mu.Lock()
	delete(t.pending, id)
	t.mu.Unlock()
	t.drainCloseIfSettled()
}

// readLoop owns the socket's read side. A delivered frame is matched to its
// pending call by request ID; notifications and unknown IDs are ignored. Any
// read failure ends the connection: a partial or oversized frame cannot be
// resynchronized, so every pending call fails and new calls are rejected.
//
// The ID is read with a streaming decoder so a frame carrying a valid prefix
// and trailing garbage still reaches its caller; rpcwire, not the demux,
// owns the malformed-response classification.
func (t *Transport) readLoop() {
	defer t.finishReader()
	for {
		message, err := t.conn.ReadMessage()
		if err != nil {
			t.abort(t.classifyReadError(err))
			return
		}
		var envelope struct {
			ID json.RawMessage `json:"id"`
		}
		if json.NewDecoder(bytes.NewReader(message)).Decode(&envelope) != nil || len(envelope.ID) == 0 {
			t.dispatchNotification(message)
			message = nil //nolint:ineffassign,wastedassign // Drop notification input before the next read can block on an idle connection.
			continue
		}
		id := string(envelope.ID)
		t.mu.Lock()
		pending, associated := t.pending[id]
		delete(t.pending, id)
		if associated {
			result := frameResult{received: true}
			if pending.limit > 0 && int64(len(message)) > pending.limit {
				result.err = &transport.BodyLimitError{Source: transport.LocalMethodCap, Limit: pending.limit}
			} else {
				// A three-index slice would only hide a larger backing allocation.
				// Tighten at most once, after the local cap and cancellation checks.
				if cap(message) != len(message) {
					tight := make([]byte, len(message))
					copy(tight, message)
					message = tight
				}
				result.frame = message
			}
			pending.waiter <- result
		}
		t.mu.Unlock()
		// The next ReadMessage may block indefinitely on an idle connection.
		// Do not retain a response whose call may already have released it.
		message = nil //nolint:ineffassign,wastedassign // End this reader's ownership before the next potentially indefinite read.
		if associated {
			// MessageConn delivered this message in an independent buffer that
			// nobody else holds: the envelope's id is consumed before the
			// handover, notifications decode into their own copies, and the
			// pending entry was deleted above so this is the only delivery.
			// Ownership transfers to the waiter, which reads the frame once
			// inside rpcwire.CompleteCall.
			t.drainCloseIfSettled()
		}
	}
}

func (t *Transport) finishReader() {
	t.closeSocket()
	if buffers, ok := t.conn.(interface{ ReleaseReadBuffers() }); ok {
		buffers.ReleaseReadBuffers()
	}
	t.mu.Lock()
	t.readerExited = true
	memory := t.finishRetirementLocked()
	t.mu.Unlock()
	if memory != nil {
		memory.Release()
	}
}

// A writer can own abort while the reader wakes from socket closure. Every
// terminal fanout retains its own snapshot until completion; read-loop exit
// alone does not dispose of those maps or a concurrent Close's stream slice.
func (t *Transport) finishFanout() {
	t.mu.Lock()
	t.fanouts--
	memory := t.finishRetirementLocked()
	t.mu.Unlock()
	if memory != nil {
		memory.Release()
	}
}

func (t *Transport) finishRetirementLocked() transport.MemoryObservation {
	if !t.readerExited || t.fanouts != 0 || t.doneClosed {
		return nil
	}
	t.pending = nil
	t.streams = nil
	t.subscriptionIDs = nil
	t.setupStreams = nil
	t.pendingNotifications = nil
	t.pendingNotificationOrder = nil
	t.pendingMessages, t.pendingBytes = 0, 0
	t.doneClosed = true
	close(t.done)
	return t.memory
}

func (t *Transport) classifyReadError(err error) error {
	t.mu.Lock()
	closed := t.closed
	t.mu.Unlock()
	if closed {
		return ErrTransportClosed
	}
	return fmt.Errorf("streamrpc: connection lost: %w: %w", err, transport.ErrConnectionClosed)
}

// abort marks the connection unusable and fails every pending call with the
// same cause. It is the single fan-out point for read limits, peer
// disconnects, and write failures. Closing the socket here also unblocks a
// reader still waiting on a broken write path, so the goroutine cannot leak.
func (t *Transport) abort(err error) {
	t.mu.Lock()
	if t.closed {
		t.mu.Unlock()
		return
	}
	// The first closer owns failure delivery. Closing the socket wakes the
	// reader; its consequential read error must not replace this cause in
	// notification streams before this abort reaches their finish calls.
	t.closed = true
	t.closing = true
	t.fanouts++
	pending := t.pending
	t.pending = nil
	t.clearPendingNotificationsLocked()
	streams := make([]*NotificationStream, 0, len(t.streams))
	for stream := range t.streams {
		streams = append(streams, stream)
	}
	t.mu.Unlock()
	defer t.finishFanout()
	t.closeSocket()
	for _, stream := range streams {
		stream.finish(err)
	}
	for _, waiter := range pending {
		waiter.waiter <- frameResult{err: err}
	}
}

func (t *Transport) closeSocket() {
	t.socketOnce.Do(func() { _ = t.conn.Close() })
}

// ChainID implements transport.Transport through a plain eth_chainId call.
func (t *Transport) ChainID(ctx context.Context) (*big.Int, error) {
	return decodeChainID(t.Call(ctx, "eth_chainId"))
}

func (t *Transport) ChainIDBounded(ctx context.Context, limit int64) (*big.Int, error) {
	return decodeChainID(t.CallBounded(ctx, limit, "eth_chainId"))
}

func decodeChainID(response rpc.Response) (*big.Int, error) {
	var raw string
	if err := response.Decode(&raw); err != nil {
		return nil, err
	}
	value, err := rpc.ParseHexQuantity(raw)
	if err != nil {
		return nil, err
	}
	return new(big.Int).SetUint64(value), nil
}

// Close blocks new calls and releases the socket after all in-flight calls
// finish or cancel. In-flight calls remain governed by their own contexts,
// matching the transport Port contract; a peer failure can still abort them
// immediately. Close is idempotent.
func (t *Transport) Close() {
	t.mu.Lock()
	t.closing = true
	t.fanouts++
	streams := make([]*NotificationStream, 0, len(t.streams))
	for stream := range t.streams {
		streams = append(streams, stream)
	}
	t.clearPendingNotificationsLocked()
	closeSocket := len(t.pending) == 0
	if closeSocket {
		t.closed = true
	}
	t.mu.Unlock()
	defer t.finishFanout()
	for _, stream := range streams {
		stream.Unsubscribe()
	}
	if closeSocket {
		t.closeSocket()
	}
}
