package runtime

import (
	"math"
	"sync"

	sub "github.com/codermaybe/ethguard/internal/subscription"
)

type memoryMode uint8

const (
	memoryEnforce memoryMode = iota + 1
	memoryObserve
)

// ObservationClass describes accounting only. It grants no execution rights.
type ObservationClass uint8

const (
	ObservationActive ObservationClass = iota
	ObservationResident
	ObservationEvidence
	ObservationActivityOnly
	observationClassCount
)

// ObservationSpec contains only bounded scalar metadata. Root distinguishes a
// public root from its rounds and local work; Retain never counts another root.
// Overflow means amount derivation lost precision, not that Bytes equals the
// exact maximum uint64. It is accounting metadata and cannot reject business
// work. ActivityOnly has no amount, so it ignores both Bytes and Overflow.
type ObservationSpec struct {
	Class      ObservationClass
	Bytes      uint64
	Overflow   bool
	Incomplete bool
	Root       bool
}

// MemoryObservation is a non-authorizing lifetime handle. It must not be
// copied. It implements neither admission nor processing nor local budgeting.
// All mutable fields use the original ledger lock, including after Close.
type MemoryObservation struct {
	budget *memoryBudget
	self   *MemoryObservation
	spec   ObservationSpec
	refs   uint64
	sealed bool
	lost   bool
}

type memoryCount struct {
	value, peak uint64
	overflow    bool
}

func (c *memoryCount) add() bool {
	if c.value == math.MaxUint64 {
		c.overflow = true
	} else {
		c.value++
	}
	c.peak = max(c.peak, c.value)
	return c.overflow
}

func (c *memoryCount) remove() {
	if !c.overflow && c.value != 0 {
		c.value--
	}
}

type memoryBucket struct {
	live           memoryCount
	amountOverflow bool
}

// Metrics retain no owner records or input references. Amounts remain the
// original used/residentUsed/evidenceUsed fields of the one memoryBudget.
type memoryMetrics struct {
	buckets                        [observationClassCount]memoryBucket
	roots                          memoryCount
	peakResident, peakEvidence     uint64
	peakTotal                      uint64
	waitCount, waitTotal, waitMax  uint64
	rejectedCapacity               uint64
	rejectedEntries, rejectedQueue uint64
	rejectedWaitTimeout            uint64
	rejectedResident               uint64
	rejectedShape                  uint64
	incomplete, everOverflow       bool
	permanentOverflow              bool
}

// MemorySnapshot is nominal accounting, not measured heap or RSS. Evidence
// active bytes are already included in EvidenceBytes and never added twice.
// ObservedRoots counts explicit observation roots; enforcing entry ownership
// is independently reported by Entries. Ordinary lifetimes feed this ledger.
// WaitCount counts entry into the byte queue; durations include only waits
// which have exited, whether by admission, cancellation, Close, or timeout.
type MemorySnapshot struct {
	LimitBytes, BaselineBytes                            uint64
	EvidenceDeclaredBytes, EvidenceBytes                 uint64
	ActiveBytes, ResidentBytes, EvidenceActiveBytes      uint64
	TotalBytes, PeakTotalBytes                           uint64
	PeakActiveBytes, PeakResidentBytes                   uint64
	PeakEvidenceActiveBytes                              uint64
	ActiveWorkItems, PeakActiveWorkItems                 uint64
	ResidentOwners, PeakResidentOwners                   uint64
	EvidenceOwners, PeakEvidenceOwners                   uint64
	LocalActivities, PeakLocalActivities                 uint64
	ObservedRoots, PeakObservedRoots                     uint64
	Entries, PeakEntries, Waiters, PeakWaiters           uint64
	WaitCount, WaitNanosecondsTotal, WaitNanosecondsMax  uint64
	RejectedCapacity, RejectedEntries, RejectedQueue     uint64
	RejectedWaitTimeout, RejectedResident, RejectedShape uint64
	Enforcing, Nominal, Incomplete, Closed               bool
	CurrentOverflow, EverOverflow                        bool
}

// newObservationBudget is an internal construction seam. It installs no
// capacity, entries, queue, processing gate, or bounded transport policy.
func newObservationBudget(baseline, evidence uint64, incomplete bool) *memoryBudget {
	b := &memoryBudget{mode: memoryObserve, baseline: baseline, evidenceLimit: evidence, changed: make(chan struct{})}
	b.metrics.incomplete = incomplete
	b.updateMemoryPeaksLocked()
	return b
}

// BeginObservation records declared work without consulting context or
// changing business outcomes. Enforcement already owns its real reservations.
func (r *Runtime) BeginObservation(spec ObservationSpec) *MemoryObservation {
	if r == nil {
		return nil
	}
	return beginMemoryObservation(r.callMemory, spec)
}

