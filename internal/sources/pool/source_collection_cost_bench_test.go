package pool

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"sync/atomic"
	"testing"
	"time"

	upstream "github.com/codermaybe/ethguard/internal/sources/transport"
	"github.com/codermaybe/ethguard/rpc"
)

// The source-collection cost baselines measure the pool's own fan-out
// machinery — gate decisions, slot dispatch, emission recording, and health
// accounting — against an in-process transport, so the numbers describe pool
// behavior rather than a network stack. The per-source adaptive scheduler
// (monitor.acquireRequest) paces sequential requests per source; every
// benchmark warms the pace down to its floor before timing, so the timed
// window sees the steady-state pacing cost production traffic sees.
const benchResultPayload = `{"jsonrpc":"2.0","id":1,"result":"0x1"}`

// benchFleetTransport answers one fixed result and counts the wire requests
// that actually crossed the transport seam. The cancellation benchmark stops
// the round while the first request still owns its concurrency slot.
type benchFleetTransport struct {
	requests atomic.Int64
	cancel   context.CancelFunc
	result   json.RawMessage
}

func (t *benchFleetTransport) Call(ctx context.Context, _ string, _ ...any) rpc.Response {
	t.requests.Add(1)
	if t.cancel != nil {
		t.cancel()
		<-ctx.Done()
		return rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeStarted, Cause: ctx.Err()}}
	}
	return rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeCompleted}, Answer: rpc.Answer{Kind: rpc.AnswerResult, Result: append(json.RawMessage(nil), t.result...)}}
}

func (t *benchFleetTransport) ChainID(context.Context) (*big.Int, error) {
	return new(big.Int), nil
}

func (t *benchFleetTransport) Close() {}

// benchFleetDialer hands each endpoint its own transport so one benchmark can
// block or count individual members.
type benchFleetDialer struct {
	transports map[string]*benchFleetTransport
}

func (d *benchFleetDialer) DialContext(_ context.Context, rawURL string) (upstream.Transport, error) {
	return d.transports[rawURL], nil
}

// benchFleet is one voting basis of n members over one shared dialer.
type benchFleet struct {
	p          *Pool
	dialer     *benchFleetDialer
	members    []*Source
	transports []*benchFleetTransport
}

func newBenchFleet(tb testing.TB, n int) *benchFleet {
	tb.Helper()
	f := &benchFleet{
		dialer:     &benchFleetDialer{transports: make(map[string]*benchFleetTransport, n)},
		transports: make([]*benchFleetTransport, n),
	}
	for i := range n {
		url := "https://fleet-" + string(rune('a'+i)) + ".bench"
		tr := &benchFleetTransport{result: json.RawMessage(benchResultPayload)}
		f.transports[i] = tr
		f.dialer.transports[url] = tr
	}
	f.p = testPool(tb, 0, WithDialer(f.dialer))
	for i := range n {
		url := "https://fleet-" + string(rune('a'+i)) + ".bench"
		src, err := f.p.join("fleet-"+string(rune('a'+i)), url)
		if err != nil {
			tb.Fatal(err)
		}
		f.members = append(f.members, src)
	}
	tb.Cleanup(f.p.Close)
	return f
}

// warmPace drives successful rounds until every member's scheduler reaches
// its steady-state pace floor, keeping the timed window out of the initial
// 20ms backoff.
func (f *benchFleet) warmPace(b *testing.B, rounds int) {
	b.Helper()
	for range rounds {
		if _, err := f.p.drainReadStream(context.Background(), "eth_blockNumber", nil, CollectOptions{Timeout: 5 * time.Second}); err != nil {
			b.Fatal(err)
		}
	}
}

