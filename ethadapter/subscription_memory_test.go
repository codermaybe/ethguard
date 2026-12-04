package ethadapter

import (
	"context"
	"errors"
	"math"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/codermaybe/ethguard"
	"github.com/codermaybe/ethguard/ethapi"
	"github.com/codermaybe/ethguard/internal/client/adapterbridge"
	"github.com/codermaybe/ethguard/internal/subscription/bridge"
	"github.com/codermaybe/ethguard/rpc"
	ethereum "github.com/ethereum/go-ethereum"
	"github.com/ethereum/go-ethereum/common"
)

func TestSubscriptionMemoryActualShapeAndReceiptSnapshot(t *testing.T) {
	limits := shapeTestLimits()
	empty, err := measureMemoryInput(limits, ethereum.FilterQuery{})
	if err != nil || empty.Bytes == 0 || empty.Items == 0 || empty.Bytes >= uint64(limits.MaxBytes) {
		t.Fatalf("empty filter shape=%+v %v", empty, err)
	}
	larger := limits
	larger.MaxBytes *= 2
	larger.MaxItems *= 2
	if shape, err := measureMemoryInput(larger, ethereum.FilterQuery{}); err != nil || shape != empty {
		t.Fatalf("actual shape depended on maximum: %+v %v", shape, err)
	}
	query := &ethereum.TransactionReceiptsQuery{TransactionHashes: []common.Hash{{1}, {2}}}
	hashes := []ethapi.Hash{ethapi.Hash(query.TransactionHashes[0].Hex()), ethapi.Hash(query.TransactionHashes[1].Hex())}
	assertInputShapeCovers(t, query, &ethapi.TransactionReceiptsQuery{TransactionHashes: &hashes})
	shape, err := measureMemoryInput(limits, query)
	if err != nil {
		t.Fatal(err)
	}
	for _, dimension := range []string{"bytes", "items"} {
		l := limits
		l.MaxBytes, l.MaxItems = int64(shape.Bytes), shape.Items
		if _, err := measureMemoryInput(l, query); err != nil {
			t.Fatal(err)
		}
		if dimension == "bytes" {
			l.MaxBytes--
		} else {
			l.MaxItems--
		}
		if _, err := measureMemoryInput(l, query); !errors.Is(err, rpc.ErrMemoryBudget) {
			t.Fatalf("%s exact-1=%v", dimension, err)
		}
	}
	if shape, err := measureMemoryInput(limits); err != nil || shape != (adapterbridge.InputShape{}) {
		t.Fatalf("head shape=%+v %v", shape, err)
	}
}

func TestSubscriptionMemoryConversionOverflowAndOrdinaryCapacity(t *testing.T) {
	for _, controlled := range []bool{false, true} {
		multiplier, fixed := uint64(8), uint64(4096)
		if controlled {
			multiplier, fixed = 16, 64<<10
		}
		max := (uint64(math.MaxUint64) - fixed) / multiplier
		if n, err := subscriptionConversionBytes(max, controlled); err != nil || n < max {
			t.Fatalf("largest accepted conversion=%d %v", n, err)
		}
		if _, err := subscriptionConversionBytes(max+1, controlled); !errors.Is(err, ethguard.ErrHeadMemoryBudget) {
			t.Fatalf("overflow=%v", err)
		}
		var memory bridgeMemory
		stream := ordinarySubscriptionStream{memory: &memory}
		n, err := subscriptionConversionBytes(1024, controlled)
		if err != nil {
			t.Fatal(err)
		}
		hold, err := memory.Reserve(bridgeMemoryLimit - n)
		if err != nil {
			t.Fatal(err)
		}
		token, err := stream.Reserve(n)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := stream.Reserve(1); !errors.Is(err, ethguard.ErrHeadMemoryBudget) {
			t.Fatal("exact local capacity allowed one more byte")
		}
		token.Release()
		hold()
		if memory.used != 0 {
			t.Fatal("conversion reservations leaked")
		}
	}
}

// This recorder checks the adapter's use of capabilities; the exact/ABA/D
// implementation itself is tested at the shared runtime boundary.
type subscriptionRecordingStream struct {
	mu         sync.Mutex
	used       uint64
	limit      uint64
	live, peak int
	processing atomic.Int32
}

func (s *subscriptionRecordingStream) FixedBytes() uint64 { return 64 << 10 }
func (s *subscriptionRecordingStream) Release()           {}
func (s *subscriptionRecordingStream) Reserve(n uint64) (adapterbridge.LocalReservation, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	limit := s.limit
	if limit == 0 {
		limit = bridgeMemoryLimit
	}
	if n > limit-s.used || s.live == 8 {
		return nil, ethguard.ErrHeadMemoryBudget
	}
	s.used += n
	s.live++
	s.peak = max(s.peak, s.live)
	return &subscriptionRecordingToken{stream: s, bytes: n}, nil
}
func (s *subscriptionRecordingStream) snapshot() (uint64, int, int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.used, s.live, s.peak
}

