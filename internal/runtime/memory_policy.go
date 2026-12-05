package runtime

import (
	"container/list"
	"fmt"
	"math"
	"sync"
	"time"
	"unsafe"

	"github.com/codermaybe/ethguard/internal/jsonsafe"
	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/internal/rpccall/read"
	"github.com/codermaybe/ethguard/internal/sources/pool"
	"github.com/codermaybe/ethguard/rpc"
)

// Policy validation owns supported worksets and the structural baseline.
// Default amounts are selected in memory_plan.go; admission consumes this policy.

// CallMemoryPolicy declares the internal worksets and admission limits.
// Public positive budgets use DefaultMemoryPlan; internal callers may supply
// an explicit policy. These amounts are nominal reservations, not heap or RSS.
type CallMemoryPolicy struct {
	// CapacityBytes is the single controlled total. BaselineBytes and
	// EvidenceBytes are deducted at construction and never lent to calls.
	// DefaultMemoryPlan supplies nominal amounts; explicit policies supply their own.
	CapacityBytes   uint64
	BaselineBytes   uint64
	EvidenceBytes   uint64
	MaxResidents    int
	Duplex          DuplexMemoryPolicy
	MaxCalls        int
	ProcessingSlots int
	MaxWaiters      int
	WaitTimeout     time.Duration
	// Fast admission is explicitly configured as a set. All zero retains the
	// single FIFO policy. Classification uses the complete computed amount.
	FastMaxBytes, FastBytes  uint64
	FastEntries, FastWaiters int
	Quantity                 QuantityWorkset
	Small, Dynamic, Heavy    Workset
	legacyQuantity           bool // normalized at construction; Quantity no longer remains active
}

// Workset is one explicit maximum supported processing shape. All receive,
// request and retained limits belong to this same whole-call reservation.
// No coefficient or ceiling is selected from the host's memory size.
type Workset struct {
	Limits                     read.ReceiveLimits
	FixedBytes, PerMemberBytes uint64
}

// QuantityWorkset covers the complete no-parameter quantity call, including N
// received envelopes, identity probes, processing, errors and typed delivery.
// Its coefficients are supplied with the receive ceilings for legacy internal
// construction. Public defaults use the complete Small/Dynamic/Heavy worksets.
type QuantityWorkset struct {
	ResponseLimit         int64
	IdentityResponseLimit int64
	FixedBytes            uint64
	PerMemberBytes        uint64
}

func (r *Runtime) initCallMemory(policy *CallMemoryPolicy, fullCoreDiagnostics bool) error {
	if policy == nil {
		return nil
	}
	owned := *policy
	if err := validateDuplexMemory(owned.Duplex); err != nil {
		return err
	}
	if owned.ProcessingSlots <= 0 {
		return fmt.Errorf("runtime: ProcessingSlots must be positive: %w", rpc.ErrInvalidRequest)
	}
	owned.legacyQuantity = false
	if owned.Quantity != (QuantityWorkset{}) {
		if fullCoreDiagnostics {
			return fmt.Errorf("runtime: full diagnostics require explicit worksets, not legacy Quantity: %w", rpc.ErrInvalidRequest)
		}
		if owned.Small != (Workset{}) {
			return fmt.Errorf("runtime: Quantity and Small policies are mutually exclusive: %w", rpc.ErrInvalidRequest)
		}
		legacy := owned.Quantity
		owned.Small = Workset{Limits: read.ReceiveLimits{ResponseLimit: legacy.ResponseLimit, IdentityResponseLimit: legacy.IdentityResponseLimit}, FixedBytes: legacy.FixedBytes, PerMemberBytes: legacy.PerMemberBytes}
		owned.Quantity, owned.legacyQuantity = QuantityWorkset{}, true
	}
	if owned.BaselineBytes != 0 || owned.EvidenceBytes != 0 || owned.MaxResidents != 0 || owned.Duplex != (DuplexMemoryPolicy{}) {
		minimum, err := minimumCallMemoryBaseline(owned, r.pool.Len())
		if err != nil {
			return err
		}
		if owned.BaselineBytes < minimum {
			return fmt.Errorf("runtime: baseline %d is below metadata minimum %d: %w", owned.BaselineBytes, minimum, rpc.ErrInvalidRequest)
		}
	}
	budget, err := newMemoryBudget(memoryBudgetLimits{
		callBytes: owned.CapacityBytes, callEntries: owned.MaxCalls,
		baselineBytes: owned.BaselineBytes, evidenceBytes: owned.EvidenceBytes,
		maxResidents: owned.MaxResidents, callWaiters: owned.MaxWaiters,
		callWaitTimeout: owned.WaitTimeout,
		fastMaxBytes:    owned.FastMaxBytes, fastBytes: owned.FastBytes,
		fastEntries: owned.FastEntries, fastWaiters: owned.FastWaiters,
	})
	if err != nil {
		return fmt.Errorf("runtime: invalid call memory policy: %w: %w", err, rpc.ErrInvalidRequest)
	}
	configured, fits := false, false
	for class, work := range []Workset{owned.Small, owned.Dynamic, owned.Heavy} {
		if work == (Workset{}) {
			continue
		}
		configured = true
		if fullCoreDiagnostics != (work.Limits.FieldAggregation != (adjudication.FieldAggregationLimits{})) {
			return fmt.Errorf("runtime: full diagnostics mode and workset declaration must match: %w", rpc.ErrInvalidRequest)
		}
		if err := validateWorkset(work, owned.legacyQuantity && class == 0); err != nil {
			return err
		}
		amount, err := worksetBytes(work, r.pool.Len())
		if err != nil {
			return err
		}
		if budget.canEverFit(amount) {
			fits = true
			if budget.basicCallBytes == 0 || amount < budget.basicCallBytes {
				budget.basicCallBytes = amount
			}
		}
	}
	if !configured || !fits {
		return fmt.Errorf("runtime: no configured call workset fits capacity: %w", rpc.ErrInvalidRequest)
	}
	r.callPolicy, r.callMemory = &owned, budget
	r.processing = newProcessingGate(owned.ProcessingSlots)
	return nil
}

