package pool

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/ethereum/go-ethereum/ethclient"
	gethrpc "github.com/ethereum/go-ethereum/rpc"

	upstream "github.com/codermaybe/ethguard/internal/sources/transport"
	nativehttp "github.com/codermaybe/ethguard/internal/sources/transport/http"
	gethadapter "github.com/codermaybe/ethguard/internal/verification/testkit/gethoracle"
	"github.com/codermaybe/ethguard/rpc"
	"github.com/codermaybe/ethguard/rpctest"
)

// --- Fake dialer + fake RPC node --------------------------------------------

// fakeNode serves an in-process JSON-RPC server speaking a minimal namespace.
type fakeNode struct {
	blockNum atomic.Int64
	tracker  *callTracker
}

type callTracker struct {
	active    atomic.Int64
	maxActive atomic.Int64
	delay     time.Duration
	entered   chan<- struct{}
	release   <-chan struct{}
}

func (t *callTracker) enter() func() {
	active := t.active.Add(1)
	for {
		maxActive := t.maxActive.Load()
		if active <= maxActive || t.maxActive.CompareAndSwap(maxActive, active) {
			break
		}
	}
	if t.entered != nil {
		t.entered <- struct{}{}
	}
	if t.release != nil {
		<-t.release
	} else {
		time.Sleep(t.delay)
	}
	return func() { t.active.Add(-1) }
}

// fakeAPI exposes the node's RPC methods.
type fakeAPI struct {
	n *fakeNode
}

func (a *fakeAPI) ChainId() (interface{}, error) { return "0x1", nil }

type fakeRPCError struct {
	code int
}

func (e fakeRPCError) Error() string  { return "protocol error" }
func (e fakeRPCError) ErrorCode() int { return e.code }

// BlockNumber returns a value for the eth_blockNumber method (per-node counter).
func (a *fakeAPI) BlockNumber() (interface{}, error) {
	if a.n.tracker != nil {
		defer a.n.tracker.enter()()
	}
	return a.n.blockNum.Add(1), nil
}

func (a *fakeAPI) Fail() (interface{}, error) {
	return nil, errors.New("execution reverted")
}

func (a *fakeAPI) ProtocolFailure() (interface{}, error) {
	return nil, fakeRPCError{code: -32700}
}

func (a *fakeAPI) ServerFailure() (interface{}, error) {
	return nil, fakeRPCError{code: -32603}
}

// newFakeDialer returns a dialer that spins up an in-memory RPC node per URL,
// so each Source gets its own independent value. It counts dials per URL.
type newFakeDialer struct {
	mu          sync.Mutex
	dials       map[string]int
	fails       map[string]error
	closeFirst  map[string]bool
	dialDelay   time.Duration
	track       *callTracker
	clients     map[string][]*ethclient.Client
	dialEntered chan<- struct{}
	dialRelease <-chan struct{}
}

