package runtime

import (
	"context"
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/codermaybe/ethguard/internal/jsonsafe"
	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/internal/rpccall/read"
	"github.com/codermaybe/ethguard/internal/sources/pool"
	"github.com/codermaybe/ethguard/rpc"
)

// CallMemoryPolicy is an explicit internal experiment policy. It has no
// defaults and is not part of the public Client configuration. The amounts
// admit controlled working sets; they do not measure actual heap or RSS bytes.
type CallMemoryPolicy struct {
	CapacityBytes uint64
	MaxCalls      int
	MaxWaiters    int
	WaitTimeout   time.Duration
	Quantity      QuantityWorkset
}

// QuantityWorkset covers the complete no-parameter quantity call, including N
// received envelopes, identity probes, processing, errors and typed delivery.
// Its coefficients are supplied together with the audited receive ceilings;
// this slice does not select or calibrate a production default.
type QuantityWorkset struct {
	ResponseLimit         int64
	IdentityResponseLimit int64
	FixedBytes            uint64
	PerMemberBytes        uint64
}

// CallEntry distinguishes the public root's execution shape. A method name by
// itself is not a reservation and cannot opt a generic call into this slice.
type CallEntry uint8

const (
	CallEntryUnsupported CallEntry = iota
	CallEntryNativeQuantity
)

// CallReservation is owned by one client execution until typed delivery and
// cleanup finish. Fields are private: only successful BeginCall creates a live
// reservation. The one read consumes its receive limits, never its ownership.
// A reservation must not be copied or released while its root still runs.
type CallReservation struct {
	owner    *Runtime
	lease    *memoryLease
	method   string
	limits   read.ReceiveLimits
	consumed bool // protected by lease.budget.mu
}

// CallMemoryUsage is an internal observation of reserved amounts, not an
// estimate of currently live Go allocations.
type CallMemoryUsage struct {
	ReservedBytes, PeakReservedBytes uint64
	Entries, Waiters                 int
	Closed                           bool
}

var errCallMemoryUnsupported = fmt.Errorf("runtime: call shape is not supported by the internal memory policy: %w", rpc.ErrInvalidRequest)
var errCallReservation = fmt.Errorf("runtime: call requires its own live unused reservation: %w", rpc.ErrInvalidRequest)

