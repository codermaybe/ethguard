package subscription

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"github.com/codermaybe/ethguard/ethapi"
	"github.com/codermaybe/ethguard/rpc"
)

// Local budgets own retained payloads. Transfer estimates cover the complete
// delivered value before queues release their source ownership.

var ErrMemoryBudget = errors.New("subscription: memory budget exhausted")

// MemoryBudget reserves all retained subscription memory atomically. Used is
// diagnostic only; correctness depends on Reserve and idempotent release.
type MemoryBudget interface {
	Reserve(bytes uint64) (release func(), err error)
}

const (
	subscriptionWorkMultiplier     = uint64(12)
	subscriptionRetainedMultiplier = uint64(4)
	subscriptionWorkFixedBytes     = uint64(16 << 10)
)

// RoundWorkingBytes covers one receive, validation and canonicalization phase.
func RoundWorkingBytes(responseBytes uint64) (uint64, error) {
	if responseBytes > (math.MaxUint64-subscriptionWorkFixedBytes)/subscriptionWorkMultiplier {
		return 0, ErrMemoryBudget
	}
	return responseBytes*subscriptionWorkMultiplier + subscriptionWorkFixedBytes, nil
}

type AdmissionReason uint8

const (
	AdmissionLifecycle AdmissionReason = iota
	AdmissionParent
	AdmissionRequest
	AdmissionResource
)

// AdmissionFailure is committed while admission holds the ledger lock. A later
// context cancellation must not replace this already chosen cause or category.
type AdmissionFailure struct {
	Reason AdmissionReason
	Cause  error
}

func (e *AdmissionFailure) Error() string { return fmt.Sprintf("subscription admission: %v", e.Cause) }

func (e *AdmissionFailure) Unwrap() error { return e.Cause }

func committedResource(err error) bool {
	var failure *AdmissionFailure
	return errors.As(err, &failure) && failure.Reason == AdmissionResource
}

func lifecycleAdmission(err error) bool {
	var failure *AdmissionFailure
	return errors.As(err, &failure) && failure.Reason == AdmissionLifecycle
}

func memoryFailure(err error) bool {
	var failure *AdmissionFailure
	return errors.Is(err, ErrMemoryBudget) || errors.Is(err, rpc.ErrMemoryBudget) || (errors.As(err, &failure) && failure.Reason == AdmissionResource)
}

func subscriptionCancellation(life, parent, request context.Context) error {
	for _, item := range []struct {
		ctx    context.Context
		reason AdmissionReason
	}{{life, AdmissionLifecycle}, {parent, AdmissionParent}, {request, AdmissionRequest}} {
		if item.ctx == nil {
			continue
		}
		err := item.ctx.Err()
		if err == nil {
			if deadline, ok := item.ctx.Deadline(); ok && !time.Now().Before(deadline) {
				err = context.DeadlineExceeded
			}
		}
		if err != nil {
			return &AdmissionFailure{Reason: item.reason, Cause: err}
		}
	}
	return nil
}

type AtomicMemoryBudget struct {
	mu             sync.Mutex
	limit          uint64
	used           uint64
	retired        bool
	onDrained      func()
	onBytesChanged func(int64)
}

func NewMemoryBudget(limit uint64) *AtomicMemoryBudget {
	return &AtomicMemoryBudget{limit: limit}
}

func newMemoryBudgetWithHook(limit uint64, onBytesChanged func(int64)) *AtomicMemoryBudget {
	return &AtomicMemoryBudget{limit: limit, onBytesChanged: onBytesChanged}
}

func (b *AtomicMemoryBudget) Reserve(bytes uint64) (func(), error) {
	release, ok := b.TryReserve(bytes)
	if !ok {
		return nil, fmt.Errorf("%w: requested=%d limit=%d", ErrMemoryBudget, bytes, b.limit)
	}
	return release, nil
}

// TryReserve is the non-blocking heap admission used by the external pump.
// Atomic memory reservation is the only backpressure.
func (b *AtomicMemoryBudget) TryReserve(bytes uint64) (func(), bool) {
	b.mu.Lock()
	release, ok := b.tryReserveLocked(bytes)
	hook := b.onBytesChanged
	b.mu.Unlock()
	if ok && hook != nil && bytes > 0 {
		hook(int64(bytes))
	}
	return release, ok
}