func (d *newFakeDialer) DialContext(ctx context.Context, rawURL string) (upstream.Transport, error) {
	d.mu.Lock()
	d.dials[rawURL]++
	dialNumber := d.dials[rawURL]
	err := d.fails[rawURL]
	closeFirst := d.closeFirst[rawURL]
	d.mu.Unlock()
	if err != nil {
		return nil, err
	}
	if d.dialDelay > 0 {
		time.Sleep(d.dialDelay)
	}
	if d.dialEntered != nil {
		d.dialEntered <- struct{}{}
	}
	if d.dialRelease != nil {
		select {
		case <-d.dialRelease:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}

	n := &fakeNode{tracker: d.track}
	server := gethrpc.NewServer()
	if err := server.RegisterName("eth", &fakeAPI{n: n}); err != nil {
		return nil, err
	}

	client := ethclient.NewClient(gethrpc.DialInProc(server))
	if closeFirst && dialNumber == 1 {
		client.Close()
	}
	d.mu.Lock()
	if d.clients != nil {
		d.clients[rawURL] = append(d.clients[rawURL], client)
	}
	d.mu.Unlock()
	return gethadapter.NewGethTransport(client), nil
}

// --- Tests -------------------------------------------------------------------

func TestCollectFanoutReturnsOneEmissionPerSource(t *testing.T) {
	d := &newFakeDialer{dials: make(map[string]int)}
	p := testPool(t, 0, WithDialer(d))

	if _, err := p.join("a", "https://a.example"); err != nil {
		t.Fatal(err)
	}
	if _, err := p.join("b", "https://b.example"); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	ems, err := p.Collect(ctx, "eth_blockNumber", nil, CollectOptions{})
	if err != nil {
		t.Fatalf("Collect: %v", err)
	}
	if len(ems) != 2 {
		t.Fatalf("expected 2 emissions, got %d", len(ems))
	}
	for i, em := range ems {
		if em.Response.Err() != nil {
			t.Fatalf("emission %d: unexpected err %v", i, em.Response.Err())
		}
		if len(em.Response.Answer.Result) == 0 {
			t.Fatalf("emission %d: no value", i)
		}
	}
}

func TestCollectRejectsUnexpectedChainID(t *testing.T) {
	d := &newFakeDialer{dials: make(map[string]int)}
	p := testPool(t, 5, WithDialer(d))
	src, err := p.join("a", "https://a.example")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.Collect(context.Background(), "eth_blockNumber", nil, CollectOptions{}); !errors.Is(err, ErrChainIDMismatch) {
		t.Fatalf("expected chain ID mismatch, got %v", err)
	}
	if src.eligible(time.Now()) {
		t.Fatal("chain-mismatched source must remain ineligible")
	}
}

func TestCollectDialOncePerSource(t *testing.T) {
	d := &newFakeDialer{dials: make(map[string]int)}
	p := testPool(t, 0, WithDialer(d))
	if _, err := p.join("a", "https://a.example"); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	for i := 0; i < 3; i++ {
		if _, err := p.Collect(ctx, "eth_blockNumber", nil, CollectOptions{}); err != nil {
			t.Fatalf("call %d: %v", i, err)
		}
	}

	if got := d.dials["https://a.example"]; got != 1 {
		t.Fatalf("expected single dial, got %d", got)
	}
}

func TestCollectDeadlineIncludesWaitForSharedDial(t *testing.T) {
	entered := make(chan struct{}, 1)
	release := make(chan struct{})
	d := &newFakeDialer{
		dials:       make(map[string]int),
		dialEntered: entered,
		dialRelease: release,
	}
	p := testPool(t, 0, WithDialer(d))
	defer p.Close()
	src, err := p.join("a", "https://a.example")
	if err != nil {
		t.Fatal(err)
	}

	firstDone := make(chan error, 1)
	go func() {
		_, err := p.Collect(context.Background(), "eth_blockNumber", nil, CollectOptions{})
		firstDone <- err
	}()
	<-entered

	type collectResult struct {
		emissions []Emission
		err       error
	}
	secondDone := make(chan collectResult, 1)
	go func() {
		emissions, err := p.Collect(context.Background(), "eth_blockNumber", nil, CollectOptions{
			Timeout: 20 * time.Millisecond,
		})
		secondDone <- collectResult{emissions: emissions, err: err}
	}()

	var second collectResult
	select {
	case second = <-secondDone:
	case <-time.After(200 * time.Millisecond):
		close(release)
		firstErr := <-firstDone
		<-secondDone
		t.Fatalf("Collect remained blocked waiting for another call's dial (first call: %v)", firstErr)
	}
	if second.err == nil {
		t.Fatal("expected the short collection to time out")
	}
	if len(second.emissions) != 1 {
		t.Fatalf("expected one emission, got %+v", second.emissions)
	}
	// The waiter gave up either on its own deadline or while waiting for the
	// shared dial; both must surface the deadline cause, not a dial failure.
	if !errors.Is(second.emissions[0].Response.Err(), context.DeadlineExceeded) && !errors.Is(second.emissions[0].Response.Err(), errWaitingForDial) {
		t.Fatalf("expected a deadline or waiting emission, got %+v", second.emissions)
	}
	if got := src.Health(); got.Failures != 0 {
		t.Fatalf("waiting for a shared dial should not count as a source failure: %+v", got)
	}

	close(release)
	if err := <-firstDone; err != nil {
		t.Fatalf("first Collect: %v", err)
	}
	if got := d.dials["https://a.example"]; got != 1 {
		t.Fatalf("expected one shared dial, got %d", got)
	}
}

func TestCollectRespectsMaxConcurrent(t *testing.T) {
	tracker := &callTracker{delay: 25 * time.Millisecond}
	d := &newFakeDialer{
		dials: make(map[string]int),
		track: tracker,
	}
	p := testPool(t, 0, WithDialer(d))
	for _, name := range []string{"a", "b", "c", "d", "e", "f"} {
		if _, err := p.join(name, "https://"+name+".example"); err != nil {
			t.Fatal(err)
		}
	}

	ems, err := p.Collect(context.Background(), "eth_blockNumber", nil, CollectOptions{
		MaxConcurrent: 2,
	})
	if err != nil {
		t.Fatalf("Collect: %v", err)
	}
	if len(ems) != 6 {
		t.Fatalf("expected 6 emissions, got %d", len(ems))
	}
	if got := tracker.maxActive.Load(); got != 2 {
		t.Fatalf("expected at most 2 concurrent calls, got %d", got)
	}
}

func TestCollectRecordsPerSourceHealthWithoutBlockingSuccess(t *testing.T) {
	dialErr := errors.New("dial failed")
	d := &newFakeDialer{
		dials: make(map[string]int),
		fails: map[string]error{"https://b.example": dialErr},
	}
	p := testPool(t, 0, WithDialer(d))
	a, err := p.join("a", "https://a.example")
	if err != nil {
		t.Fatal(err)
	}
	b, err := p.join("b", "https://b.example")
	if err != nil {
		t.Fatal(err)
	}

	ems, err := p.Collect(context.Background(), "eth_blockNumber", nil, CollectOptions{})
	if err != nil {
		t.Fatalf("Collect: %v", err)
	}
	if len(ems) != 2 {
		t.Fatalf("expected 2 emissions, got %d", len(ems))
	}
	if ems[0].Src != a || ems[0].Response.Err() != nil || len(ems[0].Response.Answer.Result) == 0 {
		t.Fatalf("unexpected successful emission: %+v", ems[0])
	}
	if ems[1].Src != b || !errors.Is(ems[1].Response.Err(), dialErr) || ems[1].Response.Answer.Result != nil {
		t.Fatalf("unexpected failed emission: %+v", ems[1])
	}

	if got := a.Health(); got.Successes != 1 || got.Failures != 0 {
		t.Fatalf("unexpected healthy source stats: %+v", got)
	}
	if got := b.Health(); got.Successes != 0 || got.Failures != 1 || !errors.Is(got.LastError, dialErr) {
		t.Fatalf("unexpected failed source stats: %+v", got)
	}
}

func TestCollectTreatsJSONRPCErrorAsAHealthyResponse(t *testing.T) {
	d := &newFakeDialer{dials: make(map[string]int)}
	p := testPool(t, 0, WithDialer(d))
	src, err := p.join("a", "https://a.example")
	if err != nil {
		t.Fatal(err)
	}

	ems, err := p.Collect(context.Background(), "eth_fail", nil, CollectOptions{})
	if err != nil {
		t.Fatalf("expected valid JSON-RPC error to count as a response: %v", err)
	}
	if len(ems) != 1 || ems[0].Response.Err() == nil {
		t.Fatalf("expected the JSON-RPC error in its emission, got %+v", ems)
	}
	if got := src.Health(); got.Successes != 1 || got.Failures != 0 {
		t.Fatalf("expected a healthy response observation, got %+v", got)
	}
}

func TestCollectRecordsJSONRPCProtocolErrorAsFailure(t *testing.T) {
	d := &newFakeDialer{dials: make(map[string]int)}
	p := testPool(t, 0, WithDialer(d))
	src, err := p.join("a", "https://a.example")
	if err != nil {
		t.Fatal(err)
	}

	ems, err := p.Collect(context.Background(), "eth_protocolFailure", nil, CollectOptions{})
	if err != nil {
		t.Fatalf("expected protocol error emission to be returned: %v", err)
	}
	if len(ems) != 1 || ems[0].Response.Err() == nil {
		t.Fatalf("expected protocol error emission, got %+v", ems)
	}
	if got := src.Health(); got.Successes != 0 || got.Failures != 1 {
		t.Fatalf("expected protocol failure observation, got %+v", got)
	}
}

func TestCollectTemporarilyExcludesRepeatedlyFailingSource(t *testing.T) {
	d := &newFakeDialer{dials: make(map[string]int)}
	p := testPool(t, 0, WithDialer(d))
	src, err := p.join("a", "https://a.example")
	if err != nil {
		t.Fatal(err)
	}

	for i := 0; i < eligibleFailureThreshold; i++ {
		if _, err := p.Collect(context.Background(), "eth_protocolFailure", nil, CollectOptions{}); err != nil {
			t.Fatalf("failure %d: %v", i+1, err)
		}
	}
	if got := src.Health().ConsecutiveFailures; got != eligibleFailureThreshold {
		t.Fatalf("expected %d consecutive failures, got %d", eligibleFailureThreshold, got)
	}
	emissions, err := p.Collect(context.Background(), "eth_protocolFailure", nil, CollectOptions{})
	if !errors.Is(err, ErrNoEligibleSource) {
		t.Fatalf("expected no-eligible-source class, got %v", err)
	}
	if len(emissions) != 0 {
		t.Fatalf("expected no emissions from an open circuit, got %+v", emissions)
	}
	if got := d.dials["https://a.example"]; got != 1 {
		t.Fatalf("open circuit should avoid another dial, got %d", got)
	}
}

func TestCollectDoesNotBlameSourceForCallerDeadline(t *testing.T) {
	tracker := &callTracker{delay: 100 * time.Millisecond}
	d := &newFakeDialer{
		dials: make(map[string]int),
		track: tracker,
	}
	p := testPool(t, 0, WithDialer(d))
	src, err := p.join("a", "https://a.example")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Millisecond)
	defer cancel()

	if _, err := p.Collect(ctx, "eth_blockNumber", nil, CollectOptions{Timeout: time.Second}); err == nil {
		t.Fatal("expected caller deadline")
	} else if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected caller deadline to be preserved, got %v", err)
	}
	if got := src.Health(); got.Successes != 0 || got.Failures != 0 {
		t.Fatalf("expected no source observation for caller deadline, got %+v", got)
	}
}

