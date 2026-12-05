package coder_test

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"github.com/codermaybe/ethguard/internal/verification/testkit/wstest"
	"io"
	"net"
	"net/http"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
	"unicode/utf8"

	coder "github.com/coder/websocket"
	"github.com/codermaybe/ethguard/internal/sources/transport"
	"github.com/codermaybe/ethguard/internal/sources/transport/jsonrpc/streamrpc"
	"github.com/codermaybe/ethguard/rpc"
)

// coderMessageConn is a test-only consumer adapter for coder v1.8.15, not a
// replacement frame parser. In particular it cannot reject a masked server
// header or an oversized declaration before coder consumes payload bytes.
// Its gate covers application writes only: coder's internal pong, close and
// protocol-error writes retain the library's own frame mutex and timeouts.
type coderMessageConn struct {
	conn      *coder.Conn
	gate      chan struct{}
	done      chan struct{}
	closed    chan struct{}
	closeOnce sync.Once
	writeErr  error // Protected by gate; a failed write is never retried.
	readErr   error // Sole reader only.
}

var _ streamrpc.MessageConn = (*coderMessageConn)(nil)

func newCoderMessageConn(conn *coder.Conn, limit int64) streamrpc.MessageConn {
	if limit <= 0 {
		limit = DefaultReadLimit
	}
	// coder otherwise defaults to 32 KiB, unlike the production adapter.
	conn.SetReadLimit(limit)
	return &coderMessageConn{conn: conn, gate: make(chan struct{}, 1), done: make(chan struct{}), closed: make(chan struct{})}
}

func (c *coderMessageConn) ReadMessage() ([]byte, error) {
	if c.readErr != nil {
		return nil, c.readErr
	}
	kind, body, err := c.conn.Read(context.Background())
	if err == nil {
		switch {
		case kind != coder.MessageText:
			err = errors.New("coder message adapter: non-text message")
		case !utf8.Valid(body):
			err = errors.New("coder message adapter: invalid text UTF-8")
		default:
			// coder.Read uses io.ReadAll: ownership of this complete message
			// transfers without copying or retaining the returned buffer.
			return body, nil
		}
	}
	if errors.Is(err, coder.ErrMessageTooBig) {
		err = errors.Join(err, transport.ErrBodyTooLarge)
	}
	c.readErr = errors.Join(err, transport.ErrConnectionClosed)
	_ = c.Close()
	return nil, c.readErr
}

func (c *coderMessageConn) lockWriter(ctx context.Context) error {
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
		select {
		case <-c.done:
			return transport.ErrConnectionClosed
		default:
			return ctx.Err()
		}
	}
}