func (r *Runtime) initCallMemory(policy *CallMemoryPolicy) error {
	if policy == nil {
		return nil
	}
	owned := *policy
	limits := owned.Quantity
	if limits.ResponseLimit <= 0 || limits.ResponseLimit > jsonsafe.MaxBodyBytes || limits.IdentityResponseLimit <= 0 || limits.IdentityResponseLimit > jsonsafe.MaxBodyBytes {
		return fmt.Errorf("runtime: memory policy requires positive response ceilings within %d bytes: %w", jsonsafe.MaxBodyBytes, rpc.ErrInvalidRequest)
	}
	amount, err := quantityWorksetBytes(limits, r.pool.Len())
	if err != nil {
		return err
	}
	if amount > owned.CapacityBytes {
		return fmt.Errorf("runtime: memory policy capacity %d is smaller than minimum call reservation %d: %w", owned.CapacityBytes, amount, rpc.ErrInvalidRequest)
	}
	budget, err := newMemoryBudget(memoryBudgetLimits{
		callBytes: owned.CapacityBytes, callEntries: owned.MaxCalls,
		callWaiters: owned.MaxWaiters, callWaitTimeout: owned.WaitTimeout,
	})
	if err != nil {
		return fmt.Errorf("runtime: invalid call memory policy: %w: %w", err, rpc.ErrInvalidRequest)
	}
	r.callPolicy, r.callMemory = &owned, budget
	return nil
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

// CallMemoryEnabled reports whether this runtime uses the explicit internal
// experiment. Ordinary construction leaves the policy absent.
func (r *Runtime) CallMemoryEnabled() bool { return r.callMemory != nil }

// BeginCall checks the root and method declaration and the entire fleet before
// waiting for a whole-call reservation. A rejection carries only fixed N/Q and
// its reason; it does not allocate source snapshots or pretend a request was
// prepared. Ordinary mode returns a nil reservation and no rejection.
func (r *Runtime) BeginCall(ctx context.Context, entry CallEntry, method string) (*CallReservation, rpc.Decision, error) {
	if r.callMemory == nil {
		return nil, rpc.Decision{}, nil
	}
	if err := ctx.Err(); err != nil {
		return nil, r.callRejection(err), err
	}
	plan, ok := r.plans[method]
	if entry != CallEntryNativeQuantity || !ok || plan.Workload != adjudication.WorkloadQuantityNoParams {
		return nil, r.callRejection(errCallMemoryUnsupported), errCallMemoryUnsupported
	}
	limits := r.callPolicy.Quantity
	if err := r.pool.CheckBoundedRead(limits.ResponseLimit, limits.IdentityResponseLimit); err != nil {
		return nil, r.callRejection(err), err
	}
	amount, err := quantityWorksetBytes(limits, r.pool.Len())
	if err != nil {
		return nil, r.callRejection(err), err
	}
	lease, err := r.callMemory.AcquireCall(ctx, amount)
	if err != nil {
		if errors.Is(err, errMemoryBudgetClosed) {
			err = pool.ErrClosed
		}
		return nil, r.callRejection(err), err
	}
	return &CallReservation{
		owner: r, lease: lease, method: method,
		limits: read.ReceiveLimits{ResponseLimit: limits.ResponseLimit, IdentityResponseLimit: limits.IdentityResponseLimit},
	}, rpc.Decision{}, nil
}

func (r *Runtime) callRejection(err error) rpc.Decision {
	n := r.pool.Len()
	reason := rpc.ReasonUnassessed
	if errors.Is(err, rpc.ErrMemoryBudget) {
		reason = rpc.ReasonResourceLimit
	}
	return rpc.Decision{Status: rpc.Unknown, Adjudication: rpc.Adjudication{Basis: n, Required: r.corroboration.Required(n), Reason: reason}}
}

func (r *Runtime) consumeCall(ctx context.Context, req rpc.Request, reservation *CallReservation) (read.ReceiveLimits, error) {
	if r.callMemory == nil {
		if reservation != nil {
			return read.ReceiveLimits{}, errCallReservation
		}
		return read.ReceiveLimits{}, nil
	}
	if reservation == nil || reservation.owner != r || reservation.lease == nil || reservation.lease.budget != r.callMemory {
		return read.ReceiveLimits{}, errCallReservation
	}
	budget := r.callMemory
	budget.mu.Lock()
	defer budget.mu.Unlock()
	if err := budget.admissionErrorLocked(ctx); err != nil {
		if errors.Is(err, errMemoryBudgetClosed) {
			err = pool.ErrClosed
		}
		return read.ReceiveLimits{}, err
	}
	plan, ok := r.plans[req.Method]
	if reservation.lease.released || reservation.consumed || req.Method != reservation.method || len(req.Params) != 0 || !ok || plan.Workload != adjudication.WorkloadQuantityNoParams {
		return read.ReceiveLimits{}, errCallReservation
	}
	reservation.consumed = true
	return reservation.limits, nil
}

// Release returns the whole reservation after the owning execution exits.
// Nil is the ordinary-mode scope. It is safe to release more than once.
func (s *CallReservation) Release() {
	if s != nil && s.lease != nil {
		s.lease.Release()
	}
}

func (r *Runtime) CallMemoryUsage() CallMemoryUsage {
	if r.callMemory == nil {
		return CallMemoryUsage{}
	}
	s := r.callMemory.snapshot()
	return CallMemoryUsage{ReservedBytes: s.used, PeakReservedBytes: s.peak, Entries: s.entries, Waiters: s.waiters, Closed: s.closed}
}
