package streamrpc

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"sync"
	"testing"
	"testing/synctest"
)

type observationLease struct {
	mu      sync.Mutex
	refs    int
	sealed  bool
	late    int
	retired chan struct{}
}

func newObservationLease() *observationLease {
	return &observationLease{refs: 1, retired: make(chan struct{})}
}
func (o *observationLease) Retain() func() {
	o.mu.Lock()
	if o.sealed {
		o.late++
		o.mu.Unlock()
		return func() {}
	}
	o.refs++
	o.mu.Unlock()
	return sync.OnceFunc(o.drop)
}
func (o *observationLease) drop() {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.refs--
	if o.refs == 0 {
		close(o.retired)
	}
}
func (o *observationLease) Release() {
	o.mu.Lock()
	if o.sealed {
		o.mu.Unlock()
		return
	}
	o.sealed = true
	o.mu.Unlock()
	o.drop()
}
func (o *observationLease) snapshot() (int, int) {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.refs, o.late
}

type observedArgument struct{ entered, release chan struct{} }

func (p observedArgument) MarshalJSON() ([]byte, error) {
	close(p.entered)
	<-p.release
	return []byte(`"ok"`), nil
}

func TestMemoryObservationCallOutlivesReaderDone(t *testing.T) {
	conn := newScriptedPeer(t, func(peer *scriptedPeer) {
		for range peer.requests {
		}
	})
	lease := newObservationLease()
	tr := New(conn, Options{Memory: lease})
	entered, release := make(chan struct{}), make(chan struct{})
	returned := make(chan struct{})
	go func() { tr.Call(context.Background(), "eth_test", observedArgument{entered, release}); close(returned) }()
	<-entered
	tr.Close()
	<-tr.Done()
	if refs, _ := lease.snapshot(); refs != 1 {
		t.Fatalf("call frame was refunded with Done: %d", refs)
	}
	close(release)
	<-returned
	<-lease.retired
	tr.Close()
	if refs, late := lease.snapshot(); refs != 0 || late != 0 {
		t.Fatalf("retirement/late borrow: %d/%d", refs, late)
	}
}

func TestMemoryObservationPumpAndWatcherOutliveDone(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		conn := newScriptedPeer(t, func(peer *scriptedPeer) {
			for range peer.requests {
			}
		})
		lease := newObservationLease()
		tr := New(conn, Options{Memory: lease})
		stream, err := tr.OpenNotificationStream(context.Background(), "source", 1, 2)
		if err != nil {
			t.Fatal(err)
		}
		conn.incoming <- notificationFrame("subscription", `{"number":"0x1"}`)
		synctest.Wait()
		// Aborting leaves queued delivery intact. The pump blocks on its caller,
		// while the reader's Done can close and the original watcher remains alive.
		tr.abort(errors.New("peer failed"))
		<-tr.Done()
		synctest.Wait()
		if refs, _ := lease.snapshot(); refs != 2 {
			t.Fatalf("pump/watcher retired with Done: %d", refs)
		}
		stream.Unsubscribe()
		synctest.Wait()
		<-lease.retired
		tr.Close()
		tr.Close()
		if refs, late := lease.snapshot(); refs != 0 || late != 0 {
			t.Fatalf("late Close borrowed sealed generation: %d/%d", refs, late)
		}
	})
}

type memoryReadFailure struct {
	done chan struct{}
	once sync.Once
}

func (c *memoryReadFailure) ReadMessage() ([]byte, error) { <-c.done; return nil, net.ErrClosed }
func (c *memoryReadFailure) WriteMessage(context.Context, []byte) (WriteOutcome, error) {
	return WriteComplete, nil
}
func (c *memoryReadFailure) Close() error { c.once.Do(func() { close(c.done) }); return nil }

func TestMemoryObservationNewGenerationCanStartBeforeOldCallRetires(t *testing.T) {
	first := newObservationLease()
	old := New(&memoryReadFailure{done: make(chan struct{})}, Options{Memory: first})
	entered, release := make(chan struct{}), make(chan struct{})
	done := make(chan struct{})
	go func() { old.Call(t.Context(), "eth_test", observedArgument{entered, release}); close(done) }()
	<-entered
	old.Close()
	<-old.Done()
	second := newObservationLease()
	next := New(&memoryReadFailure{done: make(chan struct{})}, Options{Memory: second})
	if refs, _ := first.snapshot(); refs != 1 {
		t.Fatal("old generation did not overlap new")
	}
	next.Close()
	<-next.Done()
	<-second.retired
	close(release)
	<-done
	<-first.retired
}

var _ json.Marshaler = observedArgument{}
