package subscription

import (
	"context"
	"encoding/json"
	"errors"
	"math/big"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/codermaybe/ethguard/ethapi"
	"github.com/codermaybe/ethguard/internal/sources/transport"
	"github.com/codermaybe/ethguard/rpc"
	"github.com/ethereum/go-ethereum/core/types"
)

type headResourceFixture struct {
	t              *testing.T
	mu             sync.Mutex
	specs          []RoundSpec
	residentBytes  uint64
	maxRound       uint64
	residentError  error
	controlBytes   uint64
	residents      atomic.Int32
	released       atomic.Int32
	active         atomic.Int32
	processing     atomic.Int32
	processed      atomic.Int32
	dataAdmissions atomic.Int32
	subscriptions  atomic.Int32
	await          func(*headRoundFixture) error
}

type headPreparedFixture struct {
	owner *headResourceFixture
	spec  RoundSpec
	bytes uint64
}

type headRoundFixture struct {
	prepared              *headPreparedFixture
	life, parent, request context.Context
	admitted              bool
	once                  sync.Once
}

func (r *headResourceFixture) Prepare(spec RoundSpec) (PreparedRound, error) {
	r.mu.Lock()
	r.specs = append(r.specs, spec)
	r.mu.Unlock()
	amount := spec.WorkingBytes + 1024
	if spec.Kind == RoundControl {
		amount = 16384
	}
	return &headPreparedFixture{r, spec, amount}, nil
}
func (r *headResourceFixture) PrepareInput(context.Context, context.Context, any) (func(), error) {
	return func() {}, nil
}
func (r *headResourceFixture) AcquireResident(_ context.Context, bytes, maxRound uint64) (func(), error) {
	if r.residentError != nil {
		return nil, r.residentError
	}
	r.residentBytes, r.maxRound = bytes, maxRound
	r.residents.Add(1)
	return sync.OnceFunc(func() { r.residents.Add(-1); r.released.Add(1) }), nil
}
func (p *headPreparedFixture) Bytes() uint64 { return p.bytes }
func (p *headPreparedFixture) ControlBytes() uint64 {
	if p.owner.controlBytes != 0 {
		return p.owner.controlBytes
	}
	return p.bytes + 256
}
func (p *headPreparedFixture) BeginEntry(life, parent, request context.Context) (Round, error) {
	return &headRoundFixture{prepared: p, life: life, parent: parent, request: request}, nil
}
func (r *headRoundFixture) AwaitAdmission() error {
	if r.prepared.spec.Kind == RoundHead {
		r.prepared.owner.dataAdmissions.Add(1)
	}
	if r.prepared.owner.await != nil {
		if err := r.prepared.owner.await(r); err != nil {
			return err
		}
	}
	r.admitted = true
	r.prepared.owner.active.Add(1)
	return nil
}
func (r *headRoundFixture) AcquireProcessing(context.Context) (func(), error) {
	if !r.admitted {
		r.prepared.owner.t.Error("processing without the round's bytes")
	}
	r.prepared.owner.processed.Add(1)
	r.prepared.owner.processing.Add(1)
	return sync.OnceFunc(func() { r.prepared.owner.processing.Add(-1) }), nil
}
func (r *headRoundFixture) Call(ctx context.Context, source Source, method string, args ...any) rpc.Response {
	if !r.admitted || r.prepared.owner.processing.Load() != 0 {
		r.prepared.owner.t.Error("network held processing or lacked admitted work")
	}
	unary, ok := source.(subscriptionUnarySource)
	if !ok {
		return rpc.Response{Exchange: rpc.Exchange{Cause: ErrUnknownSource}}
	}
	raw, err := unary.CallContext(ctx, method, args...)
	if err != nil {
		return rpc.Response{Exchange: rpc.Exchange{Cause: err}}
	}
	return rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeCompleted}, Answer: rpc.Answer{Kind: rpc.AnswerResult, Result: raw}}
}
func (r *headRoundFixture) Subscribe(ctx context.Context, source Source, policy transport.NotificationPolicy, kind string, args ...any) (transport.Subscription, error) {
	if !r.admitted {
		r.prepared.owner.t.Error("subscription setup preceded admission")
	}
	r.prepared.owner.subscriptions.Add(1)
	return source.SubscribeBounded(ctx, policy, kind, args...)
}
func (r *headRoundFixture) Release() {
	r.once.Do(func() {
		if r.admitted {
			r.prepared.owner.active.Add(-1)
		}
	})
}

func TestHeadControlledConstructionRollsBackBeforeProducers(t *testing.T) {
	for _, rejectResident := range []bool{false, true} {
		source, _ := newHeadSource("a")
		policy := testHeadPolicy()
		policy.MemoryBytes = policy.WireBytes
		resources := &headResourceFixture{t: t, controlBytes: policy.MemoryBytes - 100}
		if rejectResident {
			resources.residentError = rpc.ErrMemoryBudget
		}
		s, err := startNewHeadSubscriptionWithResources(t.Context(), t.Context(), []Source{source}, policy, rpc.CorroborationForwarded, resources)
		if err == nil || s != nil || resources.subscriptions.Load() != 0 || resources.active.Load() != 0 || resources.residents.Load() != 0 {
			t.Fatalf("incomplete resident setup started producers: stream=%v err=%v", s, err)
		}
		if !rejectResident && resources.released.Load() != 1 {
			t.Fatal("partial constructor retained its global resident")
		}
	}
}

