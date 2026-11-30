package native

// These adapters are deliberately test-only and use the versions pinned in
// go.mod. These tests qualify MessageConn consumer behavior, not interchangeable
// wire implementations: handshake acceptance, masking, frame-versus-message
// limits, close codes and protocol-error/control-frame timing are not equated.
// Both libraries can emit protocol/limit/control replies outside adapter gates.

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
	"unicode/utf8"

	"github.com/codermaybe/ethguard/internal/transport"
	"github.com/codermaybe/ethguard/internal/transport/streamrpc"
	"github.com/gorilla/websocket"
)

// gorillaMessageConn exposes only the three MessageConn operations. writeErr is
// protected by gate, including the pong/close handlers installed at construction.
// No concurrent callback assigns Gorilla's ordinary writeDeadline field.
// Gorilla's own protocol-error replies remain a wire-level difference above.
type gorillaMessageConn struct {
	conn      *websocket.Conn
	gate      chan struct{}
	done      chan struct{}
	closeOnce sync.Once
	writeErr  error
	readErr   error // Sole reader only.
}

var _ streamrpc.MessageConn = (*gorillaMessageConn)(nil)

func newGorillaMessageConn(conn *websocket.Conn, limit int64) *gorillaMessageConn {
	if limit <= 0 {
		limit = DefaultReadLimit
	}
	c := &gorillaMessageConn{conn: conn, gate: make(chan struct{}, 1), done: make(chan struct{})}
	conn.SetReadLimit(limit)
	conn.SetPingHandler(func(data string) error {
		return c.writeControl(websocket.PongMessage, []byte(data))
	})
	conn.SetCloseHandler(func(code int, _ string) error {
		return c.writeControl(websocket.CloseMessage, websocket.FormatCloseMessage(code, ""))
	})
	return c
}

func (c *gorillaMessageConn) ReadMessage() ([]byte, error) {
	if c.readErr != nil {
		return nil, c.readErr
	}
	kind, body, err := c.conn.ReadMessage()
	if err == nil {
		switch {
		case kind != websocket.TextMessage:
			err = errors.New("gorilla message adapter: non-text message")
		case !utf8.Valid(body):
			err = errors.New("gorilla message adapter: invalid text UTF-8")
		default:
			// Gorilla's ReadMessage allocates the complete message independently;
			// ownership transfers without another copy or a retained scratch buffer.
			return body, nil
		}
	}
	if errors.Is(err, websocket.ErrReadLimit) {
		err = errors.Join(err, transport.ErrBodyTooLarge)
	}
	c.readErr = errors.Join(err, transport.ErrConnectionClosed)
	_ = c.Close()
	return nil, c.readErr
}