// ObservationFactory lends only the ledger to long-lived local observers.
// Retained subscriptions must not keep the runtime, source pool or endpoint
// graph alive merely because they retain their accounting adapter.
func (r *Runtime) ObservationFactory() func(ObservationSpec) *MemoryObservation {
	if r == nil || r.callMemory == nil || r.callMemory.mode != memoryObserve {
		return nil
	}
	budget := r.callMemory
	return func(spec ObservationSpec) *MemoryObservation { return beginMemoryObservation(budget, spec) }
}

func beginMemoryObservation(b *memoryBudget, spec ObservationSpec) *MemoryObservation {
	if b == nil || b.mode != memoryObserve {
		return nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if spec.Class >= observationClassCount {
		b.metrics.incomplete = true
		return nil
	}
	o := &MemoryObservation{budget: b, spec: spec, refs: 1}
	o.self = o
	b.metrics.incomplete = b.metrics.incomplete || spec.Incomplete
	if spec.Overflow && spec.Class != ObservationActivityOnly {
		b.metrics.buckets[spec.Class].amountOverflow = true
		b.markMemoryOverflowLocked()
	}
	b.addMemoryLocked(spec.Class, spec.Bytes)
	if spec.Root && b.metrics.roots.add() {
		b.markMemoryOverflowLocked()
	}
	return o
}

// Retain must precede the existing callback/goroutine's scheduling. The
// returned action releases only that borrow, exactly once; no join is added.
func (o *MemoryObservation) Retain() func() {
	if o == nil || o.budget == nil {
		return func() {}
	}
	b := o.budget
	b.mu.Lock()
	if o.self != o || o.sealed || o.refs == 0 {
		b.metrics.incomplete = true
		b.mu.Unlock()
		return func() {}
	}
	if o.refs == math.MaxUint64 {
		o.lost = true
		b.metrics.permanentOverflow = true
		b.markMemoryOverflowLocked()
	} else {
		o.refs++
	}
	b.mu.Unlock()
	return sync.OnceFunc(func() {
		b.mu.Lock()
		defer b.mu.Unlock()
		o.dropLocked()
	})
}

// Release seals the root but leaves every existing borrow alive. Cancellation
// and ledger Close cannot release on behalf of still-running work.
func (o *MemoryObservation) Release() {
	if o == nil || o.budget == nil {
		return
	}
	b := o.budget
	b.mu.Lock()
	defer b.mu.Unlock()
	if o.self != o {
		b.metrics.incomplete = true
		return
	}
	if o.sealed {
		return
	}
	o.sealed = true
	o.dropLocked()
}

func (o *MemoryObservation) dropLocked() {
	if o.lost || o.refs == 0 {
		return
	}
	o.refs--
	if o.refs == 0 {
		o.budget.removeMemoryLocked(o.spec.Class, o.spec.Bytes)
		if o.spec.Root {
			o.budget.metrics.roots.remove()
		}
	}
}

func (b *memoryBudget) memoryAmount(class ObservationClass) *uint64 {
	switch class {
	case ObservationActive:
		return &b.used
	case ObservationResident:
		return &b.residentUsed
	case ObservationEvidence:
		return &b.evidenceUsed
	}
	return nil
}

func (b *memoryBudget) markMemoryOverflowLocked() {
	b.metrics.incomplete, b.metrics.everOverflow = true, true
}

func (b *memoryBudget) addMemoryLocked(class ObservationClass, bytes uint64) {
	bucket := &b.metrics.buckets[class]
	if bucket.live.add() {
		b.markMemoryOverflowLocked()
	}
	if amount := b.memoryAmount(class); amount != nil {
		if bucket.amountOverflow || bytes > math.MaxUint64-*amount {
			*amount, bucket.amountOverflow = math.MaxUint64, true
			b.markMemoryOverflowLocked()
		} else {
			*amount += bytes
		}
	}
	b.updateMemoryPeaksLocked()
}

func (b *memoryBudget) removeMemoryLocked(class ObservationClass, bytes uint64) {
	bucket := &b.metrics.buckets[class]
	bucket.live.remove()
	if amount := b.memoryAmount(class); amount != nil {
		switch {
		case bucket.live.overflow:
			// Even a byte counter which has not saturated can no longer prove
			// complete retirement after its ownership count overflowed.
			*amount, bucket.amountOverflow = math.MaxUint64, true
		case bucket.live.value == 0:
			*amount, bucket.amountOverflow = 0, false
		case bucket.amountOverflow:
			// Remaining live owners make any partial refund unknowable.
		case bytes > *amount:
			*amount, bucket.amountOverflow = math.MaxUint64, true
			b.markMemoryOverflowLocked()
		default:
			*amount -= bytes
		}
	}
	b.updateMemoryPeaksLocked()
}

func (b *memoryBudget) totalMemoryLocked() (uint64, bool) {
	total := b.baseline
	for _, amount := range [...]uint64{max(b.evidenceLimit, b.evidenceUsed), b.used, b.residentUsed} {
		if amount > math.MaxUint64-total {
			return math.MaxUint64, true
		}
		total += amount
	}
	return total, false
}

func (b *memoryBudget) updateMemoryPeaksLocked() {
	b.peak = max(b.peak, b.used)
	b.metrics.peakResident = max(b.metrics.peakResident, b.residentUsed)
	b.metrics.peakEvidence = max(b.metrics.peakEvidence, b.evidenceUsed)
	total, overflow := b.totalMemoryLocked()
	b.metrics.peakTotal = max(b.metrics.peakTotal, total)
	if overflow {
		b.markMemoryOverflowLocked()
	}
}

func (b *memoryBudget) addMemoryCounterLocked(counter *uint64, value uint64) {
	if value > math.MaxUint64-*counter {
		*counter = math.MaxUint64
		b.metrics.permanentOverflow = true
		b.markMemoryOverflowLocked()
	} else {
		*counter += value
	}
}

type memoryRejection uint8

const (
	memoryRejectCapacity memoryRejection = iota + 1
	memoryRejectEntries
	memoryRejectQueue
	memoryRejectWaitTimeout
	memoryRejectResident
	memoryRejectShape
)

func (b *memoryBudget) recordMemoryRejectionLocked(kind memoryRejection, err error) {
	if b.mode != memoryEnforce {
		return
	}
	// Subscription cancellation is committed by the existing admission cut.
	// Do not count the provisional resource cause it superseded.
	if failure, ok := err.(*sub.AdmissionFailure); ok && failure.Reason != sub.AdmissionResource { //nolint:errorlint // Only the admission cut's direct failure owns this accounting decision, not a nested cause.
		return
	}
	var counter *uint64
	switch kind {
	case memoryRejectCapacity:
		counter = &b.metrics.rejectedCapacity
	case memoryRejectEntries:
		counter = &b.metrics.rejectedEntries
	case memoryRejectQueue:
		counter = &b.metrics.rejectedQueue
	case memoryRejectWaitTimeout:
		counter = &b.metrics.rejectedWaitTimeout
	case memoryRejectResident:
		counter = &b.metrics.rejectedResident
	case memoryRejectShape:
		counter = &b.metrics.rejectedShape
	default:
		return
	}
	b.addMemoryCounterLocked(counter, 1)
}

func (r *Runtime) recordMemoryShapeRejection() {
	if !r.CallMemoryEnabled() {
		return
	}
	b := r.callMemory
	b.mu.Lock()
	b.recordMemoryRejectionLocked(memoryRejectShape, nil)
	b.mu.Unlock()
}

// MemoryUsage returns a scalar value without invoking observers or allocating
// owner snapshots. Existing CallMemoryUsage remains source compatible.
func (r *Runtime) MemoryUsage() MemorySnapshot {
	if r == nil || r.callMemory == nil {
		return MemorySnapshot{}
	}
	b := r.callMemory
	b.mu.Lock()
	defer b.mu.Unlock()
	m := &b.metrics
	total, overflow := b.totalMemoryLocked()
	overflow = overflow || m.permanentOverflow || m.roots.overflow
	for _, bucket := range m.buckets {
		overflow = overflow || bucket.amountOverflow || bucket.live.overflow
	}
	a, resident, evidence, activity := m.buckets[0].live, m.buckets[1].live, m.buckets[2].live, m.buckets[3].live
	return MemorySnapshot{
		LimitBytes: b.limit, BaselineBytes: b.baseline,
		EvidenceDeclaredBytes: b.evidenceLimit, EvidenceBytes: max(b.evidenceLimit, b.evidenceUsed),
		ActiveBytes: b.used, ResidentBytes: b.residentUsed, EvidenceActiveBytes: b.evidenceUsed,
		TotalBytes: total, PeakTotalBytes: m.peakTotal, PeakActiveBytes: b.peak,
		PeakResidentBytes: m.peakResident, PeakEvidenceActiveBytes: m.peakEvidence,
		ActiveWorkItems: a.value, PeakActiveWorkItems: a.peak,
		ResidentOwners: resident.value, PeakResidentOwners: resident.peak,
		EvidenceOwners: evidence.value, PeakEvidenceOwners: evidence.peak,
		LocalActivities: activity.value, PeakLocalActivities: activity.peak,
		ObservedRoots: m.roots.value, PeakObservedRoots: m.roots.peak,
		Entries: uint64(b.entries), PeakEntries: uint64(b.peakEntries), Waiters: uint64(b.waiters.Len() + b.fastQueue.Len()), PeakWaiters: uint64(b.peakWaiters),
		WaitCount: m.waitCount, WaitNanosecondsTotal: m.waitTotal, WaitNanosecondsMax: m.waitMax,
		RejectedCapacity: m.rejectedCapacity, RejectedEntries: m.rejectedEntries, RejectedQueue: m.rejectedQueue,
		RejectedWaitTimeout: m.rejectedWaitTimeout, RejectedResident: m.rejectedResident, RejectedShape: m.rejectedShape,
		Enforcing: b.mode == memoryEnforce, Nominal: true, Incomplete: m.incomplete, Closed: b.closed,
		CurrentOverflow: overflow, EverOverflow: m.everOverflow,
	}
}