// reserveSubscription records local nonblocking admission under the same lock
// as its capacity decision. Already expired scopes win over a new local refusal.
func (b *AtomicMemoryBudget) reserveSubscription(life, parent, request context.Context, bytes uint64) (func(), error) {
	b.mu.Lock()
	if err := subscriptionCancellation(life, parent, request); err != nil {
		b.mu.Unlock()
		return nil, err
	}
	release, ok := b.tryReserveLocked(bytes)
	hook := b.onBytesChanged
	b.mu.Unlock()
	if ok {
		if hook != nil && bytes > 0 {
			hook(int64(bytes))
		}
		return release, nil
	}
	return nil, &AdmissionFailure{Reason: AdmissionResource, Cause: fmt.Errorf("%w: requested=%d limit=%d", ErrMemoryBudget, bytes, b.limit)}
}

func (b *AtomicMemoryBudget) tryReserveLocked(bytes uint64) (func(), bool) {
	// A zero limit removes the configured cap, but the usage ledger must
	// remain representable so every release can return its own reservation.
	if (b.retired && b.used == 0) || bytes > ^uint64(0)-b.used || (b.limit > 0 && (bytes > b.limit || b.used > b.limit-bytes)) {
		return nil, false
	}
	b.used += bytes
	hook := b.onBytesChanged
	var once sync.Once
	return func() {
		once.Do(func() {
			b.mu.Lock()
			b.used -= bytes
			drained := b.drainLocked()
			b.mu.Unlock()
			if hook != nil && bytes > 0 {
				hook(-int64(bytes))
			}
			if drained != nil {
				drained()
			}
		})
	}, true
}

// retire records that all producers have exited. Outstanding queue, terminal
// and transferred audit releases keep the global resident lease until the final
// local reservation returns. Existing delivery may still reserve its overlap;
// nothing can resurrect ownership after zero. Callbacks run outside the lock.
func (b *AtomicMemoryBudget) retire() {
	b.mu.Lock()
	b.retired = true
	drained := b.drainLocked()
	b.mu.Unlock()
	if drained != nil {
		drained()
	}
}

func (b *AtomicMemoryBudget) drainLocked() func() {
	if !b.retired || b.used != 0 {
		return nil
	}
	drained := b.onDrained
	b.onDrained = nil
	return drained
}

func (b *AtomicMemoryBudget) Used() uint64 {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.used
}

type unlimitedBudget struct{}

func (unlimitedBudget) Reserve(uint64) (func(), error) { return func() {}, nil }

func budgetOrUnlimited(b MemoryBudget) MemoryBudget {
	if b == nil {
		return unlimitedBudget{}
	}
	return b
}

type payloadState struct {
	once    sync.Once
	release func()
	value   any
}

type PayloadArena struct {
	budget MemoryBudget
	next   atomic.Uint64
}

func NewPayloadArena(budget MemoryBudget) *PayloadArena {
	return &PayloadArena{budget: budgetOrUnlimited(budget)}
}

// Store reserves bytes before exposing value to candidate construction. The
// caller transfers value ownership to the arena and must not mutate it later.
func (a *PayloadArena) Store(value any, bytes uint64) (PayloadLease, error) {
	release, err := a.budget.Reserve(bytes)
	if err != nil {
		return PayloadLease{}, err
	}
	return PayloadLease{ID: a.next.Add(1), Bytes: bytes, state: &payloadState{release: release, value: value}}, nil
}

// Release discards a lease the caller decides it no longer needs.
func (l PayloadLease) Release() { l.release() }

// Take transfers the immutable payload out of the lease exactly once.
func (l PayloadLease) Take() any { return l.take() }

// borrow is used only by the queue's synchronous internal projection while it
// still exclusively owns this lease. It neither releases nor transfers it.
func (l PayloadLease) borrow() any {
	if l.state == nil {
		return nil
	}
	return l.state.value
}