func TestHeadControlledFIFOOutlivesProducerAndUsesSharedWork(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		source, feed := newHeadSource("a")
		resources := &headResourceFixture{t: t}
		policy := testHeadPolicy()
		s, err := startNewHeadSubscriptionWithResources(t.Context(), t.Context(), []Source{source}, policy, rpc.CorroborationForwarded, resources)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = s.Close() }()
		feed.events <- transport.Notification{Result: testHeader(&types.Header{Number: big.NewInt(100), Difficulty: big.NewInt(1)})}
		synctest.Wait()
		close(feed.events)
		close(feed.errs)
		synctest.Wait()
		<-s.done
		if resources.released.Load() != 0 || resources.residents.Load() != 1 || s.budget.Used() == 0 || s.work != nil || s.control != nil {
			t.Fatal("producer exit lost queued ownership or retained runtime plans")
		}
		if resources.maxRound != policy.MaxMessageBytes*subscriptionWorkMultiplier+subscriptionWorkFixedBytes+1024 || resources.residentBytes != policy.MemoryBytes || resources.processed.Load() != 1 || resources.active.Load() != 0 || resources.processing.Load() != 0 {
			t.Fatal("Head decode did not retain its complete workspace in shared A/D")
		}
		event, err := s.Next(t.Context())
		if err != nil || len(event.Path.Appended) != 1 || event.Path.Appended[0].Header == nil {
			t.Fatalf("retired FIFO could not complete typed transfer: %+v / %v", event, err)
		}
		_ = s.Close()
		if resources.released.Load() != 1 || s.budget.Used() != 0 {
			t.Fatal("fully drained resident was not returned exactly once")
		}
	})
}

func TestHeadControlledTypedProjectionNeverCrossesZeroOwnership(t *testing.T) {
	budget := NewMemoryBudget(1 << 20)
	var drained atomic.Bool
	budget.onDrained = func() { drained.Store(true) }
	header := &ethapi.Header{}
	lease, err := NewPayloadArena(budget).Store(header, 1024)
	if err != nil {
		t.Fatal(err)
	}
	original := lease.state.release
	lease.state.release = func() {
		original()
		if budget.Used() == 0 || drained.Load() {
			t.Error("queue refunded the last source byte before typed projection")
		}
	}
	queue := NewEventQueue(budget)
	queue.projectionBytes = headProjectionBytes
	if err := queue.Push(Event{Delta: &PathDelta{NewVersion: 1, Appended: []DeliveredHeader{{Header: lease}}}}); err != nil {
		t.Fatal(err)
	}
	// The committed FIFO now occupies every allowed resident byte. Delivery
	// must use its prepaid projection shell rather than reserve the event again.
	budget.limit = budget.Used()
	budget.retire()
	s := &HeadSubscription{budget: budget, queue: queue}
	event, err := s.Next(t.Context())
	if err != nil || len(event.Path.Appended) != 1 || event.Path.Appended[0].Header != header || !drained.Load() || budget.Used() != 0 {
		t.Fatalf("typed ownership did not finish at delivery: %+v / %v used=%d", event, err, budget.Used())
	}
}

func TestHeadControlledCloseRetainsTransferredAuditOwner(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		source, feed := newHeadSource("a")
		resources := &headResourceFixture{t: t}
		s, err := startNewHeadSubscriptionWithResources(t.Context(), t.Context(), []Source{source}, testHeadPolicy(), rpc.CorroborationForwarded, resources)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = s.Close() }()
		feed.events <- transport.Notification{Result: testHeader(&types.Header{Number: big.NewInt(100), Difficulty: big.NewInt(1)})}
		synctest.Wait()
		_, release, err := s.NextWithBudget(t.Context(), NewMemoryBudget(1))
		var transfer *TransferError
		if release == nil || !errors.As(err, &transfer) || transfer.Audit.First == 0 {
			t.Fatalf("fixture failed to transfer source-owned audit: %v", err)
		}
		_ = s.Close()
		if resources.released.Load() != 0 || s.budget.Used() == 0 {
			t.Fatal("Close returned the resident behind an external audit release")
		}
		release()
		release()
		if resources.released.Load() != 1 || s.budget.Used() != 0 {
			t.Fatal("last transferred audit did not retire the resident exactly once")
		}
	})
}

