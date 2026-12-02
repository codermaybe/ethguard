// Package wsscontract holds verification-only WebSocket consumer and wire suites.
package wsscontract

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/codermaybe/ethguard/internal/jsonsafe"
	"github.com/codermaybe/ethguard/internal/sources/transport"
	"github.com/codermaybe/ethguard/internal/sources/transport/jsonrpc/streamrpc"
	"github.com/codermaybe/ethguard/internal/verification/testkit/wstest"
	"io"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
)

const DefaultReadLimit = jsonsafe.MaxBodyBytes

type MessageFactory func(*testing.T, net.Conn, int64) streamrpc.MessageConn

type ContractSuite struct {
	Name    string
	Factory MessageFactory
}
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

func (s ContractSuite) newMessageContractPair(t *testing.T, _ string, limit int64) *messageContractPair {
	t.Helper()
	client, peer := net.Pipe()
	raw := &messageContractRaw{Conn: client}
	t.Cleanup(func() { _ = client.Close(); _ = peer.Close() })
	var upgraded chan error
	if s.Name != "owned" {
		upgraded = make(chan error, 1)
		go func() { upgraded <- wstest.PipeUpgrade(peer) }()
	}
	conn := s.Factory(t, raw, limit)
	if upgraded != nil {
		if err := <-upgraded; err != nil {
			t.Fatal(err)
		}
	}
	synctest.Wait()
	raw.writes.Store(0)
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
	if err != nil || kind != byte(1) || (want != "" && string(body) != want) {
		t.Fatalf("peer read=(%#x, %q, %v), want text %q", kind, body, err, want)
	}
	return body
}

func (s ContractSuite) TestMessageConnConsumerContract(t *testing.T) {
	cases := []struct {
		name string
		run  func(*testing.T, string)
	}{
		{name: "skipped_and_completed_writes_keep_next_healthy", run: s.testMessageContractHealthyWrites},
		{name: "active_cancel_and_queued_failure_never_reenter_raw", run: s.testMessageContractActiveCancel},
		{name: "close_wakes_reader_writer_and_waiter", run: s.testMessageContractClose},
		{name: "consumer_skip_and_late_cancel_are_recoverable", run: s.testMessageContractConsumerHealthy},
		{name: "consumer_active_cancel_retires_all_dependents", run: s.testMessageContractConsumerFailure},
	}
	for _, factory := range []string{s.Name} {
		t.Run(factory, func(t *testing.T) {
			for _, tc := range cases {
				t.Run(tc.name, func(t *testing.T) {
					synctest.Test(t, func(t *testing.T) { tc.run(t, factory) })
				})
			}
		})
	}
}

func (s ContractSuite) testMessageContractHealthyWrites(t *testing.T, factory string) {
	p := s.newMessageContractPair(t, factory, 0)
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

func (s ContractSuite) testMessageContractActiveCancel(t *testing.T, factory string) {
	p := s.newMessageContractPair(t, factory, 0)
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

func (s ContractSuite) testMessageContractClose(t *testing.T, factory string) {
	p := s.newMessageContractPair(t, factory, 0)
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
	if _, err := p.peer.Write(wstest.ServerFrame(true, byte(1), body)); err != nil {
		t.Fatalf("peer response: %v", err)
	}
}

func (s ContractSuite) testMessageContractConsumerHealthy(t *testing.T, factory string) {
	p := s.newMessageContractPair(t, factory, 0)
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

func (s ContractSuite) testMessageContractConsumerFailure(t *testing.T, factory string) {
	p := s.newMessageContractPair(t, factory, 0)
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

func (s ContractSuite) ClosingCallbackWinsSuccessfulWrite(t *testing.T, factory string) {
	synctest.Test(t, func(t *testing.T) {
		p := s.newMessageContractPair(t, factory, 0)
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

func (s ContractSuite) TestMessageConnReadsOwnCompleteText(t *testing.T) {
	for _, factory := range []string{s.Name} {
		t.Run(factory, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				p := s.newMessageContractPair(t, factory, 0)
				want := [][]byte{[]byte("first"), bytes.Repeat([]byte("a"), 8192), []byte("third"), bytes.Repeat([]byte("z"), 16384)}
				written := make(chan error, 1)
				go func() {
					for i, body := range want {
						wire := wstest.ServerFrame(true, byte(1), body)
						if i%2 != 0 {
							mid := len(body) / 2
							wire = append(wstest.ServerFrame(false, byte(1), body[:mid]), wstest.ServerFrame(true, byte(0), body[mid:])...)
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

func (s ContractSuite) TestMessageConnRejectsNonTextAndOversizeWithoutPartialDelivery(t *testing.T) {
	cases := []struct {
		name  string
		limit int64
		wire  []byte
		large bool
	}{
		{name: "binary", wire: wstest.ServerFrame(true, byte(2), []byte("not a text message"))},
		{name: "invalid_utf8", wire: wstest.ServerFrame(true, byte(1), []byte{0xff})},
		{name: "single_frame_limit", limit: 32, wire: wstest.ServerFrame(true, byte(1), bytes.Repeat([]byte("a"), 33)), large: true},
		{name: "assembled_limit", limit: 32, wire: append(wstest.ServerFrame(false, byte(1), bytes.Repeat([]byte("a"), 20)), wstest.ServerFrame(true, byte(0), bytes.Repeat([]byte("b"), 20))...), large: true},
	}
	for _, factory := range []string{s.Name} {
		t.Run(factory, func(t *testing.T) {
			for _, tc := range cases {
				t.Run(tc.name, func(t *testing.T) {
					synctest.Test(t, func(t *testing.T) {
						p := s.newMessageContractPair(t, factory, tc.limit)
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
func (s ContractSuite) TestMessageConnRejectsDeclaredOversizeBeforePayload(t *testing.T) {
	for _, factory := range []string{s.Name} {
		t.Run(factory, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				p := s.newMessageContractPair(t, factory, 0)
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
