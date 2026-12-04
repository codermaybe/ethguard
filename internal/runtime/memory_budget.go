package runtime

import (
	"container/list"
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/codermaybe/ethguard/rpc"
)

// memoryBudget owns one total for whole calls, retained residents and optional
// evidence. A call is admitted before its preparation allocations. Limits
// are supplied explicitly by an internal policy or tests; this ledger neither
// estimates method costs nor probes machine memory. Public zero configuration
// semantics belong to the future construction adapter, not this owner.
//
// An entry covers an attaching, queued or admitted call. Waiters own only
// bounded queue metadata, never a partial byte reservation. Cancellation and
// Close wake waiters but do not refund an admitted call: its last owner releases
// the full reservation after cleanup or delivery. All state belongs to mu.
type memoryBudget struct {
	mu                      sync.Mutex
	mode                    memoryMode
	metrics                 memoryMetrics
	limit, used, peak       uint64
	baseline, evidenceLimit uint64
	evidenceUsed            uint64
	residentUsed            uint64
	basicCallBytes          uint64
	maxResidents            int
	residents               map[*ResidentReservation]residentState
	maxEntries, entries     int
	peakEntries             int
	maxWaiters, peakWaiters int
	waitTimeout             time.Duration
	waiters                 list.List
	// Fast calls have bounded entry/queue shares and may borrow unused shared
	// bytes until an ordinary call waits. Subtotals belong to this same ledger.
	fastMaxBytes, fastBytes uint64
	fastUsed                uint64
	maxFastEntries          int
	fastEntries             int
	maxFastWaiters          int
	fastQueue               list.List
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
	baselineBytes   uint64
	evidenceBytes   uint64
	maxResidents    int
	fastMaxBytes    uint64
	fastBytes       uint64
	fastEntries     int
	fastWaiters     int
}

// A snapshot is an owned value with no callbacks or mutable ledger references.
// used and peak describe reservations, not exact live heap or RSS bytes.
type memoryBudgetSnapshot struct {
	limit, used, peak                         uint64
	baseline, evidenceLimit, evidenceUsed     uint64
	residentUsed, callCapacity, totalReserved uint64
	residents                                 int
	entries, peakEntries                      int
	waiters, peakWaiters                      int
	closed                                    bool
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
	if limits.maxResidents < 0 {
		return nil, fmt.Errorf("runtime memory budget requires a nonnegative resident count")
	}
	if limits.baselineBytes > limits.callBytes || limits.evidenceBytes > limits.callBytes-limits.baselineBytes {
		return nil, fmt.Errorf("runtime baseline and evidence capacity exceed total memory budget")
	}
	callCapacity := limits.callBytes - limits.baselineBytes - limits.evidenceBytes
	if callCapacity == 0 {
		return nil, fmt.Errorf("runtime baseline and evidence capacity leave no call capacity")
	}
	fast := limits.fastMaxBytes != 0 || limits.fastBytes != 0 || limits.fastEntries != 0 || limits.fastWaiters != 0
	if fast {
		if limits.fastMaxBytes == 0 || limits.fastMaxBytes > limits.fastBytes || limits.fastBytes >= callCapacity || limits.fastMaxBytes >= callCapacity-limits.fastBytes {
			return nil, fmt.Errorf("runtime fast admission requires a positive request ceiling fitting its byte reserve and a larger ordinary capacity")
		}
		if limits.fastEntries <= 0 || limits.fastEntries >= limits.callEntries {
			return nil, fmt.Errorf("runtime fast admission requires positive entry shares for both classes")
		}
		if limits.callWaiters == 0 && limits.fastWaiters != 0 || limits.callWaiters > 0 && (limits.fastWaiters <= 0 || limits.fastWaiters >= limits.callWaiters) {
			return nil, fmt.Errorf("runtime fast admission requires positive queue shares for both classes, or both queues disabled")
		}
	}
	b := &memoryBudget{
		mode:  memoryEnforce,
		limit: limits.callBytes, maxEntries: limits.callEntries,
		baseline: limits.baselineBytes, evidenceLimit: limits.evidenceBytes,
		maxResidents: limits.maxResidents, maxWaiters: limits.callWaiters,
		waitTimeout:  limits.callWaitTimeout,
		fastMaxBytes: limits.fastMaxBytes, fastBytes: limits.fastBytes,
		maxFastEntries: limits.fastEntries, maxFastWaiters: limits.fastWaiters,
		changed: make(chan struct{}),
	}
	b.updateMemoryPeaksLocked()
	return b, nil
}

