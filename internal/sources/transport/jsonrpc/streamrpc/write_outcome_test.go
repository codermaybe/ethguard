package streamrpc

import (
	"context"
	"errors"
	"fmt"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/codermaybe/ethguard/internal/sources/transport"
	"github.com/codermaybe/ethguard/rpc"
)

type outcomeRead struct {
	frameResult
	selected chan struct{}
	release  <-chan struct{}
}

// outcomeConn can stop a physical writer or reader without requiring a second
// writer to prove that the sole reader has associated a response.
type outcomeConn struct {
	reads       chan outcomeRead
	readEntries chan int
	closed      chan struct{}
	closeOnce   sync.Once
	closeCalls  atomic.Int32
	writeCalls  atomic.Int32
	onWrite     func(context.Context, []byte) (WriteOutcome, error)
	onClose     func()
	readCount   int
}

func newOutcomeConn(t *testing.T) *outcomeConn {
	t.Helper()
	c := &outcomeConn{reads: make(chan outcomeRead, 16), readEntries: make(chan int, 32), closed: make(chan struct{})}
	t.Cleanup(func() { _ = c.Close() })
	return c
}

func (c *outcomeConn) ReadMessage() ([]byte, error) {
	c.readCount++
	c.readEntries <- c.readCount
	select {
	case <-c.closed:
		return nil, net.ErrClosed
	case event := <-c.reads:
		if event.selected != nil {
			close(event.selected)
		}
		if event.release != nil {
			<-event.release
		}
		return event.frame, event.err
	}
}

func (c *outcomeConn) WriteMessage(ctx context.Context, body []byte) (WriteOutcome, error) {
	c.writeCalls.Add(1)
	if c.onWrite != nil {
		return c.onWrite(ctx, body)
	}
	c.respond(body, `"ok"`)
	return WriteComplete, nil
}

func (c *outcomeConn) Close() error {
	c.closeCalls.Add(1)
	c.closeOnce.Do(func() {
		close(c.closed)
		if c.onClose != nil {
			c.onClose()
		}
	})
	return nil
}