func (c *coderMessageConn) WriteMessage(ctx context.Context, body []byte) (streamrpc.WriteOutcome, error) {
	if err := c.lockWriter(ctx); err != nil {
		if ctx.Err() != nil && errors.Is(err, ctx.Err()) {
			return streamrpc.WriteSkipped, err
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

	writeCtx, cancel := context.WithTimeout(ctx, maxWriteWait)
	defer cancel()
	callbackDone := make(chan struct{})
	stop := context.AfterFunc(writeCtx, func() {
		_ = c.Close()
		close(callbackDone)
	})
	// v1.8.15 setupWriteTimeout installs an AfterFunc which calls c.close;
	// clearWriteTimeout discards stop's result and does not join that callback.
	// Thus native Write(ctx) can return nil after cancellation closed its socket.
	// Own the only application-write callback instead of racing an inaccessible
	// second one. WithoutCancel also keeps coder's mutex waits dependent on
	// CloseNow, not on an unclassified cancellation before physical I/O.
	err := c.conn.Write(context.WithoutCancel(writeCtx), coder.MessageText, body)
	if !stop() {
		<-callbackDone
		err = errors.Join(err, writeCtx.Err(), transport.ErrConnectionClosed)
	}
	if err == nil {
		return streamrpc.WriteComplete, nil
	}
	c.writeErr = errors.Join(err, transport.ErrConnectionClosed)
	_ = c.Close()
	return streamrpc.WriteFailed, c.writeErr
}

func (c *coderMessageConn) Close() error {
	owner := false
	c.closeOnce.Do(func() {
		owner = true
		close(c.done)
	})
	if !owner {
		// Close completion is a channel wait visible to synctest. Keeping
		// physical CloseNow under Once's mutex makes Wait hang when the
		// cancellation callback is deliberately held by the test harness.
		<-c.closed
		return nil
	}
	defer close(c.closed)
	// A graceful coder.Close may wait for two five-second handshake phases.
	// CloseNow closes the physical stream and wakes reader, writer and gate
	// waiters; it also joins coder's close-read goroutine if one exists.
	return c.conn.CloseNow()
}

func rejectCoderMessageContractRedirect(*http.Request, []*http.Request) error {
	return http.ErrUseLastResponse
}

// Both the pipe factory and this available loopback dial helper set the policy
// explicitly. coder wraps CheckRedirect and otherwise follows redirects even
// when the supplied HTTP client has no redirect policy.
func dialCoderMessageContract(ctx context.Context, endpoint string, client *http.Client) (*coder.Conn, error) {
	if client == nil {
		client = &http.Client{}
	}
	isolated := *client
	isolated.CheckRedirect = rejectCoderMessageContractRedirect
	conn, _, err := coder.Dial(ctx, endpoint, &coder.DialOptions{ //nolint:bodyclose // coder v1.8.15 closes failed handshake bodies and transfers a successful body to Conn.
		HTTPClient:      &isolated,
		CompressionMode: coder.CompressionDisabled,
	})
	return conn, err
}

func TestCoderMessageConnClosingCallbackWinsSuccessfulWrite(t *testing.T) {
	contractSuite("coder").ClosingCallbackWinsSuccessfulWrite(t, "coder")
}

// This is a pinned-library observation, not a passing MessageConn equivalence
// claim. The adapter above must repair this native nil result at its own gate.
func TestCoderNativeWriteCanReturnNilAfterContextClosesSocket(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := newMessageContractPair(t, "coder", 0)
		native := p.conn.(*coderMessageConn).conn
		transferred, releaseWrite := make(chan struct{}), make(chan struct{})
		unblockWrite := sync.OnceFunc(func() { close(releaseWrite) })
		defer unblockWrite()
		closing := make(chan struct{})
		var physicalErr error
		p.raw.afterWrite = func(n int, err error) {
			if n == 0 && err == nil {
				err = io.ErrNoProgress
			}
			physicalErr = err
			close(transferred)
			<-releaseWrite
		}
		p.raw.beforeClose = func() { close(closing) }
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		done := make(chan error, 1)
		go func() { done <- native.Write(ctx, coder.MessageText, []byte("native race")) }()
		p.readText(t, "native race")
		<-transferred
		if physicalErr != nil {
			t.Fatalf("fixture did not transfer the complete frame: %v", physicalErr)
		}
		cancel()
		<-closing
		var one [1]byte
		if n, err := p.peer.Read(one[:]); n != 0 || !errors.Is(err, io.EOF) {
			t.Fatalf("native cancellation did not physically close the pipe: n=%d err=%v", n, err)
		}
		unblockWrite() // The native callback already closed the socket, not just ctx.
		synctest.Wait()
		if err := messageContractSettled(t, done); err != nil {
			t.Fatalf("pinned native race no longer returns nil: %v", err)
		}
		if p.raw.writes.Load() != 1 {
			t.Fatalf("native race performed %d writes", p.raw.writes.Load())
		}
	})
}

// Re-entry is after streamrpc has routed the previous real coder read, not just
// after bytes reached the pipe. This decorator neither changes reads nor writes.
type coderContractReadObserver struct {
	streamrpc.MessageConn
	reads     int
	reentered chan struct{}
}

func (c *coderContractReadObserver) ReadMessage() ([]byte, error) {
	c.reads++
	if c.reads == 2 {
		close(c.reentered)
	}
	return c.MessageConn.ReadMessage()
}

type coderContractAnswer struct {
	name, payload, result string
	kind                  rpc.AnswerKind
}

