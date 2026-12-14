package read

import (
	"context"
	"math/big"
	"sync"
	"testing"

	"github.com/codermaybe/ethguard/internal/sources/pool"
	"github.com/codermaybe/ethguard/internal/sources/transport"
	nativehttp "github.com/codermaybe/ethguard/internal/sources/transport/http"
	"github.com/codermaybe/ethguard/rpc"
)

// collectedResponsePool schedules evidence fixtures so all expected HTTP
// responses have arrived before any reaches the resolver. These fixtures test
// complete evidence and health accounting, independently of first-majority
// completion. The real majority rule and HTTP parsing remain in use.
func collectedResponsePool(t testing.TB, chain uint64, method string, members []pool.Member, absent map[string]bool) *pool.Pool {
	t.Helper()
	d := &collectedResponseDialer{Dialer: nativehttp.NewDialer(), method: method}
	p := fixedPoolWith(t, chain, []pool.PoolOption{pool.WithDialer(d)}, members...)
	d.width = func() int {
		n := 0
		for _, src := range p.VotingMembers() {
			// The gate fixtures deliberately make three consecutive malformed
			// responses, then test the remaining two-source collection rounds.
			if !absent[src.URL()] && src.Health().ConsecutiveFailures < 3 {
				n++
			}
		}
		return n
	}
	return p
}

type collectedResponseDialer struct {
	transport.Dialer
	method  string
	width   func() int
	mu      sync.Mutex
	arrived int
	wave    chan struct{}
}

func (d *collectedResponseDialer) SupportsBoundedReads() bool { return true }

func (d *collectedResponseDialer) DialContext(ctx context.Context, url string) (transport.Transport, error) {
	t, err := d.Dialer.DialContext(ctx, url)
	if err != nil {
		return nil, err
	}
	return &collectedResponseTransport{Transport: t, owner: d}, nil
}

type collectedResponseTransport struct {
	transport.Transport
	owner *collectedResponseDialer
}

func (t *collectedResponseTransport) CallBounded(ctx context.Context, limit int64, method string, params ...any) rpc.Response {
	var response rpc.Response
	if bounded, ok := t.Transport.(transport.BoundedCaller); ok {
		response = bounded.CallBounded(ctx, limit, method, params...)
	} else {
		response = t.Transport.Call(ctx, method, params...)
	}
	return t.syncWave(ctx, method, response)
}

func (t *collectedResponseTransport) ChainIDBounded(ctx context.Context, limit int64) (*big.Int, error) {
	if bounded, ok := t.Transport.(transport.BoundedIdentityProber); ok {
		return bounded.ChainIDBounded(ctx, limit)
	}
	return t.Transport.ChainID(ctx)
}

func (t *collectedResponseTransport) Call(ctx context.Context, method string, params ...any) rpc.Response {
	return t.syncWave(ctx, method, t.Transport.Call(ctx, method, params...))
}

func (t *collectedResponseTransport) syncWave(ctx context.Context, method string, response rpc.Response) rpc.Response {
	d := t.owner
	if method != d.method || response.CandidateErr(true) != nil {
		return response
	}
	d.mu.Lock()
	if d.wave == nil {
		d.wave = make(chan struct{})
	}
	wave := d.wave
	d.arrived++
	if d.arrived >= d.width() {
		close(wave)
		d.wave, d.arrived = nil, 0
	}
	d.mu.Unlock()
	select {
	case <-wave:
	case <-ctx.Done():
	}
	// A completed response stays a completed response even if another
	// member satisfied the majority before this goroutine was scheduled.
	return response
}