func validateWorkset(work Workset, legacy bool) error {
	limits := work.Limits
	if err := limits.FieldAggregation.Validate(); err != nil {
		return err
	}
	if limits.EvidenceCollector != nil {
		return fmt.Errorf("runtime: workset cannot preauthorize an evidence collector: %w", rpc.ErrInvalidRequest)
	}
	if limits.ResponseLimit <= 0 || limits.ResponseLimit > jsonsafe.MaxBodyBytes || limits.IdentityResponseLimit <= 0 || limits.IdentityResponseLimit > jsonsafe.MaxBodyBytes {
		return fmt.Errorf("runtime: memory policy requires positive response ceilings within %d bytes: %w", jsonsafe.MaxBodyBytes, rpc.ErrInvalidRequest)
	}
	if !legacy && (limits.ReferenceResponseLimit <= 0 || limits.ReferenceResponseLimit > jsonsafe.MaxBodyBytes || limits.DependencyResponseLimit <= 0 || limits.DependencyResponseLimit > jsonsafe.MaxBodyBytes || limits.MaxRetainedResponseBytes <= 0 || limits.Request.MaxBytes <= 0 || limits.Request.MaxBytes > jsonsafe.MaxBodyBytes || limits.Request.MaxDepth <= 0) {
		return fmt.Errorf("runtime: workset requires explicit request/reference/dependency/retained limits: %w", rpc.ErrInvalidRequest)
	}
	if !legacy {
		if err := limits.Request.Validate(); err != nil {
			return err
		}
		if limits.Request.MaxDepth > jsonsafe.MaxNestingDepth {
			return fmt.Errorf("runtime: request nesting exceeds JSON processing limit: %w", rpc.ErrInvalidRequest)
		}
	}
	return nil
}

func worksetBytes(work Workset, members int) (uint64, error) {
	base, err := quantityWorksetBytes(QuantityWorkset{FixedBytes: work.FixedBytes, PerMemberBytes: work.PerMemberBytes}, members)
	if err != nil {
		return 0, err
	}
	// A source-local custom read can retain a composite response larger than
	// one wire response. The sole diagnostic formula covers that complete
	// observation and the independently declared projection input.
	diagnostics, err := adjudication.FieldAggregationWorksetBytes(work.Limits.FieldAggregation, members, max(work.Limits.ResponseLimit, work.Limits.MaxRetainedResponseBytes))
	if err != nil {
		return 0, err
	}
	if diagnostics > math.MaxUint64-base {
		return 0, fmt.Errorf("runtime: complete diagnostic workset overflows: %w", rpc.ErrInvalidRequest)
	}
	return base + diagnostics, nil
}

func (r *Runtime) methodWorkset(class adjudication.WorkloadClass) (Workset, bool) {
	if r.callPolicy.legacyQuantity && class == adjudication.WorkloadSmall {
		return Workset{}, false
	}
	var work Workset
	switch class {
	case adjudication.WorkloadQuantityNoParams, adjudication.WorkloadSmall:
		work = r.callPolicy.Small
	case adjudication.WorkloadDynamic:
		work = r.callPolicy.Dynamic
	case adjudication.WorkloadHeavy:
		work = r.callPolicy.Heavy
	default:
		return Workset{}, false
	}
	return work, work != (Workset{})
}