// Measure the stream and its drain. Verify membership, health and wire counts
// outside the timed loop. The first gated members should never reach the wire.
func (f *benchFleet) benchmarkStream(b *testing.B, gated int, reason error) {
	b.Helper()
	if gated < len(f.members) {
		f.warmPace(b, 40)
	}
	before := make([]uint64, len(f.members))
	for i, src := range f.members {
		before[i] = src.Health().Successes
		f.transports[i].requests.Store(0)
	}
	var last []Emission
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		emissions, err := f.p.drainReadStream(b.Context(), "eth_blockNumber", nil, CollectOptions{})
		if err != nil {
			b.Fatal(err)
		}
		last = emissions
	}
	b.StopTimer()
	if len(last) != len(f.members) {
		b.Fatalf("slot count = %d, want %d", len(last), len(f.members))
	}
	var wire int64
	var successes uint64
	for i, src := range f.members {
		em := emissionForSource(b, last, src)
		calls := f.transports[i].requests.Load()
		h := src.Health()
		if i < gated {
			if em.Attempted || !errors.Is(em.Response.Err(), reason) || calls != 0 || h.Failures != 0 || h.Successes != before[i] {
				b.Fatalf("gated member %d = %+v, requests=%d health=%+v", i, em, calls, h)
			}
		} else if !em.Attempted || em.Response.Err() != nil || calls != int64(b.N) || h.Successes-before[i] != uint64(b.N) {
			b.Fatalf("live member %d = %+v, requests=%d health=%+v", i, em, calls, h)
		}
		wire += calls
		successes += h.Successes - before[i]
	}
	b.ReportMetric(float64(wire)/float64(b.N), "wire-req/op")
	if wire != 0 {
		b.ReportMetric(float64(successes)/float64(wire), "health-successes/req")
	}
}

func BenchmarkReadStreamHealthyBasis(b *testing.B) {
	for _, members := range []int{1, 3, 5} {
		b.Run(fmt.Sprintf("members-%d", members), func(b *testing.B) {
			newBenchFleet(b, members).benchmarkStream(b, 0, nil)
		})
	}
}

// Identity quarantine provides a stable gate throughout the benchmark.
// Cooling members can recover mid-run and are covered by virtual-time tests.
func BenchmarkReadStreamAllGated(b *testing.B) {
	f := newBenchFleet(b, 3)
	for _, src := range f.members {
		src.identityInvalid = true
	}
	f.benchmarkStream(b, len(f.members), ErrChainIDMismatch)
}

func BenchmarkReadStreamPartialGate(b *testing.B) {
	f := newBenchFleet(b, 5)
	for _, src := range f.members[:2] {
		src.identityInvalid = true
	}
	f.benchmarkStream(b, 2, ErrChainIDMismatch)
}

func BenchmarkReadStreamClosedMember(b *testing.B) {
	f := newBenchFleet(b, 3)
	f.members[0].close()
	f.benchmarkStream(b, 1, ErrClosed)
}

// Cancel at the first transport dispatch while the other members wait for
// the only concurrency slot. Cancellation must prevent any further dispatch.
func BenchmarkReadStreamCancelledWhileWaiting(b *testing.B) {
	f := newBenchFleet(b, 3)
	f.warmPace(b, 40)
	var lastEmissions []Emission
	var before int64
	for _, tr := range f.transports {
		before += tr.requests.Load()
	}
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		ctx, cancel := context.WithCancel(b.Context())
		for _, tr := range f.transports {
			tr.cancel = cancel
		}
		emissions, err := f.p.drainReadStream(ctx, "eth_blockNumber", nil, CollectOptions{MaxConcurrent: 1})
		cancel()
		if !errors.Is(err, context.Canceled) {
			b.Fatalf("stream error = %v, want cancellation", err)
		}
		lastEmissions = emissions
	}
	b.StopTimer()
	if len(lastEmissions) != len(f.members) {
		b.Fatalf("slots = %d, want the full basis despite cancellation", len(lastEmissions))
	}
	attempted := 0
	var after int64
	for i, src := range f.members {
		after += f.transports[i].requests.Load()
		em := emissionForSource(b, lastEmissions, src)
		if em.Attempted {
			attempted++
		}
		if !errors.Is(em.Response.Err(), context.Canceled) || src.Health().Failures != 0 {
			b.Fatalf("unexpected cancellation or penalty: %+v, %+v", em, src.Health())
		}
	}
	if attempted != 1 || after-before != int64(b.N) {
		b.Fatalf("last round attempted %d, wire requests=%d over %d rounds", attempted, after-before, b.N)
	}
}