func coderContractAnswers() []coderContractAnswer {
	return []coderContractAnswer{
		{name: "result", payload: `"result":"created"`, result: `"created"`, kind: rpc.AnswerResult},
		{name: "protocol_error", payload: `"error":{"code":-32000,"message":"rejected"}`, kind: rpc.AnswerProtocolError},
		{name: "invalid_answer", payload: `"error":null`, kind: rpc.AnswerInvalid},
	}
}

// The physical request and response both complete before cancellation, but the
// writer cannot publish until its callback has joined. An associated Answer is
// still a communication fact, never permission to reuse or replay the socket.
func TestCoderMessageConnFailedWriteRetainsAssociatedAnswerWithoutReplay(t *testing.T) {
	for _, tc := range coderContractAnswers() {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				p := newMessageContractPair(t, "coder", 0)
				releaseWrite, closing, releaseClose := installCoderContractClosingRace(p)
				defer releaseWrite()
				defer releaseClose()
				observed := &coderContractReadObserver{MessageConn: p.conn, reentered: make(chan struct{})}
				tr := streamrpc.New(observed, streamrpc.Options{})
				defer tr.Close()
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				done := make(chan rpc.Response, 1)
				go func() { done <- tr.Call(ctx, "associated") }()
				request := p.readRequest(t, "associated")
				wire := []byte(fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,%s}`, request.ID, tc.payload))
				if _, err := p.peer.Write(wstest.ServerFrame(true, opText, wire)); err != nil {
					t.Fatal(err)
				}
				<-observed.reentered
				cancel()
				<-closing
				releaseWrite()
				synctest.Wait()
				select {
				case got := <-done:
					t.Fatalf("caller escaped an unjoined closing callback: %+v", got)
				default:
				}
				releaseClose()
				synctest.Wait()
				response := messageContractSettled(t, done)
				if err := response.Validate(); err != nil {
					t.Fatal(err)
				}
				if !errors.Is(response.Err(), context.Canceled) || response.Exchange.Progress != rpc.ExchangeCompleted || response.Answer.Kind != tc.kind || string(response.Answer.Result) != tc.result {
					t.Fatalf("failed write replaced associated answer: %+v", response)
				}
				if err := tr.Call(t.Context(), "must_not_replay").Err(); !errors.Is(err, transport.ErrConnectionClosed) || p.raw.writes.Load() != 1 {
					t.Fatalf("failed/answered request allowed reuse or replay: err=%v raw writes=%d", err, p.raw.writes.Load())
				}
			})
		})
	}
}

func TestCoderMessageConnFailedSubscribeRetiresEvenAssociatedID(t *testing.T) {
	cases := append(coderContractAnswers(), coderContractAnswer{name: "unanswered"})
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				p := newMessageContractPair(t, "coder", 0)
				releaseWrite, closing, releaseClose := installCoderContractClosingRace(p)
				defer releaseWrite()
				defer releaseClose()
				observed := &coderContractReadObserver{MessageConn: p.conn, reentered: make(chan struct{})}
				tr := streamrpc.New(observed, streamrpc.Options{})
				defer tr.Close()
				stream, err := tr.OpenNotificationStream(t.Context(), "existing", 1, 2)
				if err != nil {
					t.Fatal(err)
				}
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				type result struct {
					sub *streamrpc.Subscription
					err error
				}
				done := make(chan result, 1)
				go func() { sub, err := tr.Subscribe(ctx, "newHeads"); done <- result{sub, err} }()
				request := p.readRequest(t, "eth_subscribe")
				if tc.payload != "" {
					wire := []byte(fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,%s}`, request.ID, tc.payload))
					if _, err := p.peer.Write(wstest.ServerFrame(true, opText, wire)); err != nil {
						t.Fatal(err)
					}
					<-observed.reentered
				}
				cancel()
				<-closing
				releaseWrite()
				synctest.Wait()
				select {
				case got := <-done:
					t.Fatalf("subscribe escaped an unjoined closing callback: %+v", got)
				default:
				}
				releaseClose()
				synctest.Wait()
				got := messageContractSettled(t, done)
				if got.sub != nil || !errors.Is(got.err, context.Canceled) || !errors.Is(got.err, transport.ErrConnectionClosed) {
					t.Fatalf("failed setup classification=(%v, %v)", got.sub, got.err)
				}
				if err := messageContractSettled(t, stream.Err()); !errors.Is(err, transport.ErrConnectionClosed) {
					t.Fatalf("failed setup left an existing stream alive: %v", err)
				}
				if err := tr.Call(t.Context(), "must_not_replay").Err(); !errors.Is(err, transport.ErrConnectionClosed) || p.raw.writes.Load() != 1 {
					t.Fatalf("failed setup sent replay/unsubscribe/followup: err=%v raw writes=%d", err, p.raw.writes.Load())
				}
			})
		})
	}
}

