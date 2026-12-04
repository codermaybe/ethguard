package pool

import (
	"context"
	"encoding/json"
	"errors"
	"math/big"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"

	upstream "github.com/codermaybe/ethguard/internal/sources/transport"
	"github.com/codermaybe/ethguard/rpc"
)

type connectionOwnerPeer struct {
	done   chan struct{}
	closed atomic.Int32
}

func (p *connectionOwnerPeer) Call(context.Context, string, ...any) rpc.Response {
	return rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeCompleted}, Answer: rpc.Answer{Kind: rpc.AnswerResult, Result: json.RawMessage(`"0x1"`)}}
}
func (p *connectionOwnerPeer) CallBounded(ctx context.Context, _ int64, method string, args ...any) rpc.Response {
	return p.Call(ctx, method, args...)
}
func (*connectionOwnerPeer) ChainID(context.Context) (*big.Int, error) { return big.NewInt(1), nil }
func (p *connectionOwnerPeer) ChainIDBounded(ctx context.Context, _ int64) (*big.Int, error) {
	return p.ChainID(ctx)
}
func (p *connectionOwnerPeer) Close()                   { p.closed.Add(1) }
func (p *connectionOwnerPeer) Done() <-chan struct{}    { return p.done }
func (*connectionOwnerPeer) ConnectionReadLimit() int64 { return 1024 }

type connectionOwnerDialer struct {
	mu      sync.Mutex
	peers   []upstream.Transport
	entered chan struct{}
	allow   chan struct{}
	dials   atomic.Int32
}

func (*connectionOwnerDialer) SupportsBoundedReads() bool { return true }
func (*connectionOwnerDialer) ConnectionReadLimit() int64 { return 1024 }
func (d *connectionOwnerDialer) DialContext(context.Context, string) (upstream.Transport, error) {
	d.dials.Add(1)
	if d.entered != nil {
		d.entered <- struct{}{}
	}
	if d.allow != nil {
		<-d.allow
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if len(d.peers) == 0 {
		return nil, errors.New("unexpected extra dial")
	}
	peer := d.peers[0]
	d.peers = d.peers[1:]
	return peer, nil
}

func connectionOwnerPool(t *testing.T, dialer *connectionOwnerDialer) (*Pool, *Source, *atomic.Int32) {
	t.Helper()
	p, err := NewWithMembers(0, []Member{{Name: "duplex", URL: "ws://duplex.invalid", Dialer: dialer}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Close)
	source := p.Sources()[0]
	released := new(atomic.Int32)
	if err := p.AttachConnectionOwners([]ConnectionOwner{{SourceID: source.ID(), Release: func() { released.Add(1) }}}); err != nil {
		t.Fatal(err)
	}
	return p, source, released
}

func TestConnectionOwnerRetirementSerializesReplacement(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		first := &connectionOwnerPeer{done: make(chan struct{})}
		second := &connectionOwnerPeer{done: make(chan struct{})}
		releaseFirst := sync.OnceFunc(func() { close(first.done) })
		releaseSecond := sync.OnceFunc(func() { close(second.done) })
		t.Cleanup(releaseFirst)
		t.Cleanup(releaseSecond)
		dialer := &connectionOwnerDialer{peers: []upstream.Transport{first, second}}
		p, source, released := connectionOwnerPool(t, dialer)
		client, err := source.clientForCall(t.Context())
		if err != nil || client != first {
			t.Fatalf("initial connection: %v / %v", client, err)
		}
		source.discardClient(first)
		ctx, cancel := context.WithCancel(t.Context())
		canceled := make(chan error, 1)
		go func() { _, err := source.clientForCall(ctx); canceled <- err }()
		results := make(chan upstream.Transport, 2)
		failures := make(chan error, 2)
		for range 2 {
			go func() {
				peer, err := source.clientForCall(t.Context())
				results <- peer
				failures <- err
			}()
		}
		synctest.Wait()
		if dialer.dials.Load() != 1 || released.Load() != 0 || len(results) != 0 {
			t.Fatal("retiring reader allowed another dial or returned its source owner")
		}
		cancel()
		if err := <-canceled; !errors.Is(err, context.Canceled) || !errors.Is(err, errWaitingForDial) || Disposition(rpc.Response{Exchange: rpc.Exchange{Cause: err}}, nil, nil).HealthDelta != 0 {
			t.Fatalf("retirement wait cancellation was not health neutral: %v", err)
		}
		releaseFirst()
		for range 2 {
			if peer, err := <-results, <-failures; peer != second || err != nil {
				t.Fatalf("replacement connection: %v / %v", peer, err)
			}
		}
		if dialer.dials.Load() != 2 || released.Load() != 0 {
			t.Fatal("replacement did not share one generation or released the fleet owner")
		}
		p.Close()
		synctest.Wait()
		if released.Load() != 0 || second.closed.Load() != 1 {
			t.Fatal("Close refunded a reader still holding its connection")
		}
		releaseSecond()
		synctest.Wait()
		p.Close()
		if released.Load() != 1 {
			t.Fatalf("actual final reader exit releases = %d, want 1", released.Load())
		}
	})
}