func TestCollectDoesNotBlameSourceForCallerCancellation(t *testing.T) {
	d := &newFakeDialer{dials: make(map[string]int)}
	p := testPool(t, 0, WithDialer(d))
	src, err := p.join("a", "https://a.example")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	if _, err := p.Collect(ctx, "eth_blockNumber", nil, CollectOptions{}); err == nil {
		t.Fatal("expected canceled collection")
	}
	if got := src.Health(); got.Successes != 0 || got.Failures != 0 {
		t.Fatalf("expected no source observation for caller cancellation, got %+v", got)
	}
}

func TestCollectDoesNotBlameSourceThatNeverAcquiredConcurrencySlot(t *testing.T) {
	tracker := &callTracker{delay: 100 * time.Millisecond}
	d := &newFakeDialer{
		dials: make(map[string]int),
		track: tracker,
	}
	p := testPool(t, 0, WithDialer(d))
	for _, name := range []string{"a", "b"} {
		if _, err := p.join(name, "https://"+name+".example"); err != nil {
			t.Fatal(err)
		}
	}

	if _, err := p.Collect(context.Background(), "eth_blockNumber", nil, CollectOptions{
		Timeout:       10 * time.Millisecond,
		MaxConcurrent: 1,
	}); err == nil {
		t.Fatal("expected collection timeout")
	}

	var failures uint64
	for _, src := range p.Sources() {
		failures += src.Health().Failures
	}
	if failures != 1 {
		t.Fatalf("expected only the attempted source to fail, got %d failures", failures)
	}
}