func (l PayloadLease) take() any {
	if l.state == nil {
		return nil
	}
	var value any
	l.state.once.Do(func() {
		value = l.state.value
		l.state.value = nil
		l.state.release()
	})
	return value
}

func (l PayloadLease) release() {
	if l.state == nil {
		return
	}
	l.state.once.Do(func() {
		l.state.value = nil
		l.state.release()
	})
}

// estimateTransferBytes computes a fast, reflect-free byte estimate for
// subscription DTOs transferred to a destination budget.
func estimateTransferBytes(value any) uint64 {
	var n uint64
	switch v := value.(type) {
	case nil:
		return 4096
	case LogsEvent:
		n = uint64(unsafe.Sizeof(v)) + uint64(len(v.Path.Appended))*uint64(unsafe.Sizeof(LogsDelivery{}))
		for _, d := range v.Path.Appended {
			n = saturatingAdd(n, estimateLogsBytes(d.Logs))
		}
		n = saturatingAdd(n, estimateAuditRangeBytes(v.Audit))
	case ReceiptsEvent:
		n = uint64(unsafe.Sizeof(v)) + uint64(len(v.Path.Appended))*uint64(unsafe.Sizeof(ReceiptsDelivery{}))
		for _, d := range v.Path.Appended {
			n = saturatingAdd(n, estimateReceiptsBytes(d.Receipts))
		}
		n = saturatingAdd(n, estimateAuditRangeBytes(v.Audit))
	case []ContentAudit:
		n = uint64(len(v)) * (uint64(unsafe.Sizeof(ContentAudit{})) + 64)
	case AuditRange:
		n = estimateAuditRangeBytes(v)
	default:
		n = 4096
	}
	if n > (^uint64(0)-4096)/2 {
		return ^uint64(0)
	}
	return 2*n + 4096
}

func estimateLogsBytes(logs []ethapi.Log) uint64 {
	n := uint64(cap(logs)) * uint64(unsafe.Sizeof(ethapi.Log{}))
	for _, entry := range logs {
		n = saturatingAdd(n, 256+uint64(len(entry.TransactionHash)))
		if entry.Address != nil {
			n = saturatingAdd(n, uint64(len(*entry.Address)))
		}
		if entry.Data != nil {
			n = saturatingAdd(n, uint64(len(*entry.Data)))
		}
		if entry.BlockHash != nil {
			n = saturatingAdd(n, uint64(len(*entry.BlockHash)))
		}
		if entry.BlockNumber != nil {
			n = saturatingAdd(n, uint64(len(*entry.BlockNumber)))
		}
		if entry.BlockTimestamp != nil {
			n = saturatingAdd(n, uint64(len(*entry.BlockTimestamp)))
		}
		if entry.TransactionIndex != nil {
			n = saturatingAdd(n, uint64(len(*entry.TransactionIndex)))
		}
		if entry.LogIndex != nil {
			n = saturatingAdd(n, uint64(len(*entry.LogIndex)))
		}
		if entry.Topics != nil {
			n = saturatingAdd(n, uint64(cap(*entry.Topics))*uint64(unsafe.Sizeof(ethapi.Hash(""))))
			for _, topic := range *entry.Topics {
				n = saturatingAdd(n, uint64(len(topic)))
			}
		}
	}
	return n
}

func estimateReceiptsBytes(receipts []ethapi.Receipt) uint64 {
	n := uint64(cap(receipts)) * uint64(unsafe.Sizeof(ethapi.Receipt{}))
	for _, r := range receipts {
		n = saturatingAdd(n, 512+estimateLogsBytes(r.Logs))
	}
	return n
}

func estimateAuditRangeBytes(a AuditRange) uint64 {
	var n uint64
	for record := range a.All() {
		n = saturatingAdd(n, uint64(unsafe.Sizeof(auditEntry{}))+256+uint64(len(record.Epoch.SourceID)))
	}
	return n
}

func saturatingAdd(a, b uint64) uint64 {
	if b > ^uint64(0)-a {
		return ^uint64(0)
	}
	return a + b
}
