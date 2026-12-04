package runtime

import (
	"context"
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/codermaybe/ethguard/internal/jsonsafe"
	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/internal/rpccall/methods"
	"github.com/codermaybe/ethguard/internal/rpccall/read"
	"github.com/codermaybe/ethguard/internal/rpccall/sourcecapture"
	"github.com/codermaybe/ethguard/internal/sources/pool"
	"github.com/codermaybe/ethguard/rpc"
)

// CallMemoryPolicy is an explicit internal experiment policy. It has no
// defaults and is not part of the public Client configuration. The amounts
// admit controlled working sets; they do not measure actual heap or RSS bytes.
type CallMemoryPolicy struct {
	// CapacityBytes is the single controlled total. BaselineBytes and
	// EvidenceBytes are deducted at construction and never lent to calls.
	// The optional amounts remain explicit; no production baseline is inferred.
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
	CallEntryNativeRead
	CallEntryGenericRead
	CallEntryAnchor
	CallEntryRawSample
	CallEntryBroadcast
	CallEntryTransactionSync
)

// CallReservation is owned by one client execution from entry admission until
// typed delivery and cleanup finish. BeginCallEntry creates an entry-only
// reservation; AwaitAdmission must obtain all bytes before any work consumes
// it. The one read consumes its receive limits, never its ownership. A
// reservation must not be copied or released while its root still runs.
type CallReservation struct {
	owner               *Runtime
	lease               *memoryLease
	method              string
	entry               CallEntry
	limits              read.ReceiveLimits
	collector           *sourcecapture.Capture // exact root-owned evidence grant; protected by lease.budget.mu
	consumed            bool                   // protected by lease.budget.mu
	checked             bool                   // original native input was bounded before conversion
	legacy              bool                   // only the old no-parameter quantity policy uses the old checks
	evidenceGenerations uint8                  // immutable: native 3, built-in adapter 4; zero is legacy native
	session             *transactionSession    // Sync root identity; immutable after construction
	round               *transactionRound      // nil on the root; fresh exact child identity
}

// CallMemoryUsage is an internal observation of reserved amounts, not an
// estimate of currently live Go allocations. ReservedBytes describes A;
// CallCapacityBytes is C-B-E-R before subtracting A in enforcement, zero in
// observation. TotalReservedBytes is B+max(Edecl,Eactual)+R+A: optional live
// evidence is never charged twice. Close retains the fixed B/E charges.
type CallMemoryUsage struct {
	ReservedBytes, PeakReservedBytes uint64
	CapacityBytes, BaselineBytes     uint64
	EvidenceCapacityBytes            uint64
	EvidenceReservedBytes            uint64
	ResidentReservedBytes            uint64
	CallCapacityBytes                uint64
	TotalReservedBytes               uint64
	Entries, Waiters                 int
	Residents                        int
	Closed                           bool
}

var errCallMemoryUnsupported = fmt.Errorf("runtime: call shape is not supported by the internal memory policy: %w", rpc.ErrInvalidRequest)
var errCallReservation = fmt.Errorf("runtime: call requires its own live unused reservation: %w", rpc.ErrInvalidRequest)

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

// CallMemoryEnabled reports whether this runtime uses the explicit internal
// enforcement mode. An observation ledger never grants execution rights.
func (r *Runtime) CallMemoryEnabled() bool {
	return r != nil && r.callMemory != nil && r.callMemory.mode == memoryEnforce
}

// BeginCall checks the root and method declaration and the entire fleet before
// waiting for a whole-call reservation. A rejection carries only fixed N/Q and
// its reason; it does not allocate source snapshots or pretend a request was
// prepared. Ordinary mode returns a nil reservation and no rejection.
func (r *Runtime) BeginCall(ctx context.Context, entry CallEntry, method string) (*CallReservation, rpc.Decision, error) {
	reservation, decision, err := r.BeginCallEntry(ctx, entry, method)
	if err != nil || reservation == nil {
		return reservation, decision, err
	}
	admitted := false
	defer func() {
		if !admitted {
			reservation.Release()
		}
	}()
	if decision, err := reservation.AwaitAdmission(ctx); err != nil {
		return nil, decision, err
	}
	admitted = true
	return reservation, rpc.Decision{}, nil
}