func TestCollectLatencyExcludesConcurrencyQueueTime(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const callTime = 20 * time.Millisecond
		peer := &recoveryPeer{call: func(context.Context, string, ...any) rpc.Response {
			time.Sleep(callTime)
			return recoveredAnswer()
		}}
		p := testPool(t, 0, WithDialer(&contractDialer{transport: peer}))
		for _, name := range []string{"a", "b", "c", "d", "e"} {
			if _, err := p.join(name, "https://"+name+".example"); err != nil {
				t.Fatal(err)
			}
		}

		// The virtual clock advances only while every goroutine is blocked.
		// Five serialized calls therefore create exact 20/40/60/80ms queue
		// waits, independently of race instrumentation or machine load.
		started := time.Now()
		emissions, err := p.Collect(t.Context(), "eth_blockNumber", nil, CollectOptions{MaxConcurrent: 1})
		if err != nil {
			t.Fatalf("Collect: %v", err)
		}
		if len(emissions) != 5 || time.Since(started) != 5*callTime {
			t.Fatalf("fixture did not serialize five calls: count=%d elapsed=%v", len(emissions), time.Since(started))
		}
		for _, emission := range emissions {
			if emission.RTT != callTime || emission.Src.Health().LatencyEWMA != callTime {
				t.Fatalf("source %s includes queue time: RTT=%v EWMA=%v, want %v", emission.Src.ID(), emission.RTT, emission.Src.Health().LatencyEWMA, callTime)
			}
		}
	})
}

func TestCollectLatencyExcludesLazyDialOnFirstSample(t *testing.T) {
	// The first call through a source pays the lazy dial and the first-use
	// chain-ID verification before its Call; neither may inflate the
	// RTT sample that health percentiles keep. A 100ms dial must not appear
	// in the first sample of either fan-out path.
	const (
		dialDelay    = 100 * time.Millisecond
		rttAllowance = 50 * time.Millisecond
	)
	d := &newFakeDialer{dials: make(map[string]int), dialDelay: dialDelay}
	p := testPool(t, 1, WithDialer(d)) // first call also pays eth_chainId
	for _, name := range []string{"a", "b"} {
		if _, err := p.join(name, "https://"+name+".example"); err != nil {
			t.Fatal(err)
		}
	}

	ems, err := p.Collect(context.Background(), "eth_blockNumber", nil, CollectOptions{
		Sources: p.Sources()[:1],
		Timeout: 5 * time.Second,
	})
	if err != nil {
		t.Fatalf("Collect: %v", err)
	}
	if len(ems) != 1 || ems[0].Response.Err() != nil || ems[0].Response.Answer.Result == nil {
		t.Fatalf("unexpected first emission: %+v", ems)
	}
	if got := ems[0].RTT; got > rttAllowance {
		t.Fatalf("first Collect sample includes lazy dial: RTT=%v", got)
	}
	if got := p.Sources()[0].Health().LatencyEWMA; got > rttAllowance {
		t.Fatalf("first health sample includes lazy dial: EWMA=%v", got)
	}

	forwardEms, err := p.Forward(context.Background(), "eth_blockNumber", nil, CollectOptions{
		Sources: p.Sources()[1:],
		Timeout: 5 * time.Second,
	})
	if err != nil {
		t.Fatalf("Forward: %v", err)
	}
	if len(forwardEms) == 0 || forwardEms[0].Response.Err() != nil || forwardEms[0].Response.Answer.Result == nil {
		t.Fatalf("unexpected Forward emission: %+v", forwardEms)
	}
	if got := forwardEms[0].RTT; got > rttAllowance {
		t.Fatalf("first Forward sample includes lazy dial: RTT=%v", got)
	}
	if got := d.dials["https://a.example"]; got != 1 {
		t.Fatalf("expected the lazy dial to actually happen, got %d dials", got)
	}
}