func installCoderContractClosingRace(p *messageContractPair) (releaseWrite func(), closing <-chan struct{}, releaseClose func()) {
	writeGate, closeEntered, closeGate := make(chan struct{}), make(chan struct{}), make(chan struct{})
	p.raw.afterWrite = func(int, error) { <-writeGate }
	p.raw.beforeClose = func() { close(closeEntered); <-closeGate }
	return sync.OnceFunc(func() { close(writeGate) }), closeEntered, sync.OnceFunc(func() { close(closeGate) })
}

func TestCoderMessageContractDialRejectsRedirect(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		client, peer := net.Pipe()
		defer func() { _ = client.Close() }()
		defer func() { _ = peer.Close() }()
		var dials, redirects atomic.Int32
		httpTransport := &http.Transport{DialContext: func(context.Context, string, string) (net.Conn, error) {
			dials.Add(1)
			return client, nil
		}}
		defer httpTransport.CloseIdleConnections()
		served := make(chan error, 1)
		go func() {
			_, err := http.ReadRequest(bufio.NewReader(peer))
			if err == nil {
				_, err = fmt.Fprint(peer, "HTTP/1.1 302 Found\r\nLocation: http://message-contract.invalid/redirected\r\nContent-Length: 0\r\nConnection: close\r\n\r\n")
			}
			_ = peer.Close()
			served <- err
		}()
		conn, err := dialCoderMessageContract(t.Context(), "ws://message-contract.invalid/", &http.Client{
			Transport: httpTransport,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				redirects.Add(1)
				return nil
			},
		})
		if conn != nil {
			_ = conn.CloseNow()
		}
		if err == nil || conn != nil || dials.Load() != 1 || redirects.Load() != 0 {
			t.Fatalf("redirect was not rejected locally: conn=%v err=%v dials=%d redirects=%d", conn, err, dials.Load(), redirects.Load())
		}
		synctest.Wait()
		if err := messageContractSettled(t, served); err != nil {
			t.Fatal(err)
		}
	})
}

// These exercise the pinned library's internal control writer, not a claim
// that the adapter's application gate also owns coder's writeFrameMu. A real
// net.Pipe write deadline causes the first physical error. Restoring it removes
// the fault, so the final raw-write count cannot be explained by a lingering
// deadline. coder's sticky bufio error or its closed state must stop re-entry.
func TestCoderMessageConnDataFailureStopsQueuedAutomaticPong(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := newMessageContractPair(t, "coder", 0)
		active := startMessageContractWrite(p.conn, t.Context(), "blocked data")
		synctest.Wait()
		read := make(chan error, 1)
		go func() { _, err := p.conn.ReadMessage(); read <- err }()
		if _, err := p.peer.Write(wstest.ServerFrame(true, opPing, []byte("queued pong"))); err != nil {
			t.Fatal(err)
		}
		synctest.Wait() // The ping is consumed; its automatic pong waits on frameMu.
		queued := startMessageContractWrite(p.conn, t.Context(), "queued data")
		synctest.Wait()
		if err := p.raw.SetWriteDeadline(time.Now()); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		got := messageContractSettled(t, active)
		requireMessageContractWrite(t, got, streamrpc.WriteFailed)
		if !errors.Is(got.err, os.ErrDeadlineExceeded) {
			t.Fatalf("data did not fail at the controlled physical write: %v", got.err)
		}
		// This may already be closed: clearing the deadline is not what stops
		// the queued operations. Neither is allowed to attempt raw I/O at all.
		_ = p.raw.SetWriteDeadline(time.Time{})
		requireMessageContractWrite(t, messageContractSettled(t, queued), streamrpc.WriteFailed)
		if err := messageContractSettled(t, read); !errors.Is(err, transport.ErrConnectionClosed) {
			t.Fatalf("automatic pong failure did not retire the reader: %v", err)
		}
		if p.raw.writes.Load() != 1 {
			t.Fatalf("automatic pong or queued data re-entered raw after failure: %d writes", p.raw.writes.Load())
		}
	})
}