// BeginCallEntry performs the bounded declaration/capability checks and claims
// one entry without waiting or reserving bytes. The client attaches its owner
// cancellation before calling AwaitAdmission, so every visible waiter has an
// owner and the number of such registrations is bounded by the same entries.
func (r *Runtime) BeginCallEntry(ctx context.Context, entry CallEntry, method string) (*CallReservation, rpc.Decision, error) {
	return r.beginCallEntry(ctx, entry, method, 0)
}

func (r *Runtime) beginCallEntry(ctx context.Context, entry CallEntry, method string, adapter AdapterOutput) (*CallReservation, rpc.Decision, error) {
	if !r.CallMemoryEnabled() {
		return nil, rpc.Decision{}, nil
	}
	if err := ctx.Err(); err != nil {
		return nil, r.callRejection(err), err
	}
	if entry == CallEntryTransactionSync {
		return r.beginTransactionSession(ctx, method, adapter != 0)
	}
	work, legacy, err := r.entryWorkset(entry, method)
	if err != nil {
		return nil, r.callRejection(err), err
	}
	if adapter != 0 && legacy {
		return nil, r.callRejection(errCallMemoryUnsupported), errCallMemoryUnsupported
	}
	limits := work.Limits
	if err := r.pool.CheckBoundedRead(limits.ResponseLimit, limits.IdentityResponseLimit, limits.ReferenceResponseLimit, limits.DependencyResponseLimit); err != nil {
		return nil, r.callRejection(err), err
	}
	amount, err := worksetBytes(work, r.pool.Len())
	if err != nil {
		return nil, r.callRejection(err), err
	}
	if entry == CallEntryRawSample {
		minimum, err := rawSampleMinimumBytes(limits, r.pool.Len())
		if err != nil {
			return nil, r.callRejection(err), err
		}
		if amount < minimum {
			r.recordMemoryShapeRejection()
			err := fmt.Errorf("runtime: Heavy workset is below the raw sample minimum: %w", rpc.ErrMemoryBudget)
			return nil, r.callRejection(err), err
		}
	}
	if entry == CallEntryBroadcast {
		minimum, err := writeMinimumBytes(limits, r.pool.Len())
		if err != nil {
			return nil, r.callRejection(err), err
		}
		if amount < minimum {
			r.recordMemoryShapeRejection()
			err := fmt.Errorf("runtime: Heavy workset is below the broadcast minimum: %w", rpc.ErrMemoryBudget)
			return nil, r.callRejection(err), err
		}
	}
	generations := uint8(3)
	if adapter != 0 {
		amount, err = adapterCallBytes(amount, limits, method, adapter)
		if err != nil {
			return nil, r.callRejection(err), err
		}
		generations = 4
	}
	lease, err := r.callMemory.AcquireEntry(ctx, amount)
	if err != nil {
		if errors.Is(err, errMemoryBudgetClosed) {
			err = pool.ErrClosed
		}
		return nil, r.callRejection(err), err
	}
	return &CallReservation{
		owner: r, lease: lease, method: method, entry: entry,
		limits: limits, legacy: legacy, evidenceGenerations: generations,
	}, rpc.Decision{}, nil
}

func (r *Runtime) entryWorkset(entry CallEntry, method string) (Workset, bool, error) {
	switch entry {
	case CallEntryBroadcast:
		if method == methods.MethodSendRawTransaction && !r.callPolicy.legacyQuantity && r.callPolicy.Heavy != (Workset{}) {
			return r.callPolicy.Heavy, false, nil
		}
	case CallEntryAnchor:
		if method == "" && !r.callPolicy.legacyQuantity && r.callPolicy.Small != (Workset{}) {
			return r.callPolicy.Small, false, nil
		}
	case CallEntryRawSample:
		work := r.callPolicy.Heavy
		if work != (Workset{}) {
			// No method lookup or scan precedes admission. Do not retain an
			// arbitrarily large caller string even in an entry-only lease.
			if int64(len(method)) > work.Limits.Request.MaxBytes {
				return Workset{}, false, fmt.Errorf("runtime: raw method length %d exceeds request bounds: %w", len(method), rpc.ErrMemoryBudget)
			}
			return work, false, nil
		}
	case CallEntryNativeRead, CallEntryNativeQuantity, CallEntryGenericRead:
		if entry == CallEntryGenericRead {
			if err := r.checkReadMethod(method); err != nil {
				return Workset{}, false, err
			}
			if r.callPolicy.legacyQuantity {
				return Workset{}, false, errCallMemoryUnsupported
			}
		}
		plan, ok := r.plans[method]
		if ok && (entry != CallEntryNativeQuantity || plan.Workload == adjudication.WorkloadQuantityNoParams) {
			if work, supported := r.methodWorkset(plan.Workload); supported {
				return work, r.callPolicy.legacyQuantity && plan.Workload == adjudication.WorkloadQuantityNoParams, nil
			}
		}
	}
	return Workset{}, false, errCallMemoryUnsupported
}

