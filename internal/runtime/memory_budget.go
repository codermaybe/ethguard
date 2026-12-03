package runtime

import (
	"container/list"
	"context"
	"errors"
	"fmt"
	"math"
	"sync"
	"time"

	"github.com/codermaybe/ethguard/rpc"
)

// memoryBudget is the execution graph's private ledger. Its fixed accounts do
// not borrow idle capacity from one another. Limits are supplied by internal
// derivation (or tests); this owner neither estimates method costs nor probes
// machine memory. Zero account capacity disables that account. Public zero
// configuration semantics are resolved by the future construction adapter.
//
// A successful acquisition reserves bytes before allocation. A conclusion,
// cancellation and actual disposal of the last charged reference are separate
// events: only an explicit Shrink or Release returns capacity. Close stops
// admission and wakes waiters; it does not dispose of in-flight allocations.
// Lease values must not be copied; callers share pointers. All their state
// belongs to this mutex.
type memoryBudget struct {
	mu          sync.Mutex
	accounts    [memoryAccountCount]memoryAccount
	used, peak  uint64
	maxWaiters  int
	waitTimeout time.Duration
	waiters     list.List
	peakWaiters int
	changed     chan struct{}
	closed      bool
}

// These are ledger capacities, not public tuning options or decode factors.
// Byte amounts stay uint64 throughout; queue lengths stay int throughout.
type memoryBudgetLimits struct {
	preparationBytes, preparationRequests                    uint64
	referenceBytes, referenceExecutions                      uint64
	businessBytes, captureBytes, residentBytes, controlBytes uint64
	businessWaiters                                          int
	businessWaitTimeout                                      time.Duration
}

type memoryAccountKind uint8

const (
	memoryPreparation memoryAccountKind = iota
	memoryReference
	memoryBusiness
	memoryCapture
	memoryResident
	memoryControl
	memoryAccountCount
)

type memoryAccount struct {
	limit, used, peak           uint64
	slotLimit, slots, peakSlots uint64
}

// A snapshot is an owned value with no callbacks or mutable ledger references.
// Byte peaks include the reserved overlap during a preparation handoff.
type memoryBudgetSnapshot struct {
	preparation, reference, business, capture, resident, control memoryAccount
	used, peak                                                   uint64
	waiters, peakWaiters                                         int
	closed                                                       bool
}

var (
	errMemoryBudgetClosed   = fmt.Errorf("runtime memory budget closed: %w", rpc.ErrMemoryBudget)
	errMemoryWaitQueueFull  = fmt.Errorf("runtime business wait queue full: %w", rpc.ErrMemoryBudget)
	errMemoryWaitTimeout    = fmt.Errorf("runtime business wait expired: %w", rpc.ErrMemoryBudget)
	errMemoryLeaseState     = errors.New("runtime memory lease is not in the required live state")
	errMemoryLeaseGrowth    = errors.New("runtime memory lease cannot grow")
	errMemoryBudgetOverflow = errors.New("runtime memory budget sum overflows uint64")
)

func newMemoryBudget(limits memoryBudgetLimits) (*memoryBudget, error) {
	if limits.businessWaiters < 0 || limits.businessWaitTimeout < 0 || (limits.businessWaiters > 0 && limits.businessWaitTimeout == 0) {
		return nil, fmt.Errorf("runtime memory budget requires a nonnegative queue bound and a positive bounded wait when enabled")
	}
	accounts := [memoryAccountCount]memoryAccount{
		memoryPreparation: {limit: limits.preparationBytes, slotLimit: limits.preparationRequests},
		memoryReference:   {limit: limits.referenceBytes, slotLimit: limits.referenceExecutions},
		memoryBusiness:    {limit: limits.businessBytes},
		memoryCapture:     {limit: limits.captureBytes},
		memoryResident:    {limit: limits.residentBytes},
		memoryControl:     {limit: limits.controlBytes},
	}
	var total uint64
	for _, account := range accounts {
		if account.limit > math.MaxUint64-total {
			return nil, errMemoryBudgetOverflow
		}
		total += account.limit
	}
	return &memoryBudget{accounts: accounts, maxWaiters: limits.businessWaiters, waitTimeout: limits.businessWaitTimeout, changed: make(chan struct{})}, nil
}