func TestHeadControlledRequestTimeoutCanRecoverAndCommittedResourceCannotChange(t *testing.T) {
	for _, resourceFailure := range []bool{false, true} {
		synctest.Test(t, func(t *testing.T) {
			source, feed := newHeadSource("a")
			n100 := &types.Header{Number: big.NewInt(100), Difficulty: big.NewInt(1)}
			n101 := &types.Header{Number: big.NewInt(101), Difficulty: big.NewInt(1), ParentHash: n100.Hash()}
			n102 := &types.Header{Number: big.NewInt(102), Difficulty: big.NewInt(1), ParentHash: n101.Hash()}
			lookup := &headLookupSource{source, func(context.Context, string, ...any) (json.RawMessage, error) { return testHeader(n101), nil }}
			resources := &headResourceFixture{t: t}
			resources.await = func(round *headRoundFixture) error {
				if round.prepared.spec.Kind != RoundHead || resources.dataAdmissions.Load() != 3 {
					return nil
				}
				if resourceFailure {
					time.Sleep(49 * time.Millisecond)
					committed := &AdmissionFailure{Reason: AdmissionResource, Cause: rpc.ErrMemoryBudget}
					time.Sleep(time.Millisecond)
					return committed
				}
				<-round.request.Done()
				return &AdmissionFailure{Reason: AdmissionRequest, Cause: round.request.Err()}
			}
			policy := testHeadPolicy()
			policy.RequestTimeout, policy.RecoveryTimeout, policy.RetryDelay = 50*time.Millisecond, time.Second, 10*time.Millisecond
			s, err := startNewHeadSubscriptionWithResources(t.Context(), t.Context(), []Source{lookup}, policy, rpc.CorroborationForwarded, resources)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = s.Close() }()
			feed.events <- transport.Notification{Result: testHeader(n100)}
			if _, err := s.Next(t.Context()); err != nil {
				t.Fatal(err)
			}
			feed.events <- transport.Notification{Result: testHeader(n102)}
			ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
			defer cancel()
			event, err := s.Next(ctx)
			if resourceFailure {
				var failure *AdmissionFailure
				if !errors.As(err, &failure) || failure.Reason != AdmissionResource || !errors.Is(err, rpc.ErrMemoryBudget) || errors.Is(err, context.DeadlineExceeded) {
					t.Fatalf("later request timeout changed committed queue cause: %v", err)
				}
			} else if err != nil || len(event.Path.Appended) != 2 || resources.dataAdmissions.Load() < 4 {
				t.Fatalf("single request timeout stopped recovery: %+v / %v", event, err)
			}
		})
	}
}

func TestHeadControlledLifecycleCancelWhileWaitingIsNormalClose(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		source, _ := newHeadSource("a")
		resources := &headResourceFixture{t: t}
		waiting := make(chan struct{})
		resources.await = func(round *headRoundFixture) error {
			close(waiting)
			<-round.life.Done()
			return &AdmissionFailure{Reason: AdmissionLifecycle, Cause: round.life.Err()}
		}
		owner, cancel := context.WithCancel(t.Context())
		s, err := startNewHeadSubscriptionWithResources(owner, t.Context(), []Source{source}, testHeadPolicy(), rpc.CorroborationForwarded, resources)
		if err != nil {
			t.Fatal(err)
		}
		<-waiting
		cancel()
		_ = s.Close()
		if s.TerminalError() != nil || resources.released.Load() != 1 || resources.subscriptions.Load() != 0 || resources.active.Load() != 0 {
			t.Fatalf("lifecycle admission cancellation became a producer failure: %v", s.TerminalError())
		}
	})
}

func TestHeadControlledProjectionReserveFailsBeforeCommit(t *testing.T) {
	event := Event{Delta: &PathDelta{NewVersion: 1, Appended: []DeliveredHeader{{}}}}
	base := eventQueueBytes(event) + deltaBytes(event.Delta)
	projection := headProjectionBytes(event)
	budget := NewMemoryBudget(base + projection - 1)
	queue := NewEventQueue(budget)
	queue.projectionBytes = headProjectionBytes
	committed := false
	if err := queue.Publish(event, func(*Event) error { committed = true; return nil }); !errors.Is(err, ErrMemoryBudget) || committed || budget.Used() != 0 || queue.first != nil {
		t.Fatalf("projection allocation crossed the publication cut: committed=%v err=%v used=%d", committed, err, budget.Used())
	}
}

func TestHeadControlledProjectionFailureReturnsAllOwnership(t *testing.T) {
	budget := NewMemoryBudget(1 << 20)
	var drained atomic.Bool
	budget.onDrained = func() { drained.Store(true) }
	lease, err := NewPayloadArena(budget).Store("wrong header type", 1024)
	if err != nil {
		t.Fatal(err)
	}
	queue := NewEventQueue(budget)
	queue.projectionBytes = headProjectionBytes
	if err := queue.Push(Event{Delta: &PathDelta{NewVersion: 1, Appended: []DeliveredHeader{{Header: lease}}}}); err != nil {
		t.Fatal(err)
	}
	budget.retire()
	destination := NewMemoryBudget(1 << 20)
	s := &HeadSubscription{budget: budget, queue: queue}
	_, release, err := s.NextWithBudget(t.Context(), destination)
	if err == nil || release != nil || !drained.Load() || budget.Used() != 0 || destination.Used() != 0 {
		t.Fatalf("failed typed projection leaked source or destination: %v %d/%d", err, budget.Used(), destination.Used())
	}
}