// AwaitAdmission obtains the complete byte amount exactly once. Failure leaves
// the entry with its existing owner, which releases it after context cleanup.
// Nil is the ordinary-mode scope and needs no admission.
func (s *CallReservation) AwaitAdmission(ctx context.Context) (rpc.Decision, error) {
	if s == nil {
		return rpc.Decision{}, nil
	}
	if s.owner == nil || s.lease == nil || !s.owner.CallMemoryEnabled() || s.lease.budget != s.owner.callMemory {
		return rpc.Decision{}, errCallReservation
	}
	if s.session != nil {
		return s.awaitTransactionAdmission(ctx)
	}
	if err := s.lease.AwaitAdmission(ctx); err != nil {
		if errors.Is(err, errMemoryBudgetClosed) {
			err = pool.ErrClosed
		}
		return s.owner.callRejection(err), err
	}
	return rpc.Decision{}, nil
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
	return r.consumeEntry(ctx, req, reservation, CallEntryNativeRead)
}

// consumeEntry authorizes an explicit execution shape under the same ledger
// lock that owns admission and one-shot consumption. Raw Sample and Broadcast
// perform their mandatory input check after this gate, before any snapshot.
func (r *Runtime) consumeEntry(ctx context.Context, req rpc.Request, reservation *CallReservation, entry CallEntry) (read.ReceiveLimits, error) {
	if !r.CallMemoryEnabled() {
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
	kindMatches := reservation.entry == entry || entry == CallEntryNativeRead && reservation.entry == CallEntryNativeQuantity
	checksOwnInput := entry == CallEntryRawSample || entry == CallEntryBroadcast
	if !reservation.callActiveLocked() || reservation.consumed || !kindMatches || req.Method != reservation.method || reservation.legacy && len(req.Params) != 0 || !reservation.legacy && !reservation.checked && !checksOwnInput {
		return read.ReceiveLimits{}, errCallReservation
	}
	if entry == CallEntryNativeRead || entry == CallEntryGenericRead {
		plan, ok := r.plans[req.Method]
		if !ok || reservation.legacy && plan.Workload != adjudication.WorkloadQuantityNoParams {
			return read.ReceiveLimits{}, errCallReservation
		}
	}
	if entry == CallEntryRawSample && reservation.collector != nil {
		return read.ReceiveLimits{}, errCallReservation
	}
	if sourcecapture.CollectorFromContext(ctx) != reservation.collector {
		return read.ReceiveLimits{}, errCallReservation
	}
	limits := reservation.limits
	limits.EvidenceCollector = reservation.collector
	reservation.consumed = true
	return limits, nil
}

// CheckInput examines the borrowed native inputs before any library conversion
// or copy. It never serializes or upgrades the reservation. Auxiliary values
// share the same request bounds, but do not change method argument positions.
func (s *CallReservation) CheckInput(method string, params []any, auxiliary ...any) (rpc.Decision, error) {
	if s == nil {
		return rpc.Decision{}, nil
	}
	if s.lease == nil || s.owner == nil || !s.owner.CallMemoryEnabled() || s.lease.budget != s.owner.callMemory {
		return rpc.Decision{}, errCallReservation
	}
	b := s.lease.budget
	b.mu.Lock()
	invalid := !s.callActiveLocked() || s.consumed || method != s.method
	b.mu.Unlock()
	if invalid {
		return s.owner.callRejection(errCallReservation), errCallReservation
	}
	if s.legacy {
		if len(params) != 0 || len(auxiliary) != 0 {
			return s.owner.callRejection(errCallReservation), errCallReservation
		}
		return rpc.Decision{}, nil
	}
	var err error
	switch s.entry {
	case CallEntryBroadcast:
		if len(params) != 1 || len(auxiliary) != 0 {
			err = errCallReservation
		} else if raw, ok := params[0].([]byte); !ok {
			err = errCallReservation
		} else {
			err = checkWriteInput(raw, s.limits.Request)
		}
	case CallEntryNativeRead, CallEntryNativeQuantity, CallEntryGenericRead:
		_, err = methods.CheckWorkloadInput(method, params, s.limits.Request, auxiliary...)
	case CallEntryAnchor:
		if len(auxiliary) != 0 || len(params) != 1 {
			err = errCallReservation
		} else {
			tag, ok := params[0].(string)
			if !ok {
				err = errCallReservation
			} else if len(tag) > len("finalized") {
				err = fmt.Errorf("runtime: anchor tag length %d is not an anchorable moving tag: %w", len(tag), rpc.ErrInvalidRequest)
			} else {
				_, err = adjudication.CheckRequestInput(params, s.limits.Request)
			}
		}
	case CallEntryRawSample:
		var request adjudication.RequestLimits
		request, err = rawSampleRequestLimits(method, s.limits.Request)
		if err == nil && len(auxiliary) != 0 {
			err = errCallReservation
		}
		if err == nil {
			_, err = adjudication.CheckRequestInput(params, request)
		}
	default:
		err = errCallReservation
	}
	if err != nil {
		if errors.Is(err, rpc.ErrMemoryBudget) {
			s.owner.recordMemoryShapeRejection()
		}
		return s.owner.callRejection(err), err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if !s.callActiveLocked() || s.consumed {
		return s.owner.callRejection(errCallReservation), errCallReservation
	}
	s.checked = true
	return rpc.Decision{}, nil
}

// TryReserveEvidence attempts optional evidence only after mandatory call
// admission. There is one attempt per root, including an unsuccessful attempt.
// Insufficient optional capacity is not a business failure. The amount covers
// retained evidence and its delivery overlap until the root's final Release.
func (s *CallReservation) TryReserveEvidence(bytes uint64) (bool, error) {
	if s == nil || s.owner == nil || s.lease == nil || !s.owner.CallMemoryEnabled() || s.lease.budget != s.owner.callMemory {
		return false, errCallReservation
	}
	b := s.lease.budget
	b.mu.Lock()
	defer b.mu.Unlock()
	return s.tryReserveEvidenceLocked(bytes)
}

// tryReserveEvidenceLocked is shared by the raw ledger contract and the root's
// collector preparation. The caller owns the live lease's ledger mutex.
func (s *CallReservation) tryReserveEvidenceLocked(bytes uint64) (bool, error) {
	l, b := s.lease, s.lease.budget
	if l.released || l.bytes == 0 || l.evidenceAttempted || bytes == 0 || s.entry == CallEntryRawSample || !s.transactionEvidenceAllowedLocked() {
		return false, errCallReservation
	}
	if b.closed {
		return false, pool.ErrClosed
	}
	l.evidenceAttempted = true
	if bytes > b.evidenceLimit-b.evidenceUsed {
		return false, nil
	}
	b.addMemoryLocked(ObservationEvidence, bytes)
	l.evidenceBytes = bytes
	return true, nil
}

// Release returns the whole reservation after the owning execution exits.
// Nil is the ordinary-mode scope. It is safe to release more than once.
func (s *CallReservation) Release() {
	if s != nil && s.lease != nil {
		if s.session != nil {
			s.releaseTransaction()
			return
		}
		b := s.lease.budget
		b.mu.Lock()
		defer b.mu.Unlock()
		s.collector = nil
		s.limits.EvidenceCollector = nil
		s.lease.releaseLocked()
	}
}

func (r *Runtime) CallMemoryUsage() CallMemoryUsage {
	if r.callMemory == nil {
		return CallMemoryUsage{}
	}
	s := r.callMemory.snapshot()
	return CallMemoryUsage{
		ReservedBytes: s.used, PeakReservedBytes: s.peak,
		CapacityBytes: s.limit, BaselineBytes: s.baseline,
		EvidenceCapacityBytes: s.evidenceLimit, EvidenceReservedBytes: s.evidenceUsed,
		ResidentReservedBytes: s.residentUsed, CallCapacityBytes: s.callCapacity,
		TotalReservedBytes: s.totalReserved,
		Entries:            s.entries, Waiters: s.waiters, Residents: s.residents, Closed: s.closed,
	}
}