// AcquireCall is the direct internal entry: it acquires an entry and then the
// full byte amount through the same stages used by the client lifecycle owner.
func (b *memoryBudget) AcquireCall(ctx context.Context, bytes uint64) (*memoryLease, error) {
	lease, err := b.AcquireEntry(ctx, bytes)
	if err != nil {
		return nil, err
	}
	admitted := false
	defer func() {
		if !admitted {
			lease.Release()
		}
	}()
	if err := lease.AwaitAdmission(ctx); err != nil {
		return nil, err
	}
	admitted = true
	return lease, nil
}

// AcquireEntry bounds lifecycle metadata before the client attaches its owner
// callback. It neither reserves bytes nor publishes a queue item. An impossible
// amount, full entry limit or already-full required queue fails immediately.
func (b *memoryBudget) AcquireEntry(ctx context.Context, bytes uint64) (*memoryLease, error) {
	return b.acquireEntry(ctx, bytes, nil)
}

func (b *memoryBudget) acquireEntry(ctx context.Context, bytes uint64, scopes *subscriptionAdmission) (_ *memoryLease, err error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	var rejection memoryRejection
	defer func() {
		err = scopes.commit(err)
		b.recordMemoryRejectionLocked(rejection, err)
	}()
	if b.mode != memoryEnforce {
		return nil, errCallReservation
	}
	if err := scopes.cancellation(); err != nil {
		return nil, err
	}
	if err := b.admissionErrorLocked(ctx); err != nil {
		return nil, err
	}
	if !b.canEverFit(bytes) {
		rejection = memoryRejectCapacity
		return nil, b.callCapacityError(bytes)
	}
	if !b.entryAvailableLocked(bytes) {
		rejection = memoryRejectEntries
		return nil, errMemoryEntryFull
	}
	queue, maxWaiters := b.queueFor(bytes)
	if (queue.Len() != 0 || !b.canReserveLocked(bytes)) && queue.Len() >= maxWaiters {
		rejection = memoryRejectQueue
		return nil, errMemoryWaitQueueFull
	}
	b.addEntryLocked(bytes)
	return &memoryLease{budget: b, requested: bytes}, nil
}

// AwaitAdmission obtains the complete amount after lifecycle attachment. The
// entry remains owned by the caller on every return, including failure; Release
// follows context cleanup. No partial bytes are retained while waiting.
func (l *memoryLease) AwaitAdmission(ctx context.Context) error {
	return l.awaitAdmission(ctx, nil)
}

func (l *memoryLease) awaitAdmission(ctx context.Context, scopes *subscriptionAdmission) (err error) {
	return l.awaitAdmissionFor(ctx, scopes, nil, nil)
}