func (c *gorillaMessageConn) lockWriter(ctx context.Context) error {
	select {
	case <-c.done:
		return transport.ErrConnectionClosed
	default:
	}
	select {
	case c.gate <- struct{}{}:
		return nil
	case <-c.done:
		return transport.ErrConnectionClosed
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (c *gorillaMessageConn) WriteMessage(ctx context.Context, body []byte) (streamrpc.WriteOutcome, error) {
	if err := c.lockWriter(ctx); err != nil {
		if ctx.Err() != nil && errors.Is(err, ctx.Err()) {
			return streamrpc.WriteSkipped, ctx.Err()
		}
		return streamrpc.WriteFailed, err
	}
	defer func() { <-c.gate }()
	if c.writeErr != nil {
		return streamrpc.WriteFailed, c.writeErr
	}
	select {
	case <-c.done:
		return streamrpc.WriteFailed, transport.ErrConnectionClosed
	default:
	}
	if err := ctx.Err(); err != nil {
		return streamrpc.WriteSkipped, err
	}
	deadline := time.Now().Add(maxWriteWait)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	// Only the gate holder sets this Gorilla field. Cancellation instead uses
	// Close, which Gorilla explicitly permits concurrently with all operations.
	err := c.conn.SetWriteDeadline(deadline)
	if err == nil {
		callbackDone := make(chan struct{})
		stop := context.AfterFunc(ctx, func() {
			_ = c.Close()
			close(callbackDone)
		})
		err = c.conn.WriteMessage(websocket.TextMessage, body)
		if !stop() {
			// Even a complete, nil physical write is terminal if the closing
			// callback won. Join before publishing the outcome or releasing gate.
			<-callbackDone
			err = errors.Join(err, ctx.Err(), transport.ErrConnectionClosed)
		}
	}
	if err == nil {
		return streamrpc.WriteComplete, nil
	}
	c.writeErr = errors.Join(err, transport.ErrConnectionClosed)
	_ = c.Close()
	return streamrpc.WriteFailed, c.writeErr
}

func (c *gorillaMessageConn) writeControl(kind int, body []byte) error {
	ctx, cancel := context.WithTimeout(context.Background(), controlWriteTimeout)
	defer cancel()
	if err := c.lockWriter(ctx); err != nil {
		return err
	}
	defer func() { <-c.gate }()
	if c.writeErr != nil {
		return c.writeErr
	}
	select {
	case <-c.done:
		return transport.ErrConnectionClosed
	default:
	}
	if err := c.conn.WriteControl(kind, body, time.Now().Add(controlWriteTimeout)); err != nil {
		c.writeErr = errors.Join(err, transport.ErrConnectionClosed)
		_ = c.Close()
		return c.writeErr
	}
	return nil
}

func (c *gorillaMessageConn) Close() error {
	var err error
	c.closeOnce.Do(func() {
		close(c.done)
		err = c.conn.Close()
	})
	return err
}

// The wrappers observe/control actual net.Pipe I/O; they never replace library
// framing or fabricate a successful physical write. Hooks are installed before
// starting concurrent operations, after the real library opening handshake.
type messageContractRaw struct {
	net.Conn
	writes      atomic.Int32
	afterWrite  func(int, error)
	beforeClose func()
	closeHook   sync.Once
}

func (c *messageContractRaw) Write(body []byte) (int, error) {
	c.writes.Add(1)
	n, err := c.Conn.Write(body)
	if c.afterWrite != nil {
		c.afterWrite(n, err)
	}
	return n, err
}

func (c *messageContractRaw) Close() error {
	c.closeHook.Do(func() {
		if c.beforeClose != nil {
			c.beforeClose()
		}
	})
	return c.Conn.Close()
}

type messageContractPair struct {
	conn   streamrpc.MessageConn
	peer   net.Conn
	raw    *messageContractRaw
	reader *frameReader
}

func newMessageContractPair(t *testing.T, factory string, limit int64) *messageContractPair {
	t.Helper()
	client, peer := net.Pipe()
	raw := &messageContractRaw{Conn: client}
	t.Cleanup(func() { _ = client.Close(); _ = peer.Close() })
	var conn streamrpc.MessageConn
	switch factory {
	case "owned":
		if limit <= 0 {
			limit = DefaultReadLimit
		}
		conn = newConn(&handshakeResult{conn: raw, br: bufio.NewReader(raw)}, limit)
	case "gorilla", "coder":
		// The pinned library performs and validates a complete HTTP Upgrade
		// over the pipe. No DNS, network listener or external service.
		upgraded := make(chan error, 1)
		go func() {
			request, err := http.ReadRequest(bufio.NewReader(peer))
			if err != nil {
				upgraded <- err
				return
			}
			key := request.Header.Get("Sec-WebSocket-Key")
			accept := sha1.Sum([]byte(key + websocketGUID))
			_, err = fmt.Fprintf(peer, "HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: %s\r\n\r\n", base64.StdEncoding.EncodeToString(accept[:]))
			upgraded <- err
		}()
		if factory == "coder" {
			httpTransport := &http.Transport{
				DialContext: func(context.Context, string, string) (net.Conn, error) {
					return raw, nil
				},
			}
			t.Cleanup(httpTransport.CloseIdleConnections)
			native, err := dialCoderMessageContract(t.Context(), "ws://message-contract.invalid/", &http.Client{
				Transport:     httpTransport,
				CheckRedirect: rejectCoderMessageContractRedirect,
			})
			if err != nil {
				t.Fatalf("coder pipe handshake: %v", err)
			}
			conn = newCoderMessageConn(native, limit)
		} else {
			dialer := websocket.Dialer{
				HandshakeTimeout: 5 * time.Second,
				NetDialContext: func(context.Context, string, string) (net.Conn, error) {
					return raw, nil
				},
			}
			native, _, err := dialer.DialContext(t.Context(), "ws://message-contract.invalid/", nil)
			if err != nil {
				t.Fatalf("Gorilla pipe handshake: %v", err)
			}
			conn = newGorillaMessageConn(native, limit)
		}
		if err := <-upgraded; err != nil {
			t.Fatalf("pipe upgrade response: %v", err)
		}
	default:
		t.Fatalf("unknown message connection factory %q", factory)
	}
	// HTTP Upgrade may return before net/http's request writer has unwound.
	// Join that bubble activity before installing raw hooks or resetting counts.
	synctest.Wait()
	raw.writes.Store(0) // Exclude the opening HTTP request, not message writes.
	t.Cleanup(func() { _ = conn.Close() })
	return &messageContractPair{conn: conn, peer: peer, raw: raw, reader: newFrameReader(bufio.NewReader(peer), serverSide, DefaultReadLimit)}
}

type messageContractWrite struct {
	outcome streamrpc.WriteOutcome
	err     error
}

func startMessageContractWrite(conn streamrpc.MessageConn, ctx context.Context, body string) <-chan messageContractWrite {
	done := make(chan messageContractWrite, 1)
	go func() {
		outcome, err := conn.WriteMessage(ctx, []byte(body))
		done <- messageContractWrite{outcome: outcome, err: err}
	}()
	return done
}

// All callers are inside a synctest bubble. Wait establishes that the specific
// operations have blocked/settled; default receives assert prompt completion
// instead of allowing maxWriteWait to hide a missed cancellation wakeup.
func messageContractSettled[T any](t *testing.T, done <-chan T) T {
	t.Helper()
	select {
	case result := <-done:
		return result
	default:
		t.Fatal("controlled message operation did not settle")
		var zero T
		return zero
	}
}

func requireMessageContractWrite(t *testing.T, got messageContractWrite, want streamrpc.WriteOutcome) {
	t.Helper()
	if got.outcome != want || (want == streamrpc.WriteComplete) != (got.err == nil) {
		t.Fatalf("write=(%v, %v), want outcome %v and its required error disposition", got.outcome, got.err, want)
	}
}

func (p *messageContractPair) readText(t *testing.T, want string) []byte {
	t.Helper()
	kind, body, err := p.reader.readMessage(nil)
	if err != nil || kind != opText || (want != "" && string(body) != want) {
		t.Fatalf("peer read=(%#x, %q, %v), want text %q", kind, body, err, want)
	}
	return body
}

func TestMessageConnConsumerContract(t *testing.T) {
	cases := []struct {
		name string
		run  func(*testing.T, string)
	}{
		{name: "skipped_and_completed_writes_keep_next_healthy", run: testMessageContractHealthyWrites},
		{name: "active_cancel_and_queued_failure_never_reenter_raw", run: testMessageContractActiveCancel},
		{name: "close_wakes_reader_writer_and_waiter", run: testMessageContractClose},
		{name: "consumer_skip_and_late_cancel_are_recoverable", run: testMessageContractConsumerHealthy},
		{name: "consumer_active_cancel_retires_all_dependents", run: testMessageContractConsumerFailure},
	}
	for _, factory := range []string{"owned", "gorilla", "coder"} {
		t.Run(factory, func(t *testing.T) {
			for _, tc := range cases {
				t.Run(tc.name, func(t *testing.T) {
					synctest.Test(t, func(t *testing.T) { tc.run(t, factory) })
				})
			}
		})
	}
}

func testMessageContractHealthyWrites(t *testing.T, factory string) {
	p := newMessageContractPair(t, factory, 0)
	firstCtx, cancelFirst := context.WithCancel(t.Context())
	defer cancelFirst()
	first := startMessageContractWrite(p.conn, firstCtx, "first")
	synctest.Wait()
	ctx, cancel := context.WithCancel(t.Context())
	queued := startMessageContractWrite(p.conn, ctx, "skipped")
	synctest.Wait()
	cancel()
	synctest.Wait()
	got := messageContractSettled(t, queued)
	requireMessageContractWrite(t, got, streamrpc.WriteSkipped)
	if ctx.Err() == nil || !errors.Is(got.err, ctx.Err()) || p.raw.writes.Load() != 1 {
		t.Fatalf("queued skip damaged the active write: err=%v raw writes=%d", got.err, p.raw.writes.Load())
	}
	p.readText(t, "first")
	synctest.Wait()
	requireMessageContractWrite(t, messageContractSettled(t, first), streamrpc.WriteComplete)
	cancelFirst() // A completed call must have detached and joined its callback.
	synctest.Wait()
	canceled, cancelCanceled := context.WithCancel(t.Context())
	cancelCanceled()
	got.outcome, got.err = p.conn.WriteMessage(canceled, []byte("pre-canceled"))
	requireMessageContractWrite(t, got, streamrpc.WriteSkipped)
	if !errors.Is(got.err, canceled.Err()) {
		t.Fatalf("pre-canceled skip lost its caller cause: %v", got.err)
	}
	next := startMessageContractWrite(p.conn, t.Context(), "next")
	p.readText(t, "next")
	synctest.Wait()
	requireMessageContractWrite(t, messageContractSettled(t, next), streamrpc.WriteComplete)
	if p.raw.writes.Load() != 2 {
		t.Fatalf("skipped writes reached raw I/O: %d writes", p.raw.writes.Load())
	}
}

func testMessageContractActiveCancel(t *testing.T, factory string) {
	p := newMessageContractPair(t, factory, 0)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	active := startMessageContractWrite(p.conn, ctx, "active")
	synctest.Wait() // net.Pipe has no peer reader: the first physical write blocks.
	queued := startMessageContractWrite(p.conn, t.Context(), "queued")
	synctest.Wait()
	cancel()
	synctest.Wait()
	requireMessageContractWrite(t, messageContractSettled(t, active), streamrpc.WriteFailed)
	requireMessageContractWrite(t, messageContractSettled(t, queued), streamrpc.WriteFailed)
	outcome, err := p.conn.WriteMessage(t.Context(), []byte("late"))
	requireMessageContractWrite(t, messageContractWrite{outcome, err}, streamrpc.WriteFailed)
	if p.raw.writes.Load() != 1 {
		t.Fatalf("a queued/late write crossed the terminal gate: raw writes=%d", p.raw.writes.Load())
	}
}

func testMessageContractClose(t *testing.T, factory string) {
	p := newMessageContractPair(t, factory, 0)
	read := make(chan error, 1)
	go func() { _, err := p.conn.ReadMessage(); read <- err }()
	active := startMessageContractWrite(p.conn, t.Context(), "active")
	synctest.Wait()
	queued := startMessageContractWrite(p.conn, t.Context(), "queued")
	synctest.Wait()
	if err := p.conn.Close(); err != nil {
		t.Fatal(err)
	}
	synctest.Wait()
	if err := messageContractSettled(t, read); err == nil {
		t.Fatal("physical close did not fail the blocked reader")
	}
	requireMessageContractWrite(t, messageContractSettled(t, active), streamrpc.WriteFailed)
	requireMessageContractWrite(t, messageContractSettled(t, queued), streamrpc.WriteFailed)
	if err := p.conn.Close(); err != nil || p.raw.writes.Load() != 1 {
		t.Fatalf("close was not idempotent or allowed a second write: err=%v writes=%d", err, p.raw.writes.Load())
	}
}

type messageContractRequest struct {
	ID     json.RawMessage `json:"id"`
	Method string          `json:"method"`
}

func (p *messageContractPair) readRequest(t *testing.T, method string) messageContractRequest {
	t.Helper()
	var request messageContractRequest
	if err := json.Unmarshal(p.readText(t, ""), &request); err != nil {
		t.Fatal(err)
	}
	if request.Method != method || len(request.ID) == 0 {
		t.Fatalf("peer request=%+v, want method %q and a request ID", request, method)
	}
	return request
}

func (p *messageContractPair) respond(t *testing.T, request messageContractRequest, result string) {
	t.Helper()
	body := []byte(fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"result":%q}`, request.ID, result))
	if _, err := p.peer.Write(rawServerFrame(true, opText, body)); err != nil {
		t.Fatalf("peer response: %v", err)
	}
}

func testMessageContractConsumerHealthy(t *testing.T, factory string) {
	p := newMessageContractPair(t, factory, 0)
	tr := streamrpc.New(p.conn, streamrpc.Options{})
	defer tr.Close()
	firstCtx, cancelFirst := context.WithCancel(t.Context())
	defer cancelFirst()
	first := make(chan error, 1)
	go func() { first <- tr.Call(firstCtx, "first").Decode(nil) }()
	synctest.Wait()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	queued := make(chan error, 1)
	go func() { queued <- tr.Call(ctx, "skipped").Decode(nil) }()
	synctest.Wait()
	cancel()
	synctest.Wait()
	if err := messageContractSettled(t, queued); !errors.Is(err, context.Canceled) {
		t.Fatalf("consumer lost queued cancellation: %v", err)
	}
	p.respond(t, p.readRequest(t, "first"), "first")
	synctest.Wait()
	if err := messageContractSettled(t, first); err != nil {
		t.Fatalf("skip poisoned the active consumer: %v", err)
	}
	cancelFirst()
	synctest.Wait()
	next := make(chan error, 1)
	go func() {
		var result string
		err := tr.Call(t.Context(), "next").Decode(&result)
		if err == nil && result != "next" {
			err = fmt.Errorf("followup result=%q, want next", result)
		}
		next <- err
	}()
	p.respond(t, p.readRequest(t, "next"), "next")
	synctest.Wait()
	if err := messageContractSettled(t, next); err != nil || p.raw.writes.Load() != 2 {
		t.Fatalf("consumer could not reuse healthy connection: err=%v raw writes=%d", err, p.raw.writes.Load())
	}
}

func testMessageContractConsumerFailure(t *testing.T, factory string) {
	p := newMessageContractPair(t, factory, 0)
	tr := streamrpc.New(p.conn, streamrpc.Options{})
	defer tr.Close()
	stream, err := tr.OpenNotificationStream(t.Context(), "source", 1, 2)
	if err != nil {
		t.Fatal(err)
	}
	pending := make(chan error, 1)
	go func() { pending <- tr.Call(t.Context(), "pending").Decode(nil) }()
	p.readRequest(t, "pending") // A complete request is pending without a response.
	synctest.Wait()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	active := make(chan error, 1)
	go func() { active <- tr.Call(ctx, "canceled").Decode(nil) }()
	synctest.Wait() // No peer read: a real physical write is active, not skipped.
	queued := make(chan error, 1)
	go func() { queued <- tr.Call(t.Context(), "queued").Decode(nil) }()
	synctest.Wait()
	cancel()
	synctest.Wait()
	if err := messageContractSettled(t, active); !errors.Is(err, context.Canceled) {
		t.Fatalf("active caller cancellation classification=%v", err)
	}
	for name, done := range map[string]<-chan error{"pending": pending, "queued": queued, "stream": stream.Err()} {
		if err := messageContractSettled(t, done); !errors.Is(err, transport.ErrConnectionClosed) {
			t.Fatalf("%s was not retired with the connection: %v", name, err)
		}
	}
	if err := tr.Call(t.Context(), "late").Decode(nil); !errors.Is(err, transport.ErrConnectionClosed) {
		t.Fatalf("consumer reused a physically canceled connection: %v", err)
	}
	if p.raw.writes.Load() != 2 {
		t.Fatalf("queued/late consumer reached raw after failure: %d writes", p.raw.writes.Load())
	}
}

func TestGorillaMessageConnClosingCallbackWinsSuccessfulWrite(t *testing.T) {
	testMessageContractClosingCallbackWinsSuccessfulWrite(t, "gorilla")
}

func testMessageContractClosingCallbackWinsSuccessfulWrite(t *testing.T, factory string) {
	synctest.Test(t, func(t *testing.T) {
		p := newMessageContractPair(t, factory, 0)
		transferred, releaseWrite := make(chan struct{}), make(chan struct{})
		closing, releaseClose := make(chan struct{}), make(chan struct{})
		unblockWrite := sync.OnceFunc(func() { close(releaseWrite) })
		unblockClose := sync.OnceFunc(func() { close(releaseClose) })
		defer unblockWrite()
		defer unblockClose()
		var physicalErr error
		p.raw.afterWrite = func(n int, err error) {
			if n == 0 && err == nil {
				err = io.ErrNoProgress
			}
			physicalErr = err
			close(transferred)
			<-releaseWrite
		}
		p.raw.beforeClose = func() { close(closing); <-releaseClose }
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		first := startMessageContractWrite(p.conn, ctx, "complete local frame")
		p.readText(t, "complete local frame")
		<-transferred // Actual raw write completed, but the library has not seen nil yet.
		if physicalErr != nil {
			t.Fatalf("fixture did not complete physical writing: %v", physicalErr)
		}
		cancel()
		<-closing      // The cancellation callback has irrevocably entered Close.
		unblockWrite() // Now the library's message write returns nil to the adapter.
		synctest.Wait()
		select {
		case result := <-first:
			t.Fatalf("write published before its closing callback joined: %+v", result)
		default:
		}
		queued := startMessageContractWrite(p.conn, t.Context(), "must not send")
		synctest.Wait()
		if p.raw.writes.Load() != 1 {
			t.Fatal("a second physical write escaped a still-running closing callback")
		}
		unblockClose()
		synctest.Wait()
		got := messageContractSettled(t, first)
		requireMessageContractWrite(t, got, streamrpc.WriteFailed)
		if !errors.Is(got.err, ctx.Err()) {
			t.Fatalf("callback-won failure lost cancellation: %v", got.err)
		}
		requireMessageContractWrite(t, messageContractSettled(t, queued), streamrpc.WriteFailed)
		outcome, err := p.conn.WriteMessage(t.Context(), []byte("late"))
		requireMessageContractWrite(t, messageContractWrite{outcome, err}, streamrpc.WriteFailed)
		if p.raw.writes.Load() != 1 {
			t.Fatal("successful raw writing overrode the terminal closing callback")
		}
	})
}

func TestMessageConnReadsOwnCompleteText(t *testing.T) {
	for _, factory := range []string{"owned", "gorilla", "coder"} {
		t.Run(factory, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				p := newMessageContractPair(t, factory, 0)
				want := [][]byte{[]byte("first"), bytes.Repeat([]byte("a"), 8192), []byte("third"), bytes.Repeat([]byte("z"), 16384)}
				written := make(chan error, 1)
				go func() {
					for i, body := range want {
						wire := rawServerFrame(true, opText, body)
						if i%2 != 0 {
							mid := len(body) / 2
							wire = append(rawServerFrame(false, opText, body[:mid]), rawServerFrame(true, opContinuation, body[mid:])...)
						}
						if _, err := p.peer.Write(wire); err != nil {
							written <- err
							return
						}
					}
					written <- nil
				}()
				var retained [][]byte
				for range want {
					body, err := p.conn.ReadMessage()
					if err != nil {
						t.Fatal(err)
					}
					retained = append(retained, body)
					for i, previous := range retained {
						if !bytes.Equal(previous, want[i]) {
							t.Fatalf("message %d is partial or a later read reused its buffer", i)
						}
					}
				}
				synctest.Wait()
				if err := messageContractSettled(t, written); err != nil {
					t.Fatal(err)
				}
				for i, body := range retained {
					body[0] = '!'
					for j := i + 1; j < len(retained); j++ {
						if !bytes.Equal(retained[j], want[j]) {
							t.Fatalf("mutating delivered buffer %d changed buffer %d", i, j)
						}
					}
				}
			})
		})
	}
}

func TestMessageConnRejectsNonTextAndOversizeWithoutPartialDelivery(t *testing.T) {
	cases := []struct {
		name  string
		limit int64
		wire  []byte
		large bool
	}{
		{name: "binary", wire: rawServerFrame(true, opBinary, []byte("not a text message"))},
		{name: "invalid_utf8", wire: rawServerFrame(true, opText, []byte{0xff})},
		{name: "single_frame_limit", limit: 32, wire: rawServerFrame(true, opText, bytes.Repeat([]byte("a"), 33)), large: true},
		{name: "assembled_limit", limit: 32, wire: append(rawServerFrame(false, opText, bytes.Repeat([]byte("a"), 20)), rawServerFrame(true, opContinuation, bytes.Repeat([]byte("b"), 20))...), large: true},
	}
	for _, factory := range []string{"owned", "gorilla", "coder"} {
		t.Run(factory, func(t *testing.T) {
			for _, tc := range cases {
				t.Run(tc.name, func(t *testing.T) {
					synctest.Test(t, func(t *testing.T) {
						p := newMessageContractPair(t, factory, tc.limit)
						// Drain any protocol close reply; whether one is sent is not
						// part of this consumer-contract equivalence claim.
						drained := make(chan struct{})
						go func() { _, _ = io.Copy(io.Discard, p.peer); close(drained) }()
						written := make(chan struct{})
						go func() { _, _ = p.peer.Write(tc.wire); close(written) }()
						body, err := p.conn.ReadMessage()
						if err == nil || body != nil {
							t.Fatalf("rejected message escaped as complete: body=%q err=%v", body, err)
						}
						if tc.large && (!errors.Is(err, transport.ErrBodyTooLarge) || !errors.Is(err, transport.ErrConnectionClosed)) {
							t.Fatalf("read limit lost neutral classifications: %v", err)
						}
						_ = p.conn.Close()
						body, err = p.conn.ReadMessage()
						if err == nil || body != nil {
							t.Fatalf("terminal reader resumed after rejected input: body=%q err=%v", body, err)
						}
						synctest.Wait()
						messageContractSettled(t, written)
						messageContractSettled(t, drained)
					})
				})
			}
		})
	}
}

// coder v1.8.15 does not reject an oversized declaration before reading payload.
// It is deliberately NOT included in this stronger header-only qualification;
// the three-backend wire matrix records that missing behavior separately. The
// common test above still requires its real payload limit and terminal failure.
func TestMessageConnRejectsDeclaredOversizeBeforePayload(t *testing.T) {
	for _, factory := range []string{"owned", "gorilla"} {
		t.Run(factory, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				p := newMessageContractPair(t, factory, 0)
				drained := make(chan struct{})
				go func() { _, _ = io.Copy(io.Discard, p.peer); close(drained) }()
				written := make(chan struct{})
				go func() {
					_, _ = p.peer.Write(binary.BigEndian.AppendUint64([]byte{0x81, 127}, uint64(DefaultReadLimit+1)))
					close(written)
				}()
				body, err := p.conn.ReadMessage()
				if body != nil || !errors.Is(err, transport.ErrBodyTooLarge) || !errors.Is(err, transport.ErrConnectionClosed) {
					t.Fatalf("header-only oversize read=(%q, %v)", body, err)
				}
				// Physical readers report terminal facts; streamrpc normally closes
				// the socket. This adapter-only test owns that cleanup itself.
				_ = p.conn.Close()
				synctest.Wait()
				messageContractSettled(t, written)
				messageContractSettled(t, drained)
			})
		})
	}
}
