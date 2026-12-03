package runtime

import (
	"container/list"
	"context"
	"fmt"
	"time"

	"github.com/codermaybe/ethguard/rpc"
)

// memoryLease has one owner and one account at a time. A preparation lease is
// mutated in place at business admission; retained request/reference objects
// do not move or get copied. Its reference lease is separately released before
// business waiting. Fields are protected by budget.mu, including after Close.
type memoryLease struct {
	budget       *memoryBudget
	part         memoryAccountKind
	bytes, slots uint64
	released     bool
	waiter       *list.Element
	reference    *memoryLease
	preparation  *memoryLease
}

// AcquireReference takes both reference bytes and an execution slot without
// waiting. A request may have only one live reference stage; it must retain
// preparation through that stage and its evidence handoff.
func (l *memoryLease) AcquireReference(ctx context.Context, bytes uint64) (*memoryLease, error) {
	b := l.budget
	b.mu.Lock()
	defer b.mu.Unlock()
	if err := b.admissionErrorLocked(ctx); err != nil {
		return nil, err
	}
	if l.released || l.part != memoryPreparation || l.waiter != nil || l.reference != nil {
		return nil, errMemoryLeaseState
	}
	if bytes == 0 || !b.reserveLocked(memoryReference, bytes, 1) {
		return nil, fmt.Errorf("runtime reference cannot reserve %d bytes and one execution slot: %w", bytes, rpc.ErrMemoryBudget)
	}
	reference := &memoryLease{budget: b, part: memoryReference, bytes: bytes, slots: 1, preparation: l}
	l.reference = reference
	return reference, nil
}

// AcquireBusiness is the only waiting acquisition. It charges the FULL final
// amount to business before returning preparation bytes and its request slot,
// under one lock. A lease larger than the business pool is rejected immediately;
// subtracting preparation from the request would make that check unsound.
//
// The amount includes all still-live preparation. Callers may first Shrink a
// preparation reservation after disposing of its unused storage. Waiters keep
// that reservation, including reference evidence, until successful handoff or
// explicit post-error Release. No internal goroutine can release it on cancel.
func (l *memoryLease) AcquireBusiness(ctx context.Context, bytes uint64) error {
	b := l.budget
	b.mu.Lock()
	defer b.mu.Unlock()
	if err := b.admissionErrorLocked(ctx); err != nil {
		return err
	}
	if l.released || l.part != memoryPreparation || l.waiter != nil || l.reference != nil {
		return errMemoryLeaseState
	}
	if bytes == 0 || bytes > b.accounts[memoryBusiness].limit {
		return fmt.Errorf("runtime business lease %d exceeds pool %d: %w", bytes, b.accounts[memoryBusiness].limit, rpc.ErrMemoryBudget)
	}
	if bytes < l.bytes {
		return fmt.Errorf("business lease does not cover live preparation: %w", errMemoryLeaseState)
	}
	if b.waiters.Len() == 0 && l.transferBusinessLocked(bytes) {
		return nil
	}
	if b.waiters.Len() >= b.maxWaiters {
		return errMemoryWaitQueueFull
	}
	// No slice preallocation or int/uint conversion depends on byte capacity.
	// The queue has one entry per preparing request, bounded before allocation.
	l.waiter = b.waiters.PushBack(l)
	b.peakWaiters = max(b.peakWaiters, b.waiters.Len())
	defer b.removeWaiterLocked(l)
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
			return err
		}
		if l.released {
			return errMemoryLeaseState
		}
		// Check the clock as well as the timer wakeup: available capacity must
		// not bypass an expired queue deadline when both signals are ready.
		if !time.Now().Before(deadline) {
			return errMemoryWaitTimeout
		}
		if b.waiters.Front() == l.waiter && l.transferBusinessLocked(bytes) {
			return nil
		}
	}
}

func (l *memoryLease) transferBusinessLocked(bytes uint64) bool {
	b := l.budget
	if !b.reserveLocked(memoryBusiness, bytes, 0) {
		return false
	}
	b.returnLocked(memoryPreparation, l.bytes, l.slots)
	l.part, l.bytes, l.slots = memoryBusiness, bytes, 0
	return true
}

// Shrink returns only disposed capacity. Growth is an error with no mutation.
// A zero byte balance still holds a preparation/reference slot until Release.
func (l *memoryLease) Shrink(bytes uint64) error {
	b := l.budget
	b.mu.Lock()
	defer b.mu.Unlock()
	if l.released {
		return errMemoryLeaseState
	}
	if bytes > l.bytes {
		return errMemoryLeaseGrowth
	}
	if bytes < l.bytes {
		b.returnLocked(l.part, l.bytes-bytes, 0)
		l.bytes = bytes
		b.notifyLocked()
	}
	return nil
}

// Release belongs to the owner that has joined its work and disposed of (or
// handed off) its last charged reference. It is safe to call more than once,
// including after Close. Releasing a parent never releases a reference child.
func (l *memoryLease) Release() {
	b := l.budget
	b.mu.Lock()
	defer b.mu.Unlock()
	if l.released {
		return
	}
	b.returnLocked(l.part, l.bytes, l.slots)
	l.bytes, l.slots, l.released = 0, 0, true
	b.removeWaiterLocked(l)
	if l.preparation != nil {
		l.preparation.reference = nil
		l.preparation = nil
	}
	b.notifyLocked()
}