func TestCoderMessageConnAutomaticPongFailureStopsQueuedData(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := newMessageContractPair(t, "coder", 0)
		failed, release := make(chan struct{}), make(chan struct{})
		unblock := sync.OnceFunc(func() { close(release) })
		defer unblock()
		var first sync.Once
		var physicalErr error
		p.raw.afterWrite = func(_ int, err error) {
			first.Do(func() {
				physicalErr = err
				close(failed)
				<-release
			})
		}
		if err := p.raw.SetWriteDeadline(time.Now()); err != nil {
			t.Fatal(err)
		}
		read := make(chan error, 1)
		go func() { _, err := p.conn.ReadMessage(); read <- err }()
		if _, err := p.peer.Write(wstest.ServerFrame(true, opPing, []byte("failed pong"))); err != nil {
			t.Fatal(err)
		}
		<-failed // Automatic pong really attempted physical I/O and failed.
		if !errors.Is(physicalErr, os.ErrDeadlineExceeded) {
			t.Fatalf("pong did not fail at the controlled physical write: %v", physicalErr)
		}
		if err := p.raw.SetWriteDeadline(time.Time{}); err != nil {
			t.Fatal(err)
		}
		queued := startMessageContractWrite(p.conn, t.Context(), "queued after pong failure")
		synctest.Wait() // Inside coder, waiting on the still-held control frameMu.
		unblock()
		synctest.Wait()
		requireMessageContractWrite(t, messageContractSettled(t, queued), streamrpc.WriteFailed)
		if err := messageContractSettled(t, read); !errors.Is(err, transport.ErrConnectionClosed) {
			t.Fatalf("failed automatic pong did not retire the reader: %v", err)
		}
		outcome, err := p.conn.WriteMessage(t.Context(), []byte("late data"))
		requireMessageContractWrite(t, messageContractWrite{outcome, err}, streamrpc.WriteFailed)
		if p.raw.writes.Load() != 1 {
			t.Fatalf("data re-entered raw after the pong's physical failure: %d writes", p.raw.writes.Load())
		}
	})
}

func TestCoderMessageConnDetachedNativeContextStillBoundsWrite(t *testing.T) {
	for _, tc := range []struct {
		name    string
		timeout time.Duration
	}{
		{name: "adapter_maximum", timeout: maxWriteWait},
		{name: "shorter_caller_deadline", timeout: maxWriteWait / 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				p := newMessageContractPair(t, "coder", 0)
				ctx := t.Context()
				if tc.timeout < maxWriteWait {
					var cancel context.CancelFunc
					ctx, cancel = context.WithTimeout(ctx, tc.timeout)
					defer cancel()
				}
				started := time.Now()
				active := startMessageContractWrite(p.conn, ctx, "no peer reader")
				synctest.Wait()
				// Blocking advances the bubble to the actual derived-context
				// timer; no wall-clock sleep or guessed scheduling interval.
				got := <-active
				requireMessageContractWrite(t, got, streamrpc.WriteFailed)
				if !errors.Is(got.err, context.DeadlineExceeded) || time.Since(started) != tc.timeout {
					t.Fatalf("detached write lost its bound: elapsed=%v want=%v err=%v", time.Since(started), tc.timeout, got.err)
				}
				outcome, err := p.conn.WriteMessage(t.Context(), []byte("late"))
				requireMessageContractWrite(t, messageContractWrite{outcome, err}, streamrpc.WriteFailed)
				if p.raw.writes.Load() != 1 {
					t.Fatalf("expired write allowed raw re-entry: %d writes", p.raw.writes.Load())
				}
			})
		})
	}
}