func TestPoolCloseReleasesConnectionsAndRejectsFurtherUse(t *testing.T) {
	d := &newFakeDialer{
		dials:   make(map[string]int),
		clients: make(map[string][]*ethclient.Client),
	}
	p := testPool(t, 0, WithDialer(d))
	if _, err := p.join("a", "https://a.example"); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Collect(context.Background(), "eth_blockNumber", nil, CollectOptions{}); err != nil {
		t.Fatalf("Collect: %v", err)
	}

	p.Close()
	p.Close() // idempotent

	var result interface{}
	client := d.clients["https://a.example"][0]
	if err := client.Client().CallContext(context.Background(), &result, "eth_blockNumber"); !errors.Is(err, gethrpc.ErrClientQuit) {
		t.Fatalf("expected underlying client closed, got %v", err)
	}
	if _, err := p.Collect(context.Background(), "eth_blockNumber", nil, CollectOptions{}); !errors.Is(err, ErrClosed) {
		t.Fatalf("expected closed pool error, got %v", err)
	}
	if _, err := p.join("b", "https://b.example"); !errors.Is(err, ErrClosed) {
		t.Fatalf("expected member admission on a closed pool to fail, got %v", err)
	}
}

func TestPoolCloseDoesNotBlameOrReviveInFlightSource(t *testing.T) {
	entered := make(chan struct{}, 1)
	release := make(chan struct{})
	d := &newFakeDialer{
		dials: make(map[string]int),
		track: &callTracker{entered: entered, release: release},
	}
	p := testPool(t, 0, WithDialer(d))
	src, err := p.join("a", "https://a.example")
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := p.Collect(context.Background(), "eth_blockNumber", nil, CollectOptions{})
		done <- err
	}()
	<-entered

	p.Close()
	close(release)
	if err := <-done; err == nil {
		t.Fatal("expected in-flight collection to stop when pool closes")
	}
	src.mu.RLock()
	closed, client := src.closed, src.client
	src.mu.RUnlock()
	if !closed || client != nil {
		t.Fatal("expected closed source without a retained connection")
	}
	if got := src.Health(); got.Successes != 0 || got.Failures != 0 {
		t.Fatalf("expected Close not to affect source health, got %+v", got)
	}
}

func TestPoolCloseCancelsInFlightDial(t *testing.T) {
	entered := make(chan struct{}, 1)
	release := make(chan struct{})
	d := &newFakeDialer{
		dials:       make(map[string]int),
		dialEntered: entered,
		dialRelease: release,
	}
	p := testPool(t, 0, WithDialer(d))
	if _, err := p.join("a", "https://a.example"); err != nil {
		t.Fatal(err)
	}
	collectDone := make(chan error, 1)
	go func() {
		_, err := p.Collect(context.Background(), "eth_blockNumber", nil, CollectOptions{})
		collectDone <- err
	}()
	<-entered

	closeDone := make(chan struct{})
	go func() {
		p.Close()
		close(closeDone)
	}()
	select {
	case <-closeDone:
		close(release)
	case <-time.After(50 * time.Millisecond):
		close(release)
		<-closeDone
		t.Fatal("Close blocked behind in-flight dial")
	}
	if err := <-collectDone; err == nil {
		t.Fatal("expected canceled dial to fail collection")
	}
}

func TestCollectRedialsAfterUnrecoverableClientFailure(t *testing.T) {
	d := &newFakeDialer{
		dials:      make(map[string]int),
		closeFirst: map[string]bool{"https://a.example": true},
	}
	p := testPool(t, 0, WithDialer(d))
	if _, err := p.join("a", "https://a.example"); err != nil {
		t.Fatal(err)
	}

	if _, err := p.Collect(context.Background(), "eth_blockNumber", nil, CollectOptions{}); err == nil {
		t.Fatal("expected first call through closed client to fail")
	}
	if _, err := p.Collect(context.Background(), "eth_blockNumber", nil, CollectOptions{}); err != nil {
		t.Fatalf("expected second call to redial successfully: %v", err)
	}
	if got := d.dials["https://a.example"]; got != 2 {
		t.Fatalf("expected two dials, got %d", got)
	}
}

func TestPoolMemberAdmissionIsAtomicAndReturnsCanonicalSource(t *testing.T) {
	p := testPool(t, 0, WithDialer(&newFakeDialer{dials: make(map[string]int)}))
	const goroutines = 32
	results := make(chan *Source, goroutines)
	errs := make(chan error, goroutines)
	var wg sync.WaitGroup
	for i := 0; i < goroutines; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			src, err := p.join("a", "https://a.example")
			results <- src
			errs <- err
		}()
	}
	wg.Wait()
	close(results)
	close(errs)

	for err := range errs {
		if err != nil {
			t.Fatalf("Join: %v", err)
		}
	}
	var canonical *Source
	for src := range results {
		if canonical == nil {
			canonical = src
		}
		if src != canonical {
			t.Fatal("concurrent Join returned a non-canonical source")
		}
	}
	if p.Len() != 1 {
		t.Fatalf("expected one source, got %d", p.Len())
	}
}

func TestPoolMembersDeduplicateNormalizedEndpoints(t *testing.T) {
	p := testPool(t, 0, WithDialer(&newFakeDialer{dials: make(map[string]int)}))
	first, err := p.join("first", "HTTPS://EXAMPLE.COM/")
	if err != nil {
		t.Fatal(err)
	}
	second, err := p.join("second", "https://example.com")
	if err != nil {
		t.Fatal(err)
	}
	if first != second || p.Len() != 1 {
		t.Fatalf("expected one canonical source, got first=%p second=%p len=%d", first, second, p.Len())
	}
}

