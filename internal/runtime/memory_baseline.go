package runtime

import (
	"container/list"
	"fmt"
	"math"
	"sync"
	"time"
	"unsafe"

	"github.com/codermaybe/ethguard/internal/sources/pool"
	"github.com/codermaybe/ethguard/rpc"
)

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
