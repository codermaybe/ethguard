package runtime

import (
	"context"
	"fmt"
	"math/big"
	"sync"
	"testing"

	"github.com/codermaybe/ethguard/internal/sources/pool"
	"github.com/codermaybe/ethguard/internal/sources/transport"
	nativehttp "github.com/codermaybe/ethguard/internal/sources/transport/http"
	"github.com/codermaybe/ethguard/rpc"
	"github.com/codermaybe/ethguard/rpctest"
)

// Evidence conservation fixtures make all expected head responses observable
// before permitting a majority decision. Fast completion has separate tests.
func collectedHeadPool(t *testing.T, nodes []*rpctest.Node, width int) *pool.Pool {
	t.Helper()
	d := &collectedHeadDialer{Dialer: nativehttp.NewDialer(), width: width, ready: make(chan struct{})}
	members := make([]pool.Member, len(nodes))
	for i, n := range nodes {
		members[i] = pool.Member{Name: fmt.Sprintf("node-%d", i), URL: n.URL()}
	}
	p, err := pool.NewWithMembers(0, members, pool.WithDialer(d))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Close)
	return p
}

type collectedHeadDialer struct {
	transport.Dialer
	mu             sync.Mutex
	width, arrived int
	ready          chan struct{}
}

func (d *collectedHeadDialer) DialContext(ctx context.Context, endpoint string) (transport.Transport, error) {
	t, err := d.Dialer.DialContext(ctx, endpoint)
	if err != nil {
		return nil, err
	}
	return &collectedHeadTransport{Transport: t, owner: d}, nil
}

func (d *collectedHeadDialer) SupportsBoundedReads() bool { return true }

type collectedHeadTransport struct {
	transport.Transport
	owner *collectedHeadDialer
}

func (t *collectedHeadTransport) Call(ctx context.Context, method string, params ...any) rpc.Response {
	return t.awaitHead(ctx, method, t.Transport.Call(ctx, method, params...))
}

func (t *collectedHeadTransport) CallBounded(ctx context.Context, limit int64, method string, params ...any) rpc.Response {
	bounded, ok := t.Transport.(transport.BoundedCaller)
	if !ok {
		return rpc.Response{Exchange: rpc.Exchange{Cause: transport.ErrBoundedReadUnsupported}}
	}
	return t.awaitHead(ctx, method, bounded.CallBounded(ctx, limit, method, params...))
}

func (t *collectedHeadTransport) ChainIDBounded(ctx context.Context, limit int64) (*big.Int, error) {
	prober, ok := t.Transport.(transport.BoundedIdentityProber)
	if !ok {
		return nil, transport.ErrBoundedReadUnsupported
	}
	return prober.ChainIDBounded(ctx, limit)
}

func (t *collectedHeadTransport) awaitHead(ctx context.Context, method string, response rpc.Response) rpc.Response {
	if method != "eth_getBlockByNumber" || response.Answer.Kind == rpc.AnswerUnassessed {
		return response
	}
	d := t.owner
	d.mu.Lock()
	d.arrived++
	if d.arrived == d.width {
		close(d.ready)
	}
	d.mu.Unlock()
	select {
	case <-d.ready:
	case <-ctx.Done():
	}
	return response
}