func TestPoolMembersRejectDuplicateDisplayNames(t *testing.T) {
	p := testPool(t, 0, WithDialer(&newFakeDialer{dials: make(map[string]int)}))
	if _, err := p.join("same", "https://a.example"); err != nil {
		t.Fatal(err)
	}
	if _, err := p.join("same", "https://b.example"); err == nil {
		t.Fatal("expected duplicate display name to be rejected")
	}
}

func TestPoolMembersRejectUnsupportedScheme(t *testing.T) {
	p := testPool(t, 0, WithDialer(&newFakeDialer{dials: make(map[string]int)}))
	if _, err := p.join("bad", "ftp://example.com"); err == nil {
		t.Fatal("expected unsupported scheme to be rejected")
	}
}

func TestCollectVerdictIsIndependentOfMemberOrder(t *testing.T) {
	// Adjudication must not depend on which member happens to sit first in
	// the slice: a usable answer outranks the identity sentinel in both
	// arrangements. Previously the sentinel won whenever it came first, so
	// the same fleet answered differently after a re-order.
	mismatched := rpctest.NewNode(1) // pool below expects chain 5
	defer mismatched.Close()
	mismatched.Return("eth_blockNumber", "0x10")
	honest := rpctest.NewNode(5)
	defer honest.Close()
	honest.Return("eth_blockNumber", "0x11")

	for _, tc := range []struct {
		name   string
		first  *rpctest.Node
		second *rpctest.Node
	}{
		{"sentinel first", mismatched, honest},
		{"sentinel last", honest, mismatched},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := testPool(t, 5, WithDialer(nativehttp.NewDialer()))
			defer p.Close()
			if _, err := p.join("a", tc.first.URL()); err != nil {
				t.Fatal(err)
			}
			if _, err := p.join("b", tc.second.URL()); err != nil {
				t.Fatal(err)
			}
			emissions, err := p.Collect(context.Background(), "eth_blockNumber", nil, CollectOptions{Timeout: 5 * time.Second})
			if err != nil {
				t.Fatalf("usable answer must outrank the identity sentinel: %v", err)
			}
			usable, mismatchedSentinel := 0, 0
			for _, em := range emissions {
				if em.Response.Answer.Result != nil {
					usable++
				}
				if errors.Is(em.Response.Err(), ErrChainIDMismatch) {
					mismatchedSentinel++
				}
			}
			if usable != 1 || mismatchedSentinel != 1 {
				t.Fatalf("want one usable answer and one identity sentinel, got %d/%d in %+v",
					usable, mismatchedSentinel, emissions)
			}
		})
	}
}

func TestCollectUsableAnswerOutranksFanoutTimeout(t *testing.T) {
	// A member that answered before the fan-out deadline must not be
	// discarded by the timeout verdict: the usable answer wins and the
	// laggard keeps its timeout on its own emission.
	fast := rpctest.NewNode(1)
	defer fast.Close()
	fast.Handle("eth_blockNumber", rpctest.After(30*time.Millisecond, rpctest.Value("0x11")))
	laggard := rpctest.NewNode(1)
	defer laggard.Close()
	laggard.Hang("eth_blockNumber", time.Second)

	p := testPool(t, 1, WithDialer(nativehttp.NewDialer()))
	defer p.Close()
	if _, err := p.join("fast", fast.URL()); err != nil {
		t.Fatal(err)
	}
	if _, err := p.join("laggard", laggard.URL()); err != nil {
		t.Fatal(err)
	}
	emissions, err := p.Collect(context.Background(), "eth_blockNumber", nil, CollectOptions{Timeout: 150 * time.Millisecond})
	if err != nil {
		t.Fatalf("answered member must outrank the fan-out timeout: %v", err)
	}
	usable, timedOut := 0, 0
	for _, em := range emissions {
		if em.Response.Answer.Result != nil {
			usable++
		}
		if errors.Is(em.Response.Err(), context.DeadlineExceeded) {
			timedOut++
		}
	}
	if usable != 1 || timedOut != 1 {
		t.Fatalf("want one answer and one per-source timeout, got %d/%d in %+v", usable, timedOut, emissions)
	}
}

func TestCollectClassifiesEmptyPoolAsNoEligibleSource(t *testing.T) {
	p := testPool(t, 0, WithDialer(&newFakeDialer{dials: make(map[string]int)}))
	emissions, err := p.Collect(context.Background(), "eth_blockNumber", nil, CollectOptions{})
	if !errors.Is(err, ErrNoEligibleSource) {
		t.Fatalf("expected no-eligible-source class, got %v", err)
	}
	if len(emissions) != 0 {
		t.Fatalf("expected no emissions without sources, got %+v", emissions)
	}
}