// awaitAdmissionFor is the sole admission kernel. A session's first admission
// uses the lease's original one-shot ticket; each later round has a fresh
// private ticket. Neither path resets the original admissionStarted flag.
func (l *memoryLease) awaitAdmissionFor(ctx context.Context, scopes *subscriptionAdmission, session *transactionSession, round *transactionRound) (err error) {
	if l == nil || l.budget == nil {
		return errCallReservation
	}
	b := l.budget
	b.mu.Lock()
	defer b.mu.Unlock()
	// This defer runs before unlocking, including after queue removal. A later
	// request timeout cannot rewrite this committed subscription admission cause.
	var rejection memoryRejection
	defer func() {
		err = scopes.commit(err)
		b.recordMemoryRejectionLocked(rejection, err)
	}()
	if b.mode != memoryEnforce {
		return errCallReservation
	}
	if !l.admissionLiveLocked(session, round) || l.bytes != 0 {
		return errCallReservation
	}
	if round == nil {
		if l.admissionStarted {
			return errCallReservation
		}
		l.admissionStarted = true
	} else {
		if round.admissionStarted {
			return errCallReservation
		}
		round.admissionStarted = true
	}
	if err := scopes.cancellation(); err != nil {
		return err
	}
	if err := b.admissionErrorLocked(ctx); err != nil {
		return err
	}
	if !b.canEverFit(l.requested) {
		rejection = memoryRejectCapacity
		return b.callCapacityError(l.requested)
	}
	queue, maxWaiters := b.queueFor(l.requested)
	if queue.Len() == 0 && b.reserveLocked(l.requested) {
		l.bytes = l.requested
		return nil
	}
	if queue.Len() >= maxWaiters {
		rejection = memoryRejectQueue
		return errMemoryWaitQueueFull
	}
	// The existing entry already owns lifecycle metadata. Queue metadata and
	// its timer are allocated only after the queue's own bound is checked.
	waiter := queue.PushBack(nil)
	waitStarted := time.Now()
	b.addMemoryCounterLocked(&b.metrics.waitCount, 1)
	b.peakWaiters = max(b.peakWaiters, b.waiters.Len()+b.fastQueue.Len())
	defer func() {
		elapsed := uint64(max(time.Since(waitStarted), 0))
		b.addMemoryCounterLocked(&b.metrics.waitTotal, elapsed)
		b.metrics.waitMax = max(b.metrics.waitMax, elapsed)
		queue.Remove(waiter)
		b.notifyLocked()
	}()
	deadline := time.Now().Add(b.waitTimeout)
	timer := time.NewTimer(b.waitTimeout)
	defer timer.Stop()
	done := ctx.Done()
	var lifeDone, parentDone <-chan struct{}
	if scopes != nil {
		if scopes.life != nil {
			lifeDone = scopes.life.Done()
		}
		// Content setup has no recovery parent. A nil scope contributes no
		// cancellation channel, matching subscriptionContextError's rule.
		if scopes.parent != nil {
			parentDone = scopes.parent.Done()
		}
	}
	for {
		changed := b.changed
		b.mu.Unlock()
		select {
		case <-done:
		case <-lifeDone:
		case <-parentDone:
		case <-timer.C:
		case <-changed:
		}
		b.mu.Lock()
		if !l.admissionLiveLocked(session, round) {
			return errCallReservation
		}
		if err := scopes.cancellation(); err != nil {
			return err
		}
		if err := b.admissionErrorLocked(ctx); err != nil {
			return err
		}
		// Available capacity cannot bypass an expired queue deadline, even
		// when the release notification and the timer are ready together.
		if !time.Now().Before(deadline) {
			rejection = memoryRejectWaitTimeout
			return errMemoryWaitTimeout
		}
		if !b.canEverFit(l.requested) {
			rejection = memoryRejectCapacity
			return b.callCapacityError(l.requested)
		}
		if queue.Front() == waiter && b.reserveLocked(l.requested) {
			l.bytes = l.requested
			return nil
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

// Classification uses the full reservation, including all configured sources,
// rather than a method name or its eventual response length. Policy is immutable.
func (b *memoryBudget) isFast(bytes uint64) bool {
	return b.fastMaxBytes != 0 && bytes <= b.fastMaxBytes
}

// Capacity helpers run under mu, or before the constructed budget is published.
func (b *memoryBudget) classCapacity(bytes uint64) uint64 {
	return b.classCapacityAt(bytes, b.callCapacityLocked())
}

func (b *memoryBudget) classCapacityAt(bytes, capacity uint64) uint64 {
	if b.fastMaxBytes != 0 && !b.isFast(bytes) {
		if capacity < b.fastBytes {
			return 0
		}
		return capacity - b.fastBytes
	}
	return capacity
}

func (b *memoryBudget) canEverFit(bytes uint64) bool {
	return bytes != 0 && bytes <= b.classCapacity(bytes)
}

func (b *memoryBudget) callCapacityError(bytes uint64) error {
	return fmt.Errorf("runtime call reservation %d cannot fit class capacity %d: %w", bytes, b.classCapacity(bytes), rpc.ErrMemoryBudget)
}

// The immutable baseline and evidence ceiling are charged even while their
// optional live usage is zero. Residents only change this same shared total.
func (b *memoryBudget) callCapacityLocked() uint64 {
	if b.mode != memoryEnforce {
		return 0
	}
	return b.limit - b.baseline - b.evidenceLimit - b.residentUsed
}

func (b *memoryBudget) queueFor(bytes uint64) (*list.List, int) {
	if b.isFast(bytes) {
		return &b.fastQueue, b.maxFastWaiters
	}
	return &b.waiters, b.maxWaiters - b.maxFastWaiters
}

func (b *memoryBudget) entryAvailableLocked(bytes uint64) bool {
	if b.entries >= b.maxEntries {
		return false
	}
	if b.fastMaxBytes == 0 {
		return true
	}
	if b.isFast(bytes) {
		return b.fastEntries < b.maxFastEntries
	}
	return b.entries-b.fastEntries < b.maxEntries-b.maxFastEntries
}

func (b *memoryBudget) addEntryLocked(bytes uint64) {
	// entries < maxEntries was checked before reaching this point, including
	// when maxEntries is MaxInt. Incrementing therefore cannot overflow.
	b.entries++
	if b.isFast(bytes) {
		b.fastEntries++
	}
	b.peakEntries = max(b.peakEntries, b.entries)
}

func (b *memoryBudget) canReserveLocked(bytes uint64) bool {
	// Subtract before adding: used never exceeds shared capacity, preventing
	// uint64 overflow when the configured capacity is MaxUint64.
	capacity := b.callCapacityLocked()
	if bytes > capacity-b.used {
		return false
	}
	if b.fastMaxBytes == 0 {
		return true
	}
	if b.isFast(bytes) {
		// Existing borrowers retain their reservations. Once ordinary work
		// waits, new fast calls use only the reserved fast capacity, allowing
		// the ordinary FIFO head to progress as earlier work actually exits.
		return b.waiters.Len() == 0 || b.fastUsed <= b.fastBytes && bytes <= b.fastBytes-b.fastUsed
	}
	return bytes <= (capacity-b.fastBytes)-(b.used-b.fastUsed)
}

func (b *memoryBudget) reserveLocked(bytes uint64) bool {
	if !b.canReserveLocked(bytes) {
		return false
	}
	b.addMemoryLocked(ObservationActive, bytes)
	if b.isFast(bytes) {
		b.fastUsed += bytes
	}
	return true
}

func (b *memoryBudget) notifyLocked() {
	close(b.changed)
	b.changed = make(chan struct{})
}

func (b *memoryBudget) snapshot() memoryBudgetSnapshot {
	b.mu.Lock()
	defer b.mu.Unlock()
	total, _ := b.totalMemoryLocked()
	return memoryBudgetSnapshot{
		limit: b.limit, used: b.used, peak: b.peak,
		baseline: b.baseline, evidenceLimit: b.evidenceLimit, evidenceUsed: b.evidenceUsed,
		residentUsed: b.residentUsed, callCapacity: b.callCapacityLocked(),
		totalReserved: total, residents: len(b.residents),
		entries: b.entries, peakEntries: b.peakEntries,
		waiters: b.waiters.Len() + b.fastQueue.Len(), peakWaiters: b.peakWaiters, closed: b.closed,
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
