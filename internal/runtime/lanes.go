package runtime

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"

	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/internal/rpccall/read"
	"github.com/codermaybe/ethguard/internal/sources/pool"
	"github.com/codermaybe/ethguard/rpc"
)

// Lane classifies concurrent runtime work into isolated concurrency pools.
type Lane uint8

const (
	LaneLight Lane = iota
	LaneHeavy
	LaneSync
	LaneReceiptPoll
	LaneSubFetch
)

const (
	defaultLightSlots       = 64
	defaultHeavySlots       = 8
	defaultSyncSlots        = 32
	defaultReceiptPollSlots = 8
	defaultSubFetchSlots    = 4
	defaultMaxSubscriptions = 16

	// MaxRequestBytes bounds frozen read parameters and raw signed transactions.
	MaxRequestBytes = 2 << 20
)

// Limiter enforces static per-lane concurrency caps, bounded waiter queues,
// and subscription admission limits.
type Limiter struct {
	limitBytes uint64

	lightSem       chan struct{}
	heavySem       chan struct{}
	syncSem        chan struct{}
	receiptPollSem chan struct{}
	subFetchSem    chan struct{}
	subSem         chan struct{}

	lightWaiters       atomic.Int32
	heavyWaiters       atomic.Int32
	syncWaiters        atomic.Int32
	receiptPollWaiters atomic.Int32
	subFetchWaiters    atomic.Int32

	inFlightLight    atomic.Int32
	inFlightHeavy    atomic.Int32
	waitingCalls     atomic.Int32
	activeSyncWrites atomic.Int32
	activeSubs       atomic.Int32
	rejectedCalls    atomic.Uint64

	closed    atomic.Bool
	closeOnce sync.Once
	closedCh  chan struct{}
}

// NewLimiter creates a Limiter with conservative defaults, optionally scaled
// down when maxMemoryBytes is configured.
func NewLimiter(maxMemoryBytes uint64) *Limiter {
	heavySlots := defaultHeavySlots
	maxSubs := defaultMaxSubscriptions
	if maxMemoryBytes > 0 {
		heavySlots = clampSlots(maxMemoryBytes/(32<<20), 1, defaultHeavySlots)
		maxSubs = clampSlots(maxMemoryBytes/(16<<20), 1, defaultMaxSubscriptions)
	}
	return &Limiter{
		limitBytes:     maxMemoryBytes,
		lightSem:       make(chan struct{}, defaultLightSlots),
		heavySem:       make(chan struct{}, heavySlots),
		syncSem:        make(chan struct{}, defaultSyncSlots),
		receiptPollSem: make(chan struct{}, defaultReceiptPollSlots),
		subFetchSem:    make(chan struct{}, defaultSubFetchSlots),
		subSem:         make(chan struct{}, maxSubs),
		closedCh:       make(chan struct{}),
	}
}

func clampSlots(v uint64, lo, hi int) int {
	if v < uint64(lo) {
		return lo
	}
	if v > uint64(hi) {
		return hi
	}
	return int(v)
}

func (l *Limiter) laneSlot(lane Lane) (chan struct{}, *atomic.Int32) {
	switch lane {
	case LaneLight:
		return l.lightSem, &l.lightWaiters
	case LaneHeavy:
		return l.heavySem, &l.heavyWaiters
	case LaneSync:
		return l.syncSem, &l.syncWaiters
	case LaneReceiptPoll:
		return l.receiptPollSem, &l.receiptPollWaiters
	case LaneSubFetch:
		return l.subFetchSem, &l.subFetchWaiters
	default:
		return l.lightSem, &l.lightWaiters
	}
}

func (l *Limiter) onAcquire(lane Lane) {
	switch lane {
	case LaneLight:
		l.inFlightLight.Add(1)
	case LaneHeavy:
		l.inFlightHeavy.Add(1)
	case LaneSync:
		l.activeSyncWrites.Add(1)
	}
}

func (l *Limiter) onRelease(lane Lane) {
	switch lane {
	case LaneLight:
		l.inFlightLight.Add(-1)
	case LaneHeavy:
		l.inFlightHeavy.Add(-1)
	case LaneSync:
		l.activeSyncWrites.Add(-1)
	}
}

func (l *Limiter) releaser(sem chan struct{}, lane Lane) func() {
	var once sync.Once
	return func() {
		once.Do(func() {
			l.onRelease(lane)
			<-sem
		})
	}
}

// Acquire claims one slot in lane, waiting up to the bounded waiter queue.
// It returns an idempotent release function, or an error on saturation,
// context cancellation, or limiter close.
func (l *Limiter) Acquire(ctx context.Context, lane Lane) (func(), error) {
	if l.closed.Load() {
		return nil, pool.ErrClosed
	}
	if err := pool.ContextError(ctx); err != nil {
		return nil, err
	}
	sem, waiters := l.laneSlot(lane)

	select {
	case sem <- struct{}{}:
		l.onAcquire(lane)
		return l.releaser(sem, lane), nil
	default:
	}

	maxWaiters := int32(2 * cap(sem))
	if waiters.Add(1) > maxWaiters {
		waiters.Add(-1)
		l.rejectedCalls.Add(1)
		return nil, fmt.Errorf("runtime: lane saturated: %w", rpc.ErrMemoryBudget)
	}
	l.waitingCalls.Add(1)
	defer func() {
		waiters.Add(-1)
		l.waitingCalls.Add(-1)
	}()

	select {
	case sem <- struct{}{}:
		l.onAcquire(lane)
		return l.releaser(sem, lane), nil
	case <-l.closedCh:
		return nil, pool.ErrClosed
	case <-ctx.Done():
		return nil, pool.ContextError(ctx)
	}
}

// AdmitSubscription claims one non-blocking subscription slot.
func (l *Limiter) AdmitSubscription() (func(), error) {
	if l.closed.Load() {
		return nil, pool.ErrClosed
	}
	select {
	case l.subSem <- struct{}{}:
		l.activeSubs.Add(1)
		var once sync.Once
		return func() {
			once.Do(func() {
				l.activeSubs.Add(-1)
				<-l.subSem
			})
		}, nil
	default:
		l.rejectedCalls.Add(1)
		return nil, fmt.Errorf("runtime: subscription limit reached: %w", rpc.ErrMemoryBudget)
	}
}

// Close shuts down the limiter and wakes all waiting goroutines with pool.ErrClosed.
func (l *Limiter) Close() {
	l.closeOnce.Do(func() {
		l.closed.Store(true)
		close(l.closedCh)
	})
}

func defaultReceiveLimits(plan adjudication.ReadPlan) read.ReceiveLimits {
	var responseLimit int64
	switch plan.Workload {
	case adjudication.WorkloadSmall:
		responseLimit = 64 << 10
	case adjudication.WorkloadHeavy:
		responseLimit = 8 << 20
	default:
		responseLimit = 1 << 20
	}
	return read.ReceiveLimits{
		Request: adjudication.RequestLimits{
			MaxBytes:        MaxRequestBytes,
			MaxItems:        16384,
			MaxDepth:        32,
			MaxDependencies: 1024,
		},
		ResponseLimit:            responseLimit,
		IdentityResponseLimit:    512,
		ReferenceResponseLimit:   64 << 10,
		DependencyResponseLimit:  8 << 20,
		MaxRetainedResponseBytes: 32 << 20,
	}
}