func TestConnectionOwnerCloseKeepsLateDialUntilReaderExit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		peer := &connectionOwnerPeer{done: make(chan struct{})}
		dialer := &connectionOwnerDialer{peers: []upstream.Transport{peer}, entered: make(chan struct{}, 1), allow: make(chan struct{})}
		releasePeer := sync.OnceFunc(func() { close(peer.done) })
		releaseDial := sync.OnceFunc(func() { close(dialer.allow) })
		t.Cleanup(releasePeer)
		t.Cleanup(releaseDial)
		p, source, released := connectionOwnerPool(t, dialer)
		result := make(chan error, 1)
		go func() { _, err := source.clientForCall(t.Context()); result <- err }()
		<-dialer.entered
		p.Close()
		synctest.Wait()
		if released.Load() != 0 {
			t.Fatal("Close returned an owner while its dial still lived")
		}
		releaseDial()
		if err := <-result; !errors.Is(err, ErrClosed) {
			t.Fatalf("late dial was installed after closure: %v", err)
		}
		synctest.Wait()
		if released.Load() != 0 || peer.closed.Load() != 1 {
			t.Fatal("late transport was not closed or was refunded before Done")
		}
		releasePeer()
		synctest.Wait()
		if released.Load() != 1 {
			t.Fatalf("late reader final release count = %d", released.Load())
		}
	})
}

func TestConnectionOwnerAttachmentAndAllCapsPrecedeDial(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		dialer := &connectionOwnerDialer{}
		p, err := NewWithMembers(0, []Member{{Name: "one", URL: "ws://one.invalid", Dialer: dialer}, {Name: "two", URL: "ws://two.invalid", Dialer: dialer}})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(p.Close)
		var released atomic.Int32
		sources := p.Sources()
		owner := ConnectionOwner{SourceID: sources[0].ID(), Release: func() { released.Add(1) }}
		if err := p.AttachConnectionOwners([]ConnectionOwner{owner}); !errors.Is(err, rpc.ErrInvalidRequest) {
			t.Fatalf("partial fleet attachment: %v", err)
		}
		if err := p.CheckBoundedRead(512, 256); !errors.Is(err, upstream.ErrBoundedReadUnsupported) || released.Load() != 0 {
			t.Fatalf("failed attachment partially installed owners: %v", err)
		}
		if err := p.AttachConnectionOwners([]ConnectionOwner{owner, {SourceID: sources[1].ID(), Release: func() { released.Add(1) }}}); err != nil {
			t.Fatal(err)
		}
		for _, caps := range [][4]int64{{1025, 256, 512, 512}, {512, 1025, 512, 512}, {512, 256, 1025, 512}, {512, 256, 512, 1025}} {
			if err := p.CheckBoundedRead(caps[0], caps[1], caps[2], caps[3]); !errors.Is(err, rpc.ErrInvalidRequest) || !errors.Is(err, upstream.ErrBoundedReadUnsupported) {
				t.Fatalf("cap %v exceeded the connection before root admission: %v", caps, err)
			}
		}
		if err := p.CheckBoundedRead(1024, 1024, 1024, 1024); err != nil || dialer.dials.Load() != 0 {
			t.Fatalf("exact ceiling preflight dialed or failed: %v", err)
		}
		p.Close()
		synctest.Wait()
		if released.Load() != 2 {
			t.Fatalf("unused fleet owner releases = %d", released.Load())
		}
	})
}
