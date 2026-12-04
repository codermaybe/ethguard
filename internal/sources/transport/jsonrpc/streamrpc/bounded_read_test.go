package streamrpc

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/codermaybe/ethguard/internal/sources/transport"
	"github.com/codermaybe/ethguard/rpc"
)

func TestBoundedReadLocalLimitPreservesOtherCallsAndConnection(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	var writes atomic.Int32
	firstRead := make(chan struct{})
	peer := newScriptedPeer(t, func(p *scriptedPeer) {
		first := <-p.requests
		close(firstRead)
		second := <-p.requests
		writes.Add(2)
		p.respond(first, `"`+strings.Repeat("x", 100)+`"`)
		p.respond(second, `"ok"`)
		p.respond(<-p.requests, `"0x1"`)
		writes.Add(1)
	})
	tr := New(peer, Options{ResponseLimit: 1024})
	t.Cleanup(tr.Close)
	large := make(chan rpc.Response, 1)
	go func() { large <- tr.CallBounded(ctx, 64, "large") }()
	awaitLifecycleSignal(t, firstRead)
	small := tr.CallBounded(ctx, 64, "small")
	response := <-large
	var local *transport.BodyLimitError
	if !errors.As(response.Err(), &local) || local.Source != transport.LocalMethodCap || local.Limit != 64 || !errors.Is(response.Err(), rpc.ErrMemoryBudget) || errors.Is(response.Err(), transport.ErrConnectionClosed) || response.Answer.Kind != rpc.AnswerUnassessed || response.Exchange.Progress != rpc.ExchangeCompleted {
		t.Fatalf("local oversized response was not isolated: %+v", response)
	}
	var value string
	if err := small.Decode(&value); err != nil || value != "ok" {
		t.Fatalf("unrelated call lost: %q / %v", value, err)
	}
	identity, err := tr.ChainIDBounded(ctx, 64)
	if err != nil || identity == nil || identity.Uint64() != 1 || writes.Load() < 2 {
		t.Fatalf("same connection could not perform bounded identity: %v / %v", identity, err)
	}
}

func TestBoundedReadRejectsUnsupportedLimitBeforeWrite(t *testing.T) {
	peer := newScriptedPeer(t, func(p *scriptedPeer) {
		for range p.requests {
			t.Error("invalid limit emitted a request")
		}
	})
	tr := New(peer, Options{ResponseLimit: 128})
	t.Cleanup(tr.Close)
	for _, limit := range []int64{-1, 0, 129} {
		response := tr.CallBounded(t.Context(), limit, "invalid")
		if !errors.Is(response.Err(), transport.ErrBoundedReadUnsupported) || errors.Is(response.Err(), rpc.ErrMemoryBudget) || response.Exchange.Progress != rpc.ExchangeNotStarted || tr.pendingCount() != 0 {
			t.Fatalf("unsupported local ceiling %d: %+v", limit, response)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := tr.ChainIDBounded(ctx, 129); !errors.Is(err, context.Canceled) {
		t.Fatalf("caller cancellation lost to capability error: %v", err)
	}
}

type boundedOwnedConn struct {
	incoming    chan []byte
	requests    chan []byte
	closed      chan struct{}
	once        sync.Once
	cleared     atomic.Bool
	writeReturn <-chan struct{}
}

func newBoundedOwnedConn(t *testing.T) *boundedOwnedConn {
	c := &boundedOwnedConn{incoming: make(chan []byte), requests: make(chan []byte, 4), closed: make(chan struct{})}
	t.Cleanup(func() { _ = c.Close() })
	return c
}

func (c *boundedOwnedConn) ReadMessage() ([]byte, error) {
	select {
	case message := <-c.incoming:
		return message, nil
	case <-c.closed:
		return nil, net.ErrClosed
	}
}
func (c *boundedOwnedConn) WriteMessage(_ context.Context, body []byte) (WriteOutcome, error) {
	c.requests <- body
	if c.writeReturn != nil {
		<-c.writeReturn
	}
	return WriteComplete, nil
}
func (c *boundedOwnedConn) Close() error        { c.once.Do(func() { close(c.closed) }); return nil }
func (c *boundedOwnedConn) ReleaseReadBuffers() { c.cleared.Store(true) }

func TestBoundedReadDeliveryUsesOneTrueTightBuffer(t *testing.T) {
	for _, excessCapacity := range []int{0, 1000} {
		t.Run(fmt.Sprintf("tail=%d", excessCapacity), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				conn := newBoundedOwnedConn(t)
				tr := New(conn, Options{ResponseLimit: 2048})
				defer tr.Close()
				waiter := make(chan frameResult, 1)
				tr.mu.Lock()
				body := []byte(`{"jsonrpc":"2.0","id":1,"result":"ok"}`)
				tr.pending[`1`] = pendingCall{waiter: waiter, limit: int64(len(body))}
				tr.mu.Unlock()
				backing := make([]byte, len(body), len(body)+excessCapacity)
				copy(backing, body)
				conn.incoming <- backing
				synctest.Wait()
				delivered := <-waiter
				if delivered.err != nil || string(delivered.frame) != string(body) || cap(delivered.frame) != len(body) {
					t.Fatalf("delivered capacity retained unaccounted tail: len=%d cap=%d err=%v", len(delivered.frame), cap(delivered.frame), delivered.err)
				}
				if excessCapacity == 0 && &delivered.frame[0] != &backing[0] {
					t.Fatal("already-tight owned buffer was copied again")
				}
				if excessCapacity != 0 && &delivered.frame[0] == &backing[0] {
					t.Fatal("three-index slicing hid the original large allocation")
				}
				tr.Close()
				synctest.Wait()
				select {
				case <-tr.Done():
				default:
					t.Fatal("reader did not retire")
				}
				if !conn.cleared.Load() || string(delivered.frame) != string(body) {
					t.Fatal("retirement skipped read buffers or damaged handed-off response")
				}
			})
		})
	}
}