func TestCollectClassifiesDeadFleetAsAllSourcesDown(t *testing.T) {
	dialErr := errors.New("dial failed")
	d := &newFakeDialer{
		dials: make(map[string]int),
		fails: map[string]error{
			"https://a.example": dialErr,
			"https://b.example": dialErr,
		},
	}
	p := testPool(t, 0, WithDialer(d))
	for _, name := range []string{"a", "b"} {
		if _, err := p.join(name, "https://"+name+".example"); err != nil {
			t.Fatal(err)
		}
	}

	emissions, err := p.Collect(context.Background(), "eth_blockNumber", nil, CollectOptions{})
	if !errors.Is(err, ErrAllSourcesDown) {
		t.Fatalf("expected all-sources-down class, got %v", err)
	}
	if len(emissions) != 2 {
		t.Fatalf("expected per-source emissions preserved, got %+v", emissions)
	}
	for i, em := range emissions {
		if !errors.Is(em.Response.Err(), dialErr) {
			t.Fatalf("emission %d: expected original cause preserved, got %v", i, em.Response.Err())
		}
	}
}

func TestForwardPreservesCancellationDuringFinalCall(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	p := recoveryPool(t, &recoveryPeer{call: func(callCtx context.Context, _ string, _ ...any) rpc.Response {
		cancel()
		return rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeStarted, Cause: callCtx.Err()}}
	}})
	emissions, err := p.Forward(ctx, "m", nil, CollectOptions{})
	if !errors.Is(err, context.Canceled) || len(emissions) != 1 || !emissions[0].Attempted || !errors.Is(emissions[0].Response.Err(), context.Canceled) {
		t.Fatalf("final call cancellation lost: emissions=%+v err=%v", emissions, err)
	}
	if h := emissions[0].Src.Health(); h.Successes != 0 || h.Failures != 0 || h.RequestInFlight != 0 {
		t.Fatalf("canceled call changed health or leaked capacity: %+v", h)
	}
}

func TestForwardFailsOverTransportErrorsInPoolOrder(t *testing.T) {
	d := &newFakeDialer{dials: make(map[string]int), closeFirst: map[string]bool{"https://a.example": true}}
	p := testPool(t, 0, WithDialer(d))
	if _, err := p.join("a", "https://a.example"); err != nil {
		t.Fatal(err)
	}
	if _, err := p.join("b", "https://b.example"); err != nil {
		t.Fatal(err)
	}
	emissions, err := p.Forward(context.Background(), "eth_blockNumber", nil, CollectOptions{})
	if err != nil {
		t.Fatalf("Forward: %v", err)
	}
	if len(emissions) != 2 || emissions[0].Response.Err() == nil || emissions[1].Response.Err() != nil || len(emissions[1].Response.Answer.Result) == 0 {
		t.Fatalf("unexpected failover emissions: %+v", emissions)
	}
	if d.dials["https://a.example"] != 1 || d.dials["https://b.example"] != 1 {
		t.Fatalf("expected one dial per attempted source, got %+v", d.dials)
	}
}

func TestForwardStructuralAdapterFailureStopsWithoutFleetError(t *testing.T) {
	protocol := fakeRPCError{code: -32000}
	var calls, fallbackCalls atomic.Int32
	peer := &recoveryPeer{call: func(context.Context, string, ...any) rpc.Response {
		calls.Add(1)
		return rpc.Response{
			Exchange: rpc.Exchange{Progress: rpc.ExchangeCompleted, HTTPStatus: 200},
			Answer:   rpc.Answer{Kind: rpc.AnswerProtocolError, Result: json.RawMessage(`"unexpected"`), RPCError: &rpc.RPCError{Code: -32000}, Cause: protocol},
		}
	}}
	fallback := &recoveryPeer{call: func(context.Context, string, ...any) rpc.Response {
		fallbackCalls.Add(1)
		return recoveredAnswer()
	}}
	p, err := NewWithMembers(1, []Member{
		{Name: "broken", URL: "https://broken.example", Dialer: &contractDialer{transport: peer}},
		{Name: "fallback", URL: "https://fallback.example", Dialer: &contractDialer{transport: fallback}},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Close)
	emissions, err := p.Forward(context.Background(), "m", nil, CollectOptions{})
	if !errors.Is(err, rpc.ErrInvalidOutcome) || !errors.Is(err, rpc.ErrInvalidResponseState) || !errors.Is(err, protocol) || errors.Is(err, ErrAllSourcesDown) {
		t.Fatalf("structural failure error chain = %v", err)
	}
	if calls.Load() != 1 || fallbackCalls.Load() != 0 || len(emissions) != 1 || !emissions[0].Attempted {
		t.Fatalf("structural failure retried or lost emission: calls=%d fallback=%d emissions=%+v", calls.Load(), fallbackCalls.Load(), emissions)
	}
	if health := emissions[0].Src.Health(); health.Successes != 0 || health.Failures != 0 {
		t.Fatalf("adapter integrity fault changed source health: %+v", health)
	}
}

func TestForwardInvalidResponseStateStopsWithoutFallback(t *testing.T) {
	protocol := fakeRPCError{code: -32000}
	cases := []struct {
		name         string
		cause        error
		wantProtocol bool
	}{
		{name: "standalone", cause: rpc.ErrInvalidResponseState},
		{name: "mixed-protocol", cause: errors.Join(rpc.ErrInvalidResponseState, protocol), wantProtocol: true},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			var sourceCalls, fallbackCalls atomic.Int32
			broken := &recoveryPeer{call: func(context.Context, string, ...any) rpc.Response {
				sourceCalls.Add(1)
				return rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeStarted, Cause: testCase.cause}}
			}}
			fallback := &recoveryPeer{call: func(context.Context, string, ...any) rpc.Response {
				fallbackCalls.Add(1)
				return recoveredAnswer()
			}}
			p, err := NewWithMembers(1, []Member{
				{Name: "broken", URL: "https://broken.example", Dialer: &contractDialer{transport: broken}},
				{Name: "fallback", URL: "https://fallback.example", Dialer: &contractDialer{transport: fallback}},
			})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(p.Close)
			emissions, err := p.Forward(context.Background(), "m", nil, CollectOptions{})
			if !errors.Is(err, rpc.ErrInvalidResponseState) || testCase.wantProtocol && !errors.Is(err, protocol) || errors.Is(err, ErrAllSourcesDown) {
				t.Fatalf("forwarded structural error chain = %v", err)
			}
			if sourceCalls.Load() != 1 || fallbackCalls.Load() != 0 || len(emissions) != 1 || !emissions[0].Attempted {
				t.Fatalf("invalid response state retried or lost emission: first=%d fallback=%d emissions=%+v", sourceCalls.Load(), fallbackCalls.Load(), emissions)
			}
			if health := emissions[0].Src.Health(); health.Successes != 0 || health.Failures != 0 || health.RequestInFlight != 0 {
				t.Fatalf("internal response state changed provider health: %+v", health)
			}
		})
	}
}