func (c *outcomeConn) respond(request []byte, result string) {
	c.reads <- outcomeRead{frameResult: frameResult{frame: []byte(fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"result":%s}`, requestID(request), result))}}
}

func outcomeReceive[T any](t *testing.T, values <-chan T) T {
	t.Helper()
	select {
	case value := <-values:
		return value
	case <-time.After(3 * time.Second):
		t.Fatal("controlled write outcome did not settle")
		var zero T
		return zero
	}
}

func outcomeReadBarrier(t *testing.T, c *outcomeConn, entry int) {
	t.Helper()
	for outcomeReceive(t, c.readEntries) < entry {
	}
}

func outcomeHealthy(t *testing.T, tr *Transport) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	var value string
	if err := tr.Call(ctx, "followup").Decode(&value); err != nil || value != "ok" {
		t.Fatalf("followup = %q, %v", value, err)
	}
}

func TestIllegalWriteOutcomeMatrixAborts(t *testing.T) {
	physical := errors.New("physical failure")
	for _, outcome := range []WriteOutcome{WriteFailed, WriteSkipped, WriteComplete, 255} {
		for _, canceled := range []bool{false, true} {
			for _, cause := range []struct {
				name string
				err  error
			}{
				{name: "nil"},
				{name: "context", err: context.Canceled},
				{name: "wrapped_context", err: fmt.Errorf("gate: %w", context.Canceled)},
				{name: "physical", err: physical},
			} {
				valid := outcome == WriteFailed && cause.err != nil ||
					outcome == WriteComplete && cause.err == nil ||
					outcome == WriteSkipped && canceled && errors.Is(cause.err, context.Canceled)
				if valid {
					continue
				}
				t.Run(fmt.Sprintf("outcome=%d/canceled=%t/error=%s", outcome, canceled, cause.name), func(t *testing.T) {
					conn := newOutcomeConn(t)
					ctx, cancel := context.WithCancel(t.Context())
					defer cancel()
					conn.onWrite = func(context.Context, []byte) (WriteOutcome, error) {
						if canceled {
							cancel()
						}
						return outcome, cause.err
					}
					tr := New(conn, Options{})
					t.Cleanup(tr.Close)
					stream, err := tr.OpenNotificationStream(t.Context(), "existing", 1, 1)
					if err != nil {
						t.Fatal(err)
					}
					response, written := tr.call(ctx, "illegal")
					if written != (callWrite{writeFailed: true}) || response.Exchange.Progress != rpc.ExchangeStarted || response.Answer.Kind != rpc.AnswerUnassessed {
						t.Fatalf("illegal outcome facts: write=%+v response=%+v", written, response)
					}
					if canceled {
						if !errors.Is(response.Err(), context.Canceled) || errors.Is(response.Err(), errWriteContract) {
							t.Fatalf("unary cancellation precedence changed: %v", response.Err())
						}
					} else if !errors.Is(response.Err(), errWriteContract) || !errors.Is(response.Err(), transport.ErrConnectionClosed) {
						t.Fatalf("illegal outcome was not a contract failure: %v", response.Err())
					}
					terminal := outcomeReceive(t, stream.Err())
					if !errors.Is(terminal, errWriteContract) || !errors.Is(terminal, transport.ErrConnectionClosed) || cause.err != nil && !errors.Is(terminal, cause.err) {
						t.Fatalf("stream lost contract failure: %v", terminal)
					}
					if conn.closeCalls.Load() != 1 || tr.pendingCount() != 0 {
						t.Fatalf("close=%d pending=%d", conn.closeCalls.Load(), tr.pendingCount())
					}
					if err := tr.Call(t.Context(), "followup").Err(); !errors.Is(err, transport.ErrConnectionClosed) || conn.writeCalls.Load() != 1 {
						t.Fatalf("contract failure admitted another write: %v, writes=%d", err, conn.writeCalls.Load())
					}
				})
			}
		}
	}
}

type outcomeMarshal func() ([]byte, error)

func (m outcomeMarshal) MarshalJSON() ([]byte, error) { return m() }

func TestCallNotAttemptedDoesNotClaimWriteRetirement(t *testing.T) {
	for _, phase := range []string{"canceled admission", "encoding", "canceled encoding", "closed admission", "closed after encoding"} {
		t.Run(phase, func(t *testing.T) {
			conn := newOutcomeConn(t)
			tr := New(conn, Options{})
			t.Cleanup(tr.Close)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			var args []any
			healthy := true
			switch phase {
			case "canceled admission":
				cancel()
			case "encoding":
				args = []any{make(chan int)}
			case "canceled encoding":
				args = []any{outcomeMarshal(func() ([]byte, error) { cancel(); return nil, errors.New("encoding stopped") })}
			case "closed admission":
				tr.Close()
				healthy = false
			case "closed after encoding":
				args = []any{outcomeMarshal(func() ([]byte, error) { tr.Close(); return []byte(`"encoded"`), nil })}
				healthy = false
			}
			response, written := tr.call(ctx, "not_written", args...)
			if response.Err() == nil || response.Exchange.Progress != rpc.ExchangeNotStarted || written != (callWrite{}) || conn.writeCalls.Load() != 0 {
				t.Fatalf("not-attempted facts: response=%+v write=%+v physical writes=%d", response, written, conn.writeCalls.Load())
			}
			before := conn.closeCalls.Load()
			err := tr.cancelSubscribeSetup(response, written, context.Canceled)
			if !errors.Is(err, context.Canceled) || errors.Is(err, transport.ErrConnectionClosed) || conn.closeCalls.Load() != before {
				t.Fatalf("not-attempted call claimed a new retirement: %v, closes=%d -> %d", err, before, conn.closeCalls.Load())
			}
			if healthy {
				outcomeHealthy(t, tr)
			}
		})
	}
}

func TestSubscribeCanceledDuringEncodingLeavesConnectionHealthy(t *testing.T) {
	conn := newOutcomeConn(t)
	tr := New(conn, Options{})
	t.Cleanup(tr.Close)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	arg := outcomeMarshal(func() ([]byte, error) { cancel(); return nil, errors.New("encoding stopped") })
	sub, err := tr.Subscribe(ctx, "logs", arg)
	if sub != nil || !errors.Is(err, context.Canceled) || errors.Is(err, transport.ErrConnectionClosed) || conn.writeCalls.Load() != 0 || conn.closeCalls.Load() != 0 {
		t.Fatalf("encoding cancellation: sub=%v err=%v writes=%d closes=%d", sub, err, conn.writeCalls.Load(), conn.closeCalls.Load())
	}
	outcomeHealthy(t, tr)
}

func TestSubscribeWriteOutcomeAndUncertainIDMatrix(t *testing.T) {
	physical := errors.New("physical subscription write failed")
	for _, tc := range []struct {
		name    string
		outcome WriteOutcome
		cause   error
		answer  string
		cancel  bool
		healthy bool
	}{
		{name: "wrapped skipped", outcome: WriteSkipped, cause: fmt.Errorf("gate: %w", context.Canceled), cancel: true, healthy: true},
		{name: "zero byte failed canceled", outcome: WriteFailed, cause: context.Canceled, cancel: true},
		{name: "partial failed canceled", outcome: WriteFailed, cause: errors.Join(physical, context.Canceled), cancel: true},
		{name: "zero byte failed", outcome: WriteFailed, cause: physical},
		{name: "partial failed", outcome: WriteFailed, cause: physical},
		{name: "complete unanswered", outcome: WriteComplete, cancel: true},
		{name: "complete empty id", outcome: WriteComplete, answer: `"result":""`, cancel: true},
		{name: "complete null id", outcome: WriteComplete, answer: `"result":null`, cancel: true},
		{name: "complete numeric id", outcome: WriteComplete, answer: `"result":7`, cancel: true},
		{name: "complete invalid answer", outcome: WriteComplete, answer: `"result":"created","error":{"code":1,"message":"invalid pair"}`, cancel: true},
		{name: "complete rejected", outcome: WriteComplete, answer: `"error":{"code":-32601,"message":"unsupported"}`, cancel: true, healthy: true},
		{name: "failed associated id canceled", outcome: WriteFailed, cause: physical, answer: `"result":"created"`, cancel: true},
		{name: "failed associated id", outcome: WriteFailed, cause: physical, answer: `"result":"created"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			conn := newOutcomeConn(t)
			entered, finishWrite := make(chan struct{}), make(chan struct{})
			release := sync.OnceFunc(func() { close(finishWrite) })
			defer release()
			var unsubscribes atomic.Int32
			conn.onWrite = func(_ context.Context, body []byte) (WriteOutcome, error) {
				switch requestMethod(body) {
				case "eth_subscribe":
					if tc.answer != "" {
						conn.reads <- outcomeRead{frameResult: frameResult{frame: []byte(fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,%s}`, requestID(body), tc.answer))}}
					}
					close(entered)
					<-finishWrite
					return tc.outcome, tc.cause
				case "eth_unsubscribe":
					unsubscribes.Add(1)
					conn.respond(body, `true`)
				default:
					conn.respond(body, `"ok"`)
				}
				return WriteComplete, nil
			}
			tr := New(conn, Options{})
			t.Cleanup(tr.Close)
			stream, err := tr.openNotificationStreamWithID(t.Context(), "existing", 1, 1, "existing")
			if err != nil || !stream.bindSubscriptionID("existing") {
				t.Fatalf("existing stream: %v", err)
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			done := make(chan error, 1)
			go func() { _, err := tr.Subscribe(ctx, "newHeads"); done <- err }()
			outcomeReceive(t, entered)
			if tc.answer != "" {
				outcomeReadBarrier(t, conn, 2)
			}
			if tc.cancel {
				cancel()
			}
			release()
			err = outcomeReceive(t, done)
			if err == nil || tc.cancel && !errors.Is(err, context.Canceled) || errors.Is(err, transport.ErrConnectionClosed) == tc.healthy {
				t.Fatalf("setup outcome error=%v, healthy=%t", err, tc.healthy)
			}
			if !tc.cancel && !errors.Is(err, tc.cause) {
				t.Fatalf("uncanceled failure lost physical cause: %v", err)
			}
			if unsubscribes.Load() != 0 {
				t.Fatalf("unreliable/failed setup sent %d unsubscribes", unsubscribes.Load())
			}
			if tc.healthy {
				if conn.closeCalls.Load() != 0 {
					t.Fatal("recoverable setup retired the physical connection")
				}
				outcomeHealthy(t, tr)
				conn.reads <- outcomeRead{frameResult: frameResult{frame: notificationFrame("existing", `"kept"`)}}
				event := outcomeReceive(t, stream.Events())
				if string(event.Result) != `"kept"` {
					t.Fatalf("existing stream lost notification: %+v", event)
				}
				event.Release()
			} else {
				if conn.closeCalls.Load() != 1 || !errors.Is(outcomeReceive(t, stream.Err()), transport.ErrConnectionClosed) {
					t.Fatal("terminal setup failed to retire existing resources")
				}
				if err := tr.Call(t.Context(), "followup").Err(); !errors.Is(err, transport.ErrConnectionClosed) {
					t.Fatalf("terminal setup admitted followup: %v", err)
				}
			}
		})
	}
}

func TestFailedWritePreservesAlreadyAssociatedAnswer(t *testing.T) {
	for _, canceled := range []bool{false, true} {
		t.Run(fmt.Sprintf("canceled=%t", canceled), func(t *testing.T) {
			conn := newOutcomeConn(t)
			entered, finishWrite := make(chan struct{}), make(chan struct{})
			release := sync.OnceFunc(func() { close(finishWrite) })
			defer release()
			physical := errors.New("writer failed after peer replied")
			conn.onWrite = func(_ context.Context, body []byte) (WriteOutcome, error) {
				conn.respond(body, `"created"`)
				close(entered)
				<-finishWrite
				return WriteFailed, physical
			}
			tr := New(conn, Options{})
			t.Cleanup(tr.Close)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			type result struct {
				response rpc.Response
				written  callWrite
			}
			done := make(chan result, 1)
			go func() {
				response, written := tr.call(ctx, "eth_subscribe", "newHeads")
				done <- result{response, written}
			}()
			outcomeReceive(t, entered)
			outcomeReadBarrier(t, conn, 2)
			if canceled {
				cancel()
			}
			release()
			got := outcomeReceive(t, done)
			if got.written != (callWrite{writeFailed: true}) || got.response.Exchange.Progress != rpc.ExchangeCompleted || got.response.Answer.Kind != rpc.AnswerResult || string(got.response.Answer.Result) != `"created"` || got.response.Exchange.Cause == nil {
				t.Fatalf("associated frame facts lost: write=%+v response=%+v", got.written, got.response)
			}
			if canceled {
				if !errors.Is(got.response.Err(), context.Canceled) || errors.Is(got.response.Err(), transport.ErrConnectionClosed) {
					t.Fatalf("unary cancellation precedence: %v", got.response.Err())
				}
				err := tr.cancelSubscribeSetup(got.response, got.written, got.response.Err())
				if !errors.Is(err, context.Canceled) || !errors.Is(err, transport.ErrConnectionClosed) {
					t.Fatalf("failed associated setup: %v", err)
				}
			} else if !errors.Is(got.response.Err(), physical) || !errors.Is(got.response.Err(), transport.ErrConnectionClosed) {
				t.Fatalf("completed answer masked write failure: %v", got.response.Err())
			}
			if conn.writeCalls.Load() != 1 || conn.closeCalls.Load() != 1 {
				t.Fatalf("failed associated answer caused another write/close: writes=%d closes=%d", conn.writeCalls.Load(), conn.closeCalls.Load())
			}
		})
	}
}

func TestFailedWriteConsumesFirstPendingAbortCause(t *testing.T) {
	for _, first := range []string{"read", "write"} {
		t.Run(first, func(t *testing.T) {
			conn := newOutcomeConn(t)
			entered, failWrite := make(chan struct{}), make(chan struct{})
			closeEntered, finishClose := make(chan struct{}), make(chan struct{})
			releaseWrite := sync.OnceFunc(func() { close(failWrite) })
			releaseClose := sync.OnceFunc(func() { close(finishClose) })
			defer releaseWrite()
			defer releaseClose()
			readCause, writeCause := errors.New("first physical read"), errors.New("physical write")
			conn.onClose = func() { close(closeEntered); <-finishClose }
			conn.onWrite = func(context.Context, []byte) (WriteOutcome, error) {
				close(entered)
				<-failWrite
				return WriteFailed, writeCause
			}
			tr := New(conn, Options{})
			t.Cleanup(tr.Close)
			stream, err := tr.OpenNotificationStream(t.Context(), "existing", 1, 1)
			if err != nil {
				t.Fatal(err)
			}
			done := make(chan rpc.Response, 1)
			go func() { done <- tr.Call(t.Context(), "failing") }()
			outcomeReceive(t, entered)
			if first == "read" {
				conn.reads <- outcomeRead{frameResult: frameResult{err: readCause}}
			} else {
				releaseWrite()
			}
			outcomeReceive(t, closeEntered)
			// The first abort owns the original pending map, but its Close is
			// still blocked and it has not sent the waiter error yet.
			tr.mu.Lock()
			pending, closed := len(tr.pending), tr.closed
			tr.mu.Unlock()
			if pending != 0 || !closed {
				t.Fatal("first abort did not take ownership before physical close")
			}
			releaseWrite()
			releaseClose()
			response := outcomeReceive(t, done)
			want, unwanted := writeCause, readCause
			if first == "read" {
				want, unwanted = readCause, writeCause
			}
			for _, cause := range []error{response.Err(), outcomeReceive(t, stream.Err())} {
				if !errors.Is(cause, want) || errors.Is(cause, unwanted) || !errors.Is(cause, transport.ErrConnectionClosed) {
					t.Fatalf("first %s cause replaced: %v", first, cause)
				}
			}
			if response.Exchange.Progress != rpc.ExchangeStarted || response.Answer.Kind != rpc.AnswerUnassessed || conn.closeCalls.Load() != 1 {
				t.Fatalf("abort was mistaken for an answer: %+v closes=%d", response, conn.closeCalls.Load())
			}
		})
	}
}

func TestFrameArrivingAfterFailedWriteCannotBecomeAnswer(t *testing.T) {
	conn := newOutcomeConn(t)
	selected, finishRead := make(chan struct{}), make(chan struct{})
	finishWrite := make(chan struct{})
	releaseRead := sync.OnceFunc(func() { close(finishRead) })
	releaseWrite := sync.OnceFunc(func() { close(finishWrite) })
	defer releaseRead()
	defer releaseWrite()
	physical := errors.New("write failed before association")
	conn.onWrite = func(_ context.Context, body []byte) (WriteOutcome, error) {
		frame := []byte(fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"result":"too late"}`, requestID(body)))
		conn.reads <- outcomeRead{frameResult: frameResult{frame: frame}, selected: selected, release: finishRead}
		<-finishWrite
		return WriteFailed, physical
	}
	tr := New(conn, Options{})
	t.Cleanup(tr.Close)
	done := make(chan rpc.Response, 1)
	go func() { done <- tr.Call(t.Context(), "late_answer") }()
	outcomeReceive(t, selected)
	releaseWrite()
	response := outcomeReceive(t, done)
	if response.Exchange.Progress != rpc.ExchangeStarted || response.Answer.Kind != rpc.AnswerUnassessed || !errors.Is(response.Err(), physical) || !errors.Is(response.Err(), transport.ErrConnectionClosed) {
		t.Fatalf("unassociated frame entered response facts: %+v", response)
	}
	releaseRead()
	outcomeReadBarrier(t, conn, 2)
	if tr.pendingCount() != 0 || response.Answer.Kind != rpc.AnswerUnassessed {
		t.Fatal("late frame revived an aborted pending call")
	}
}