func TestBoundedReadFullLengthIncludesTrailingGarbage(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	conn := newBoundedOwnedConn(t)
	tr := New(conn, Options{ResponseLimit: 1024})
	t.Cleanup(tr.Close)
	done := make(chan rpc.Response, 1)
	go func() { done <- tr.CallBounded(ctx, 64, "oversized malformed") }()
	request := <-conn.requests
	conn.incoming <- []byte(fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"result":"ok"}`, requestID(request)) + strings.Repeat("!", 100))
	response := <-done
	if !errors.Is(response.Err(), rpc.ErrMemoryBudget) || errors.Is(response.Err(), rpc.ErrMalformedResponse) || response.Answer.Kind != rpc.AnswerUnassessed {
		t.Fatalf("local complete-envelope cap was checked after protocol decoding: %+v", response)
	}
}

func TestBoundedReadCommittedFrameSurvivesLaterCancellation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		conn := newBoundedOwnedConn(t)
		writeReturn := make(chan struct{})
		conn.writeReturn = writeReturn
		tr := New(conn, Options{ResponseLimit: 1024})
		defer tr.Close()
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		done := make(chan rpc.Response, 1)
		go func() { done <- tr.CallBounded(ctx, 64, "committed") }()
		request := <-conn.requests
		conn.incoming <- []byte(fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"result":"ok"}`, requestID(request)))
		synctest.Wait()
		if tr.pendingCount() != 0 {
			t.Fatal("complete frame did not commit while writer settled")
		}
		cancel()
		close(writeReturn)
		synctest.Wait()
		response := <-done
		if !errors.Is(response.Err(), context.Canceled) || response.Exchange.Progress != rpc.ExchangeCompleted || response.Answer.Kind != rpc.AnswerResult || string(response.Answer.Result) != `"ok"` {
			t.Fatalf("later cancellation erased committed protocol facts: %+v", response)
		}
	})
}

func TestBoundedReadLateStreamCleanupCannotRebuildRetiredContainers(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		conn := newBoundedOwnedConn(t)
		tr := New(conn, Options{ResponseLimit: 1024})
		stream, err := tr.openNotificationStreamPolicy(t.Context(), "", 0, transport.NotificationPolicy{Messages: 1, Bytes: 1024, MaxMessageBytes: 1024}, pendingSubscriptionID)
		if err != nil {
			t.Fatal(err)
		}
		tr.Close()
		synctest.Wait()
		<-tr.Done()
		if stream.bindSubscriptionID("late") {
			t.Fatal("late subscription binding succeeded after retirement")
		}
		stream.Unsubscribe()
		tr.removeNotificationStream(stream)
		tr.Close()
		if tr.pendingNotifications != nil || tr.subscriptionIDs != nil || tr.streams != nil || tr.setupStreams != nil {
			t.Fatal("late cleanup rebuilt retired metadata containers")
		}
	})
}

func TestBoundedReadCanceledPendingNeverReceivesLateFrame(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		conn := newBoundedOwnedConn(t)
		tr := New(conn, Options{ResponseLimit: 1024})
		defer tr.Close()
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan rpc.Response, 1)
		go func() { done <- tr.CallBounded(ctx, 64, "cancel") }()
		request := <-conn.requests
		cancel()
		synctest.Wait()
		if response := <-done; !errors.Is(response.Err(), context.Canceled) || tr.pendingCount() != 0 {
			t.Fatalf("cancellation did not remove pending owner: %+v", response)
		}
		conn.incoming <- []byte(fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"result":"%s"}`, requestID(request), strings.Repeat("x", 100)))
		synctest.Wait()
		select {
		case <-tr.Done():
			t.Fatal("late oversized response retired the shared connection")
		default:
		}
	})
}

func TestBoundedReadDoneWaitsForFirstAbortFanout(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		conn := newBoundedOwnedConn(t)
		tr := New(conn, Options{ResponseLimit: 1024})
		defer tr.Close()
		// A full destination intentionally parks the first abort's delivery.
		// The reader can exit, but its retirement signal must wait for fanout.
		waiter := make(chan frameResult, 1)
		waiter <- frameResult{}
		tr.mu.Lock()
		tr.pending["parked"] = pendingCall{waiter: waiter}
		tr.mu.Unlock()
		aborted := make(chan struct{})
		go func() { tr.abort(net.ErrClosed); close(aborted) }()
		synctest.Wait()
		if !conn.cleared.Load() {
			t.Fatal("reader did not finish its own cleanup")
		}
		select {
		case <-tr.Done():
			t.Fatal("Done preceded first abort's fanout")
		default:
		}
		<-waiter
		synctest.Wait()
		<-aborted
		<-tr.Done()
		if tr.pending != nil || tr.streams != nil || tr.subscriptionIDs != nil || tr.pendingNotifications != nil || tr.pendingNotificationOrder != nil {
			t.Fatal("retirement retained high-water container backing")
		}
	})
}