// AcquirePreparation is nonblocking and precedes request snapshots. Bytes and
// one request slot are reserved together, including while waiting for business.
func (b *memoryBudget) AcquirePreparation(ctx context.Context, bytes uint64) (*memoryLease, error) {
	return b.acquire(ctx, memoryPreparation, bytes, 1)
}

// Capture, resident and control reservations have distinct fixed accounts and
// never wait. Capture exhaustion is returned to its optional evidence owner;
// the ledger does not fail a business lease on behalf of that owner.
func (b *memoryBudget) AcquireCapture(ctx context.Context, bytes uint64) (*memoryLease, error) {
	return b.acquire(ctx, memoryCapture, bytes, 0)
}

func (b *memoryBudget) AcquireResident(ctx context.Context, bytes uint64) (*memoryLease, error) {
	return b.acquire(ctx, memoryResident, bytes, 0)
}

func (b *memoryBudget) AcquireControl(ctx context.Context, bytes uint64) (*memoryLease, error) {
	return b.acquire(ctx, memoryControl, bytes, 0)
}

func (b *memoryBudget) acquire(ctx context.Context, part memoryAccountKind, bytes, slots uint64) (*memoryLease, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if err := b.admissionErrorLocked(ctx); err != nil {
		return nil, err
	}
	if bytes == 0 || !b.reserveLocked(part, bytes, slots) {
		return nil, fmt.Errorf("runtime memory account %d cannot reserve %d bytes: %w", part, bytes, rpc.ErrMemoryBudget)
	}
	return &memoryLease{budget: b, part: part, bytes: bytes, slots: slots}, nil
}

// admissionErrorLocked is checked at the admission/exit decision, rather than
// inferred from which select arm woke a waiter. An already canceled caller
// takes precedence over closure and the queue's separate resource timeout.
func (b *memoryBudget) admissionErrorLocked(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	// Deadline callbacks may be runnable at the same instant as the internal
	// queue timer. Honor the caller's deadline even before its callback has
	// closed Done, so timer scheduling cannot change error classification.
	if deadline, ok := ctx.Deadline(); ok && !time.Now().Before(deadline) {
		return context.DeadlineExceeded
	}
	if b.closed {
		return errMemoryBudgetClosed
	}
	return nil
}

// reserveLocked checks all dimensions before modifying any. The subtraction
// guards make both additions safe even at MaxUint64. Constructor validation
// also ensures the sum of fixed account limits is representable.
func (b *memoryBudget) reserveLocked(part memoryAccountKind, bytes, slots uint64) bool {
	account := &b.accounts[part]
	if bytes > account.limit-account.used || slots > account.slotLimit-account.slots || bytes > math.MaxUint64-b.used {
		return false
	}
	account.used += bytes
	account.slots += slots
	b.used += bytes
	account.peak = max(account.peak, account.used)
	account.peakSlots = max(account.peakSlots, account.slots)
	b.peak = max(b.peak, b.used)
	return true
}

func (b *memoryBudget) returnLocked(part memoryAccountKind, bytes, slots uint64) {
	account := &b.accounts[part]
	// These amounts come only from live leases under mu, never from callers.
	account.used -= bytes
	account.slots -= slots
	b.used -= bytes
}

func (b *memoryBudget) notifyLocked() {
	close(b.changed)
	b.changed = make(chan struct{})
}

func (b *memoryBudget) removeWaiterLocked(lease *memoryLease) {
	if lease.waiter != nil {
		b.waiters.Remove(lease.waiter)
		lease.waiter = nil
		b.notifyLocked()
	}
}

func (b *memoryBudget) snapshot() memoryBudgetSnapshot {
	b.mu.Lock()
	defer b.mu.Unlock()
	return memoryBudgetSnapshot{
		preparation: b.accounts[memoryPreparation], reference: b.accounts[memoryReference],
		business: b.accounts[memoryBusiness], capture: b.accounts[memoryCapture],
		resident: b.accounts[memoryResident], control: b.accounts[memoryControl],
		used: b.used, peak: b.peak, waiters: b.waiters.Len(), peakWaiters: b.peakWaiters, closed: b.closed,
	}
}

// Close is idempotent. Waiters still own preparation until their delivery and
// cleanup finish; active reference slots and all other leases also remain held.
func (b *memoryBudget) Close() {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !b.closed {
		b.closed = true
		b.notifyLocked()
	}
}