func TestForwardValidProtocolErrorKeepsForwardedSemantics(t *testing.T) {
	protocol := fakeRPCError{code: -32000}
	var calls atomic.Int32
	peer := &recoveryPeer{call: func(context.Context, string, ...any) rpc.Response {
		calls.Add(1)
		return rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeCompleted}, Answer: rpc.Answer{Kind: rpc.AnswerProtocolError, RPCError: &rpc.RPCError{Code: -32000}, Cause: protocol}}
	}}
	p := recoveryPool(t, peer)
	emissions, err := p.Forward(context.Background(), "m", nil, CollectOptions{})
	if err != nil || len(emissions) != 1 || calls.Load() != 1 || !errors.Is(emissions[0].Response.Err(), protocol) {
		t.Fatalf("protocol answer semantics changed: emissions=%+v err=%v calls=%d", emissions, err, calls.Load())
	}
}

func TestServerErrorsHaveDedicatedHealthBucket(t *testing.T) {
	d := &newFakeDialer{dials: make(map[string]int)}
	p := testPool(t, 0, WithDialer(d))
	src, err := p.join("a", "https://a.example")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.Collect(context.Background(), "eth_serverFailure", nil, CollectOptions{}); err != nil {
		t.Fatalf("expected protocol response to be returned: %v", err)
	}
	health := src.Health()
	if health.Failures != 1 || health.ProtocolServerErrors != 1 || health.Successes != 0 {
		t.Fatalf("unexpected server-error health: %+v", health)
	}
}

func TestForwardGatedKeepsDeadlineCause(t *testing.T) {
	// The pacing gate's wait is bounded by the fan-out deadline. When the
	// source's in-flight slots are saturated, a caller whose parent context
	// is still alive must see a gate error carrying BOTH the sentinel (a
	// local scheduling gate, not a transport failure) and the deadline
	// cause — neither may be replaced by the other.
	node := rpctest.NewNode(1)
	defer node.Close()
	node.Hang("eth_blockNumber", 2*time.Second)

	p := testPool(t, 1, WithDialer(nativehttp.NewDialer()))
	defer p.Close()
	if _, err := p.join("a", node.URL()); err != nil {
		t.Fatal(err)
	}

	// Saturate both in-flight slots with hung calls; each holds its pacing
	// slot until the hang ends. Count only the hung method: the node also
	// sees the first-use eth_chainId exchange.
	hung := func() int {
		n := 0
		for _, c := range node.Calls() {
			if c.Method == "eth_blockNumber" {
				n++
			}
		}
		return n
	}
	for i := 0; i < maxSourceInFlight; i++ {
		go func() {
			// Only slot occupancy matters here; pool teardown may cancel these calls.
			_, _ = p.Collect(context.Background(), "eth_blockNumber", nil, CollectOptions{Timeout: 10 * time.Second})
		}()
	}
	deadline := time.Now().Add(5 * time.Second)
	for hung() < maxSourceInFlight {
		if time.Now().After(deadline) {
			t.Fatal("saturating calls never reached the node")
		}
		time.Sleep(time.Millisecond)
	}

	emissions, err := p.Forward(context.Background(), "eth_blockNumber", nil, CollectOptions{Timeout: 250 * time.Millisecond})
	if !errors.Is(err, ErrSourceGated) {
		t.Fatalf("err = %v, want ErrSourceGated", err)
	}
	if len(emissions) != 1 || !errors.Is(emissions[0].Response.Err(), ErrSourceGated) {
		t.Fatalf("emission err = %v, want ErrSourceGated", emissions[0].Response.Err())
	}
	if !errors.Is(emissions[0].Response.Err(), context.DeadlineExceeded) {
		t.Fatalf("gated emission dropped the deadline cause: %v", emissions[0].Response.Err())
	}
}