func quantityWorksetBytes(work QuantityWorkset, members int) (uint64, error) {
	if members <= 0 || work.FixedBytes == 0 || work.PerMemberBytes == 0 {
		return 0, fmt.Errorf("runtime: quantity workset requires members and positive fixed/member costs: %w", rpc.ErrInvalidRequest)
	}
	count := uint64(members)
	if work.PerMemberBytes > math.MaxUint64/count {
		return 0, fmt.Errorf("runtime: quantity member workset overflows: %w", rpc.ErrInvalidRequest)
	}
	variable := count * work.PerMemberBytes
	if work.FixedBytes > math.MaxUint64-variable {
		return 0, fmt.Errorf("runtime: quantity total workset overflows: %w", rpc.ErrInvalidRequest)
	}
	return work.FixedBytes + variable, nil
}

// minimumCallMemoryBaseline rejects plainly insufficient explicit baselines.
// It derives only known structural shells from the target build's type sizes
// and configured topology/cardinality. It is not an allocation or RSS bound:
// map buckets, allocator rounding, contexts, channels, runtime timers, source
// strings, control-message storage and other backing objects need additional
// audited allowance in BaselineBytes. This minimum never becomes a default.
func minimumCallMemoryBaseline(policy CallMemoryPolicy, members int) (uint64, error) {
	if members <= 0 || policy.MaxCalls <= 0 || policy.ProcessingSlots <= 0 || policy.MaxWaiters < 0 || policy.MaxResidents < 0 {
		return 0, fmt.Errorf("runtime: baseline requires valid topology and metadata bounds: %w", rpc.ErrInvalidRequest)
	}
	var total uint64
	add := func(count int, sizes ...uintptr) error {
		for _, size := range sizes {
			unit := uint64(size)
			if unit != 0 && uint64(count) > math.MaxUint64/unit {
				return fmt.Errorf("runtime: baseline metadata multiplication overflows: %w", rpc.ErrInvalidRequest)
			}
			amount := uint64(count) * unit
			if amount > math.MaxUint64-total {
				return fmt.Errorf("runtime: baseline metadata sum overflows: %w", rpc.ErrInvalidRequest)
			}
			total += amount
		}
		return nil
	}
	var source *pool.Source
	var resident *ResidentReservation
	// Fixed owner shells. Their separately allocated backing is not hidden in
	// these sizes, even when a shell contains a map, channel or slice header.
	if err := add(1, unsafe.Sizeof(Runtime{}), unsafe.Sizeof(CallMemoryPolicy{}), unsafe.Sizeof(memoryBudget{}), unsafe.Sizeof(processingGate{}), unsafe.Sizeof(pool.Pool{})); err != nil {
		return 0, err
	}
	// One Source and source-slice pointer per member, plus byID key/value
	// payload. Source text and map-table overhead remain explicit allowances.
	if err := add(members, unsafe.Sizeof(pool.Source{}), unsafe.Sizeof(source), unsafe.Sizeof(""), unsafe.Sizeof(source)); err != nil {
		return 0, err
	}
	// A Sync session shell is allocated after entry admission but before R.
	// Its later pending/active child belongs to the already-owned resident.
	if err := add(policy.MaxCalls, unsafe.Sizeof(CallReservation{}), unsafe.Sizeof(memoryLease{}), unsafe.Sizeof(transactionSession{}), unsafe.Sizeof(subscriptionResources{}), unsafe.Sizeof(subscriptionSetup{}), unsafe.Sizeof(AdapterSubscriptionSetup{})); err != nil {
		return 0, err
	}
	if err := add(policy.MaxWaiters, unsafe.Sizeof(list.Element{}), unsafe.Sizeof(time.Timer{})); err != nil {
		return 0, err
	}
	// One root may process multiple source replies concurrently. Each of D
	// active slots has its own release control; empty channel elements have
	// no per-slot payload bytes of their own.
	if err := add(policy.ProcessingSlots, unsafe.Sizeof(sync.Once{})); err != nil {
		return 0, err
	}
	if err := add(policy.MaxResidents, unsafe.Sizeof(ResidentReservation{}), unsafe.Sizeof(resident), unsafe.Sizeof(residentState{})); err != nil {
		return 0, err
	}
	return total, nil
}
