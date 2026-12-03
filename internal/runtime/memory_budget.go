package runtime

import (
	"container/list"
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/codermaybe/ethguard/rpc"
)

// memoryBudget admits a whole call before its preparation allocations. Limits
// are supplied explicitly by an internal policy or tests; this ledger neither
// estimates method costs nor probes machine memory. Public zero configuration
// semantics belong to the future construction adapter, not this owner.
//
// An entry covers either an admitted call or a queued caller. Waiters own only
// bounded queue metadata, never a partial byte reservation. Cancellation and
// Close wake waiters but do not refund an admitted call: its last owner releases
// the full reservation after cleanup or delivery. All state belongs to mu.
type memoryBudget struct {
	mu                      sync.Mutex
	limit, used, peak       uint64
	maxEntries, entries     int
	peakEntries             int
	maxWaiters, peakWaiters int
	waitTimeout             time.Duration
	waiters                 list.List
	changed                 chan struct{}
	closed                  bool
}

// Byte amounts are accounting values, never preallocation sizes. Entry and
// queue bounds cover metadata and remain int values throughout.
type memoryBudgetLimits struct {
	callBytes       uint64
	callEntries     int
	callWaiters     int
	callWaitTimeout time.Duration
}

// A snapshot is an owned value with no callbacks or mutable ledger references.
// used and peak describe reservations, not exact live heap or RSS bytes.
type memoryBudgetSnapshot struct {
	limit, used, peak    uint64
	entries, peakEntries int
	waiters, peakWaiters int
	closed               bool
}

var (
	errMemoryBudgetClosed  = fmt.Errorf("runtime memory budget closed: %w", rpc.ErrMemoryBudget)
	errMemoryEntryFull     = fmt.Errorf("runtime call entry limit reached: %w", rpc.ErrMemoryBudget)
	errMemoryWaitQueueFull = fmt.Errorf("runtime call wait queue full: %w", rpc.ErrMemoryBudget)
	errMemoryWaitTimeout   = fmt.Errorf("runtime call wait expired: %w", rpc.ErrMemoryBudget)
)

func newMemoryBudget(limits memoryBudgetLimits) (*memoryBudget, error) {
	if limits.callBytes == 0 || limits.callEntries <= 0 {
		return nil, fmt.Errorf("runtime memory budget requires positive call bytes and entry count")
	}
	if limits.callWaiters < 0 || limits.callWaitTimeout < 0 || (limits.callWaiters > 0 && limits.callWaitTimeout == 0) {
		return nil, fmt.Errorf("runtime memory budget requires a nonnegative queue bound and a positive bounded wait when enabled")
	}
	return &memoryBudget{
		limit: limits.callBytes, maxEntries: limits.callEntries,
		maxWaiters: limits.callWaiters, waitTimeout: limits.callWaitTimeout,
		changed: make(chan struct{}),
	}, nil
}

// AcquireCall reserves the full call amount and one entry together. An amount
// larger than the ledger can ever satisfy, or a full entry limit, fails without
// waiting. The bounded FIFO queue holds an entry but no bytes, so callers cannot
// deadlock by retaining partial reservations while waiting for an upgrade.
func (b *memoryBudget) AcquireCall(ctx context.Context, bytes uint64) (*memoryLease, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if err := b.admissionErrorLocked(ctx); err != nil {
		return nil, err
	}
	if bytes == 0 || bytes > b.limit {
		return nil, fmt.Errorf("runtime call reservation %d cannot fit capacity %d: %w", bytes, b.limit, rpc.ErrMemoryBudget)
	}
	if b.entries >= b.maxEntries {
		return nil, errMemoryEntryFull
	}
	if b.waiters.Len() == 0 && b.reserveLocked(bytes) {
		b.addEntryLocked()
		return &memoryLease{budget: b, bytes: bytes}, nil
	}
	if b.waiters.Len() >= b.maxWaiters {
		return nil, errMemoryWaitQueueFull
	}
	// Both metadata bounds are checked before allocating the queue entry or
	// timer. No externally reachable lease exists until full admission.
	b.addEntryLocked()
	waiter := b.waiters.PushBack(nil)
	b.peakWaiters = max(b.peakWaiters, b.waiters.Len())
	granted := false
	defer func() {
		b.waiters.Remove(waiter)
		if !granted {
			b.entries--
		}
		b.notifyLocked()
	}()
	deadline := time.Now().Add(b.waitTimeout)
	timer := time.NewTimer(b.waitTimeout)
	defer timer.Stop()
	for {
		changed := b.changed
		b.mu.Unlock()
		select {
		case <-ctx.Done():
		case <-timer.C:
		case <-changed:
		}
		b.mu.Lock()
		if err := b.admissionErrorLocked(ctx); err != nil {
			return nil, err
		}
		// Available capacity cannot bypass an expired queue deadline, even
		// when the release notification and the timer are ready together.
		if !time.Now().Before(deadline) {
			return nil, errMemoryWaitTimeout
		}
		if b.waiters.Front() == waiter && b.reserveLocked(bytes) {
			granted = true
			return &memoryLease{budget: b, bytes: bytes}, nil
		}
	}
}

// admissionErrorLocked checks the state at the admission/exit decision, not
// which select arm woke the caller. Caller cancellation takes precedence over
// closure and the queue's independent resource timeout.
func (b *memoryBudget) admissionErrorLocked(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	// Honor an elapsed caller deadline even before its callback closes Done.
	if deadline, ok := ctx.Deadline(); ok && !time.Now().Before(deadline) {
		return context.DeadlineExceeded
	}
	if b.closed {
		return errMemoryBudgetClosed
	}
	return nil
}

func (b *memoryBudget) addEntryLocked() {
	// entries < maxEntries was checked before reaching this point, including
	// when maxEntries is MaxInt. Incrementing therefore cannot overflow.
	b.entries++
	b.peakEntries = max(b.peakEntries, b.entries)
}

func (b *memoryBudget) reserveLocked(bytes uint64) bool {
	// Subtract before adding: used never exceeds limit, so this also prevents
	// uint64 overflow when the configured capacity is MaxUint64.
	if bytes > b.limit-b.used {
		return false
	}
	b.used += bytes
	b.peak = max(b.peak, b.used)
	return true
}

func (b *memoryBudget) notifyLocked() {
	close(b.changed)
	b.changed = make(chan struct{})
}

func (b *memoryBudget) snapshot() memoryBudgetSnapshot {
	b.mu.Lock()
	defer b.mu.Unlock()
	return memoryBudgetSnapshot{
		limit: b.limit, used: b.used, peak: b.peak,
		entries: b.entries, peakEntries: b.peakEntries,
		waiters: b.waiters.Len(), peakWaiters: b.peakWaiters, closed: b.closed,
	}
}

// Close seals admission and wakes waiters. It never returns admitted bytes or
// entries on behalf of owners whose processing, cleanup or delivery is live.
func (b *memoryBudget) Close() {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.closed {
		b.closed = true
		b.notifyLocked()
	}
}
