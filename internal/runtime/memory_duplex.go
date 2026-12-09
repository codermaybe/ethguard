package runtime

import (
	"context"
	"fmt"
	"math"
	"time"
	"unsafe"

	"github.com/codermaybe/ethguard/internal/jsonsafe"
	"github.com/codermaybe/ethguard/internal/sources/pool"
	"github.com/codermaybe/ethguard/internal/sources/transport"
	"github.com/codermaybe/ethguard/internal/sources/transport/ipc"
	"github.com/codermaybe/ethguard/internal/sources/transport/jsonrpc/streamrpc"
	"github.com/codermaybe/ethguard/internal/sources/transport/wss/adapters/native"
	"github.com/codermaybe/ethguard/rpc"
)

// DuplexMemoryPolicy declares controlled connection limits and residency.
// Its zero value leaves controlled duplex reads unsupported. DefaultMemoryPlan
// or an explicit internal policy supplies all fields together.
type DuplexMemoryPolicy struct {
	ReadLimit       int64
	MessageTimeout  time.Duration
	PendingMessages int
	PendingBytes    uint64
	ResidentBytes   uint64
}

func validateDuplexMemory(policy DuplexMemoryPolicy) error {
	if policy == (DuplexMemoryPolicy{}) {
		return nil
	}
	if policy.ReadLimit <= 0 || policy.ReadLimit > jsonsafe.MaxBodyBytes || policy.MessageTimeout <= 0 || policy.PendingMessages <= 0 || policy.PendingBytes == 0 || policy.ResidentBytes == 0 {
		return fmt.Errorf("runtime: duplex memory requires explicit positive read/timeout/pending/resident bounds within the JSON limit: %w", rpc.ErrInvalidRequest)
	}
	minimum, err := minimumDuplexResident(policy)
	if err != nil {
		return err
	}
	if policy.ResidentBytes < minimum {
		return fmt.Errorf("runtime: duplex resident %d is below the known buffer/metadata minimum %d: %w", policy.ResidentBytes, minimum, rpc.ErrInvalidRequest)
	}
	return nil
}

// minimumDuplexResident is a structural floor, not a calibrated heap bound.
// A fragmented read may simultaneously retain the previous assembly backing,
// the incoming frame and the replacement assembly. Each capacity is at most
// one complete-message limit, so three limits cover these known backings.
// Pre-bind notifications may coexist with that read. The physical reader also
// owns a 4096-byte bufio backing. Known owner shells and pending notification
// payload structs are included below.
// Demux/JSON temporary copies, map tables, allocator rounding, contexts and
// further connection metadata still require explicit audited allowance in
// ResidentBytes. This function must never supply a production default.
func minimumDuplexResident(policy DuplexMemoryPolicy) (uint64, error) {
	if policy.ReadLimit <= 0 || policy.PendingMessages <= 0 {
		return 0, fmt.Errorf("runtime: invalid duplex metadata bounds: %w", rpc.ErrInvalidRequest)
	}
	var total uint64
	add := func(amount uint64) error {
		if amount > math.MaxUint64-total {
			return fmt.Errorf("runtime: duplex resident minimum overflows: %w", rpc.ErrInvalidRequest)
		}
		total += amount
		return nil
	}
	message := uint64(policy.ReadLimit)
	if message > math.MaxUint64/3 {
		return 0, fmt.Errorf("runtime: duplex message overlap overflows: %w", rpc.ErrInvalidRequest)
	}
	for _, amount := range []uint64{
		3 * message, policy.PendingBytes, 4096,
		uint64(unsafe.Sizeof(streamrpc.Transport{})),
		uint64(max(unsafe.Sizeof(native.Conn{}), unsafe.Sizeof(ipc.Conn{}))),
	} {
		if err := add(amount); err != nil {
			return 0, err
		}
	}
	unit := uint64(unsafe.Sizeof(transport.Notification{}))
	if uint64(policy.PendingMessages) > math.MaxUint64/unit {
		return 0, fmt.Errorf("runtime: pending notification metadata overflows: %w", rpc.ErrInvalidRequest)
	}
	if err := add(uint64(policy.PendingMessages) * unit); err != nil {
		return 0, err
	}
	return total, nil
}

// duplexResidentBytes counts the three assembly buffers in the floor once,
// allowing one further message backing and twice the remaining metadata.
// Observe and enforce differ in transport caps, not in this accounting model.
func duplexResidentBytes(policy DuplexMemoryPolicy) (uint64, error) {
	minimum, err := minimumDuplexResident(policy)
	if err != nil {
		return 0, err
	}
	message := uint64(policy.ReadLimit)
	structure := minimum - 3*message
	a := memoryArithmetic{}
	amount := a.add(a.mul(2, structure), a.mul(4, message), 256<<10)
	if a.overflow {
		return 0, memoryPlanError()
	}
	return amount, nil
}

// attachConnectionMemory runs before Build publishes the runtime. It acquires
// the complete fixed duplex fleet without dialing, then atomically transfers
// release ownership to pool. A failed construction returns every acquired R.
func (r *Runtime) attachConnectionMemory() error {
	if !r.CallMemoryEnabled() || r.callPolicy == nil || r.callPolicy.Duplex == (DuplexMemoryPolicy{}) {
		return nil
	}
	policy := r.callPolicy.Duplex
	sources := r.pool.Sources()
	owners := make([]pool.ConnectionOwner, 0, len(sources))
	attached := false
	defer func() {
		if !attached {
			for _, owner := range owners {
				owner.Release()
			}
		}
	}()
	for _, source := range sources {
		limit := source.ConnectionReadLimit()
		if limit <= 0 {
			continue
		}
		if limit != policy.ReadLimit {
			return fmt.Errorf("runtime: duplex source ceiling %d differs from configured %d: %w", limit, policy.ReadLimit, rpc.ErrInvalidRequest)
		}
		owner, err := r.TryAcquireResident(context.Background(), policy.ResidentBytes, 0)
		if err != nil {
			return fmt.Errorf("runtime: fixed duplex fleet cannot fit resident and basic call capacity: %w", err)
		}
		owners = append(owners, pool.ConnectionOwner{SourceID: source.ID(), Release: owner.Release})
	}
	if err := r.pool.AttachConnectionOwners(owners); err != nil {
		return err
	}
	attached = true
	return nil
}
