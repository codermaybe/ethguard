package coder_test

// These adapters are deliberately test-only and use the versions pinned in
// go.mod. These tests qualify MessageConn consumer behavior, not interchangeable
// wire implementations: handshake acceptance, masking, frame-versus-message
// limits, close codes and protocol-error/control-frame timing are not equated.
// Both libraries can emit protocol/limit/control replies outside adapter gates.

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
	"unicode/utf8"

	"github.com/codermaybe/ethguard/internal/sources/transport"
	"github.com/codermaybe/ethguard/internal/sources/transport/jsonrpc/streamrpc"
	"github.com/codermaybe/ethguard/internal/verification/testkit/wstest"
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
	reader *wstest.FrameReader
}

func newMessageContractPair(t *testing.T, factory string, limit int64) *messageContractPair {
	t.Helper()
	client, peer := net.Pipe()
	raw := &messageContractRaw{Conn: client}
	t.Cleanup(func() { _ = client.Close(); _ = peer.Close() })
	var conn streamrpc.MessageConn
	switch factory {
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
			accept := wstest.Accept(key)
			_, err = fmt.Fprintf(peer, "HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: %s\r\n\r\n", accept)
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
	return &messageContractPair{conn: conn, peer: peer, raw: raw, reader: wstest.NewFrameReader(bufio.NewReader(peer), DefaultReadLimit)}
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
	kind, body, err := p.reader.ReadMessage()
	if err != nil || kind != opText || (want != "" && string(body) != want) {
		t.Fatalf("peer read=(%#x, %q, %v), want text %q", kind, body, err, want)
	}
	return body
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
	if _, err := p.peer.Write(wstest.ServerFrame(true, opText, body)); err != nil {
		t.Fatalf("peer response: %v", err)
	}
}

func TestGorillaMessageConnClosingCallbackWinsSuccessfulWrite(t *testing.T) {
	contractSuite("gorilla").ClosingCallbackWinsSuccessfulWrite(t, "gorilla")
}

// coder v1.8.15 does not reject an oversized declaration before reading payload.
// It is deliberately NOT included in this stronger header-only qualification;
// the three-backend wire matrix records that missing behavior separately. The
// common test above still requires its real payload limit and terminal failure.