type subscriptionRecordingToken struct {
	stream   *subscriptionRecordingStream
	bytes    uint64
	once     sync.Once
	released atomic.Bool
}

func (r *subscriptionRecordingToken) Process(_ context.Context, fn func() error) error {
	if r.released.Load() {
		return rpc.ErrInvalidRequest
	}
	r.stream.processing.Add(1)
	defer r.stream.processing.Add(-1)
	return fn()
}
func (r *subscriptionRecordingToken) Release() {
	r.once.Do(func() {
		r.released.Store(true)
		r.stream.mu.Lock()
		defer r.stream.mu.Unlock()
		r.stream.used -= r.bytes
		r.stream.live--
	})
}

func TestSubscriptionMemoryIncomingCannotReplaceItsToken(t *testing.T) {
	stream := &subscriptionRecordingStream{}
	admission := &incomingAdmission{stream: stream}
	controlled := controlledIncomingAdmission{admission}
	if _, ok := any(admission).(interface {
		Process(context.Context, func() error) error
	}); ok {
		t.Fatal("ordinary admission exposes controlled projection processing")
	}
	if err := controlled.Process(t.Context(), func() error { t.Fatal("processed without reservation"); return nil }); err == nil {
		t.Fatal("missing token accepted")
	}
	release, err := admission.Reserve(1024)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := admission.Reserve(1); err == nil || !admission.rejected {
		t.Fatal("second incoming reservation replaced first token")
	}
	if err := controlled.Process(t.Context(), func() error {
		if stream.processing.Load() != 1 {
			t.Fatal("projection lacked D")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	release()
	if used, live, _ := stream.snapshot(); used != 0 || live != 0 {
		t.Fatalf("incoming leaked %d/%d", used, live)
	}
}

func TestSubscriptionMemoryControlledPipelineJoinsConversionAndAudit(t *testing.T) {
	for _, stage := range []string{"conversion", "event", "terminal"} {
		t.Run(stage, func(t *testing.T) {
			stream := &subscriptionRecordingStream{}
			fixed, err := stream.Reserve(stream.FixedBytes())
			if err != nil {
				t.Fatal(err)
			}
			s := newChannelSubscription[int]()
			_, s.delivery = bridge.WithSetup(t.Context(), s)
			native := newIndependentBridgeNative()
			native.unblockClose()
			entered, gate, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
			release := sync.OnceFunc(func() { close(gate) })
			t.Cleanup(release)
			block := func() { close(entered); <-gate }
			client := &Client{audit: func(_ context.Context, e AuditEvent) {
				if stream.processing.Load() != 0 {
					t.Error("user observer ran while D was held")
				}
				if e.Subscription.Phase == stage {
					block()
				}
			}}
			flow := &subscriptionFlow[int, int]{client: client, sub: s, native: native, basis: native.Basis(), stream: stream, fixed: fixed, controlled: true, observationCtx: t.Context(), setupCtx: t.Context(), method: "test", started: time.Now(), channel: make(chan int, 1), convert: func(value int) ([]int, ConversionReport, error) {
				if stream.processing.Load() != 1 {
					t.Error("To ran without its D")
				}
				if stage == "conversion" {
					block()
				}
				return []int{value}, ConversionReport{}, nil
			}, audit: func(int) *SubscriptionAudit { return &SubscriptionAudit{} }}
			flow.setupObserved = client.prepareSubscriptionObservation("test", &SubscriptionAudit{Phase: "setup"}, ConversionReport{}, nil, nil)
			go func() { flow.runControlled(adapterbridge.SubscriptionOutcome{Committed: true}); close(done) }()
			independentBridgeWait(t, native.nextEntered)
			native.events <- 1
			if stage == "terminal" {
				independentBridgeWait(t, native.nextEntered)
				s.Stop()
			}
			independentBridgeWait(t, entered)
			s.Stop()
			used, live, _ := stream.snapshot()
			if used < stream.FixedBytes() || live < 1 {
				t.Fatalf("blocked %s lost fixed reservation", stage)
			}
			if stage != "terminal" && live < 3 {
				t.Fatalf("blocked %s lost native/converted ownership: %d", stage, live)
			}
			select {
			case <-done:
				t.Fatal("coordinator exited before blocked processing/observer")
			default:
			}
			select {
			case <-s.Done():
				t.Fatal("Complete preceded owner refund")
			default:
			}
			release()
			independentBridgeWait(t, done)
			if used, live, _ := stream.snapshot(); used != 0 || live != 0 {
				t.Fatalf("settled pipeline retained %d/%d", used, live)
			}
			if native.leases.Load() != 0 {
				t.Fatal("source lease retained")
			}
			s.Complete()
			independentBridgeWait(t, s.Done())
		})
	}
}

func TestSubscriptionMemorySlowSenderAndFIFOKeepSixLiveRoles(t *testing.T) {
	stream := &subscriptionRecordingStream{}
	fixed, err := stream.Reserve(stream.FixedBytes())
	if err != nil {
		t.Fatal(err)
	}
	s := newChannelSubscription[int]()
	_, s.delivery = bridge.WithSetup(t.Context(), s)
	native := newIndependentBridgeNative()
	native.unblockClose()
	entered, gate, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
	release := sync.OnceFunc(func() { close(gate) })
	t.Cleanup(release)
	flow := &subscriptionFlow[int, int]{client: &Client{}, sub: s, native: native, basis: native.Basis(), stream: stream, fixed: fixed, controlled: true, channel: make(chan int), convert: func(value int) ([]int, ConversionReport, error) {
		if value == 4 {
			close(entered)
			<-gate
		}
		return []int{value}, ConversionReport{}, nil
	}, audit: func(int) *SubscriptionAudit { return &SubscriptionAudit{} }}
	go func() { flow.runControlled(adapterbridge.SubscriptionOutcome{Committed: true}); close(done) }()
	independentBridgeWait(t, native.nextEntered)
	native.events <- 1
	independentBridgeWait(t, native.nextEntered)
	independentBridgeEventually(t, func() bool { return len(s.queue) == 0 })
	for value := 2; value <= 3; value++ {
		native.events <- value
		independentBridgeWait(t, native.nextEntered)
	}
	if len(s.queue) != 2 {
		t.Fatal("FIFO is not holding its two converted events")
	}
	native.events <- 4
	independentBridgeWait(t, entered)
	amount, err := subscriptionConversionBytes(1024, true)
	if err != nil {
		t.Fatal(err)
	}
	used, live, peak := stream.snapshot()
	if live != 6 || peak != 6 || used != stream.FixedBytes()+1024+4*amount {
		t.Fatalf("six physical roles missing: used=%d live=%d peak=%d", used, live, peak)
	}
	s.Stop()
	release()
	independentBridgeWait(t, done)
	if used, live, _ := stream.snapshot(); used != 0 || live != 0 {
		t.Fatalf("stop retained sender/FIFO/converter: %d/%d", used, live)
	}
	s.Complete()
}

func TestSubscriptionMemoryConversionRefusalUsesIncomingProcessing(t *testing.T) {
	amount, err := subscriptionConversionBytes(1024, true)
	if err != nil {
		t.Fatal(err)
	}
	stream := &subscriptionRecordingStream{limit: (64 << 10) + 1024 + amount - 1}
	fixed, err := stream.Reserve(stream.FixedBytes())
	if err != nil {
		t.Fatal(err)
	}
	s := newChannelSubscription[int]()
	_, s.delivery = bridge.WithSetup(t.Context(), s)
	native := newIndependentBridgeNative()
	native.unblockClose()
	var events atomic.Int32
	client := &Client{audit: func(_ context.Context, e AuditEvent) {
		if e.Subscription.Phase == "event" {
			events.Add(1)
			if stream.processing.Load() != 0 || !errors.Is(e.AdapterErr, ethguard.ErrHeadMemoryBudget) {
				t.Errorf("refusal observation=%+v", e)
			}
			if _, live, _ := stream.snapshot(); live != 2 {
				t.Errorf("refusal lost incoming/fixed: %d", live)
			}
		}
	}}
	flow := &subscriptionFlow[int, int]{client: client, sub: s, native: native, basis: native.Basis(), stream: stream, fixed: fixed, controlled: true, observationCtx: t.Context(), setupCtx: t.Context(), channel: make(chan int), convert: func(int) ([]int, ConversionReport, error) {
		t.Error("To ran before converted reservation")
		return nil, ConversionReport{}, nil
	}, audit: func(int) *SubscriptionAudit {
		if stream.processing.Load() != 1 {
			t.Error("refusal preparation lacked incoming D")
		}
		return &SubscriptionAudit{}
	}}
	flow.setupObserved = client.prepareSubscriptionObservation("test", &SubscriptionAudit{Phase: "setup"}, ConversionReport{}, nil, nil)
	done := make(chan struct{})
	go func() { flow.runControlled(adapterbridge.SubscriptionOutcome{Committed: true}); close(done) }()
	independentBridgeWait(t, native.nextEntered)
	native.events <- 1
	independentBridgeWait(t, done)
	if events.Load() != 1 {
		t.Fatal("refusal event not observed")
	}
	if used, live, _ := stream.snapshot(); used != 0 || live != 0 {
		t.Fatalf("refusal leaked %d/%d", used, live)
	}
	if got := <-s.Err(); !errors.Is(got, ethguard.ErrHeadMemoryBudget) {
		t.Fatalf("refusal terminal=%v", got)
	}
	s.Complete()
}
