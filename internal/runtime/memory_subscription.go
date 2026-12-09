package runtime

import (
	"context"
	"errors"
	"fmt"
	"math"
	"sync"
	"time"
	"unsafe"

	"github.com/codermaybe/ethguard/internal/jsonsafe"
	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/internal/rpccall/read"
	"github.com/codermaybe/ethguard/internal/sources/pool"
	"github.com/codermaybe/ethguard/internal/sources/transport"
	sub "github.com/codermaybe/ethguard/internal/subscription"
	"github.com/codermaybe/ethguard/rpc"
)

// SubscriptionResources supplies the same total ledger and processing gate to
// subscription work. No credential or budget is transported through context.
func (r *Runtime) SubscriptionResources() sub.Resources {
	if !r.CallMemoryEnabled() {
		return nil
	}
	return &subscriptionResources{owner: r}
}

type subscriptionResources struct {
	owner *Runtime
	setup *subscriptionSetup
}

type subscriptionSetup struct {
	mu            sync.Mutex
	lease         *memoryLease
	maxRound      uint64
	inputRequired bool
	inputStarted  bool
	inputPrepared bool
	processing    bool
	adapter       *AdapterSubscriptionSetup
	finished      bool
}

// BeginSubscriptionSetup claims a finite entry before client status, bridge
// ownership or source snapshots are allocated. Resident admission transfers
// that entry to the stream owner before any producer starts; it holds no A.
func (r *Runtime) BeginSubscriptionSetup(ctx context.Context, policy sub.HeadSubscriptionPolicy) (sub.Resources, func(), error) {
	if !r.CallMemoryEnabled() {
		return nil, func() {}, nil
	}
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	amount, err := r.headSubscriptionSetupAmount(policy)
	if err != nil {
		return nil, nil, err
	}
	return r.beginSubscriptionSetup(ctx, amount, false)
}

func (r *Runtime) headSubscriptionSetupAmount(policy sub.HeadSubscriptionPolicy) (uint64, error) {
	spec, err := sub.HeadResourceSpec(policy.MaxMessageBytes)
	if err != nil {
		return 0, fmt.Errorf("runtime: invalid subscription message bound: %w", rpc.ErrInvalidRequest)
	}
	work, err := r.prepareSubscriptionRound(spec)
	if err != nil {
		return 0, err
	}
	control, err := r.prepareSubscriptionRound(sub.RoundSpec{Kind: sub.RoundControl})
	if err != nil {
		return 0, err
	}
	return max(work.Bytes(), control.Bytes()), nil
}

// Recovery owns request preparation, its wire copies and one delivered raw
// response. Reader assembly and Head decoding already belong to residency.
func subscriptionRecoveryBytes(requestBytes, requestItems, responseBytes uint64) (uint64, error) {
	a := memoryArithmetic{}
	prepare := a.add(a.mul(4, requestBytes), a.mul(64, requestItems))
	shells := a.add(uint64(unsafe.Sizeof(pool.Emission{})), uint64(unsafe.Sizeof(rpc.Observation{})), a.mul(2, uint64(unsafe.Sizeof(rpc.RPCError{}))))
	amount := a.add(prepare, a.mul(2, a.add(requestBytes, 96)), responseBytes, shells, 64<<10)
	if a.overflow {
		return 0, memoryPlanError()
	}
	return amount, nil
}

// BeginContentSubscriptionSetup uses the subscription package's scalar specs
// for every later round. The same entry also covers filter preparation; the
// explicit Heavy workset declares native input freezing and its overlap.
func (r *Runtime) BeginContentSubscriptionSetup(ctx context.Context, policy sub.HeadSubscriptionPolicy, maxResponseBytes uint64) (sub.Resources, func(), error) {
	if !r.CallMemoryEnabled() {
		return nil, func() {}, nil
	}
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	amount, err := r.contentSubscriptionSetupAmount(policy, maxResponseBytes)
	if err != nil {
		return nil, nil, err
	}
	return r.beginSubscriptionSetup(ctx, amount, true)
}

func (r *Runtime) contentSubscriptionSetupAmount(policy sub.HeadSubscriptionPolicy, maxResponseBytes uint64) (uint64, error) {
	specs, err := sub.ContentResourceSpecs(policy.MaxMessageBytes, maxResponseBytes, r.pool.Len())
	if err != nil {
		return 0, err
	}
	amount, err := worksetBytes(r.callPolicy.Heavy, r.pool.Len())
	if err != nil {
		return 0, err
	}
	for _, spec := range [...]sub.RoundSpec{specs.Head, specs.Fetch, specs.Header, specs.Resolve, {Kind: sub.RoundControl}} {
		prepared, err := r.prepareSubscriptionRound(spec)
		if err != nil {
			return 0, err
		}
		amount = max(amount, prepared.Bytes())
	}
	return amount, nil
}

func (r *Runtime) beginSubscriptionSetup(ctx context.Context, amount uint64, inputRequired bool) (sub.Resources, func(), error) {
	lease, err := r.callMemory.AcquireEntry(ctx, amount)
	if err != nil {
		return nil, nil, residentAdmissionError(err)
	}
	resources := &subscriptionResources{owner: r, setup: &subscriptionSetup{lease: lease, maxRound: amount, inputRequired: inputRequired}}
	return resources, resources.setup.finish, nil
}

func (s *subscriptionSetup) finish() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.finished {
		s.finished = true
		s.lease.Release()
	}
}

type preparedSubscriptionRound struct {
	owner        *Runtime
	kind         sub.RoundKind
	bytes        uint64
	controlBytes uint64
	limits       read.ReceiveLimits
	control      transport.SubscriptionCallLimits
}

type subscriptionRound struct {
	prepared *preparedSubscriptionRound
	lease    *memoryLease
	scopes   subscriptionAdmission
}

// subscriptionAdmission is evaluated only while the common byte ledger is
// locked. The returned error records the cause at the removal/admission cut.
type subscriptionAdmission struct{ life, parent, request context.Context }

func subscriptionContextError(ctx context.Context) error {
	if ctx == nil {
		return nil
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if deadline, ok := ctx.Deadline(); ok && !time.Now().Before(deadline) {
		return context.DeadlineExceeded
	}
	return nil
}

func (s *subscriptionAdmission) cancellation() error {
	if s == nil {
		return nil
	}
	for _, candidate := range []struct {
		ctx    context.Context
		reason sub.AdmissionReason
	}{{s.life, sub.AdmissionLifecycle}, {s.parent, sub.AdmissionParent}, {s.request, sub.AdmissionRequest}} {
		if err := subscriptionContextError(candidate.ctx); err != nil {
			return &sub.AdmissionFailure{Reason: candidate.reason, Cause: err}
		}
	}
	return nil
}

func (s *subscriptionAdmission) commit(err error) error {
	if s == nil || err == nil {
		return err
	}
	if canceled := s.cancellation(); canceled != nil {
		return canceled
	}
	if errors.Is(err, errMemoryBudgetClosed) {
		return &sub.AdmissionFailure{Reason: sub.AdmissionLifecycle, Cause: pool.ErrClosed}
	}
	var committed *sub.AdmissionFailure
	if errors.As(err, &committed) {
		return err
	}
	return &sub.AdmissionFailure{Reason: sub.AdmissionResource, Cause: err}
}

func (p *subscriptionResources) Prepare(spec sub.RoundSpec) (sub.PreparedRound, error) {
	prepared, err := p.owner.prepareSubscriptionRound(spec)
	if err != nil {
		return nil, err
	}
	return &prepared, nil
}

// PrepareInput admits the existing setup entry, bounds the borrowed native
// query and returns its processing permit for the immediately following pure
// filter compilation. The whole A remains until resident handoff or cleanup.
func (p *subscriptionResources) PrepareInput(life, setup context.Context, input any) (func(), error) {
	if p.setup == nil || life == nil || setup == nil {
		return nil, errCallReservation
	}
	s := p.setup
	s.mu.Lock()
	if s.finished || !s.inputRequired || s.inputStarted {
		s.mu.Unlock()
		return nil, errCallReservation
	}
	s.inputStarted = true
	adapter := s.adapter != nil
	s.mu.Unlock()
	scopes := subscriptionAdmission{life: life, request: setup}
	if !adapter {
		if err := s.lease.awaitAdmission(setup, &scopes); err != nil {
			return nil, err
		}
	}
	check := func(err error) error {
		b := s.lease.budget
		b.mu.Lock()
		defer b.mu.Unlock()
		if canceled := scopes.cancellation(); canceled != nil {
			return canceled
		}
		if b.closed {
			return scopes.commit(errMemoryBudgetClosed)
		}
		if s.lease.released || s.lease.bytes == 0 {
			return errCallReservation
		}
		return err
	}
	gate, ok := p.owner.processing.(interface {
		AcquireScopes(context.Context, context.Context) (func(), error)
	})
	if !ok {
		return nil, errCallReservation
	}
	processing, err := gate.AcquireScopes(setup, life)
	if err != nil {
		return nil, check(err)
	}
	if err := check(nil); err != nil {
		processing()
		return nil, err
	}
	if _, err := adjudication.CheckRequestInput([]any{input}, p.owner.callPolicy.Heavy.Limits.Request); err != nil {
		processing()
		return nil, check(err)
	}
	if err := check(nil); err != nil {
		processing()
		return nil, err
	}
	s.mu.Lock()
	if s.finished {
		s.mu.Unlock()
		processing()
		return nil, errCallReservation
	}
	s.processing = true
	s.mu.Unlock()
	return sync.OnceFunc(func() {
		processing()
		s.mu.Lock()
		s.processing, s.inputPrepared = false, true
		s.mu.Unlock()
	}), nil
}

func (r *Runtime) prepareSubscriptionRound(spec sub.RoundSpec) (preparedSubscriptionRound, error) {
	work := r.callPolicy.Heavy
	control := spec.Kind == sub.RoundControl
	if control {
		if spec.WorkingBytes != 0 || spec.ResponseLimit != 0 {
			return preparedSubscriptionRound{}, fmt.Errorf("runtime: control limits come from the explicit small workset: %w", rpc.ErrInvalidRequest)
		}
		work = r.callPolicy.Small
		spec.ResponseLimit = work.Limits.ResponseLimit
	} else if spec.Kind != sub.RoundHead && spec.Kind != sub.RoundContent {
		return preparedSubscriptionRound{}, errCallMemoryUnsupported
	}
	if work == (Workset{}) || spec.ResponseLimit <= 0 || spec.ResponseLimit > jsonsafe.MaxBodyBytes || spec.ResponseLimit > work.Limits.ResponseLimit {
		return preparedSubscriptionRound{}, fmt.Errorf("runtime: subscription requires a complete explicit workset and response ceiling: %w", rpc.ErrInvalidRequest)
	}
	response := uint64(spec.ResponseLimit)
	minimum, err := sub.RoundWorkingBytes(response)
	if err != nil {
		return preparedSubscriptionRound{}, fmt.Errorf("runtime: subscription workspace overflows: %w", rpc.ErrInvalidRequest)
	}
	if control {
		spec.WorkingBytes = minimum
	} else if spec.WorkingBytes < minimum {
		return preparedSubscriptionRound{}, fmt.Errorf("runtime: subscription workspace is below the structural allowance: %w", rpc.ErrInvalidRequest)
	}
	limits := work.Limits
	limits.ResponseLimit, limits.DependencyResponseLimit = spec.ResponseLimit, spec.ResponseLimit
	var amount uint64
	if control {
		// This capability can only set up/clean up one original newHeads
		// source, never execute a business read. Derive its complete native
		// declaration from Small's limits, not its whole-pool business costs
		// (whose fixed term may also contain unrelated HTTP headers). Explicit
		// internal policies retain all their request/receive ceilings here.
		var native read.NativeWorkset
		native, err = read.NativeWorksetBytes(work.Limits, 1, 0, 0)
		amount = native.TotalBytes
	} else {
		// A data round owns one source request, not a whole-pool business read.
		// Its processing/retained products are already covered by the working
		// allowance and stream residency; no Heavy typed/extension graph is live.
		amount, err = subscriptionRecoveryBytes(uint64(limits.Request.MaxBytes), limits.Request.MaxItems,
			uint64(max(limits.ResponseLimit, limits.IdentityResponseLimit, limits.ReferenceResponseLimit)))
	}
	if err != nil {
		return preparedSubscriptionRound{}, err
	}
	if spec.WorkingBytes > math.MaxUint64-amount {
		return preparedSubscriptionRound{}, fmt.Errorf("runtime: subscription round overflows: %w", rpc.ErrInvalidRequest)
	}
	amount += spec.WorkingBytes
	if err := r.pool.CheckSubscriptionRead(limits.ResponseLimit, limits.IdentityResponseLimit); err != nil {
		return preparedSubscriptionRound{}, err
	}
	prepared := preparedSubscriptionRound{owner: r, kind: spec.Kind, bytes: amount, limits: limits}
	if control {
		// One decoded subscription ID is retained across setup and teardown.
		// The transport rejects decoded IDs larger than S before retaining them;
		// this also handles replacement expansion of invalid UTF-8 in IPC JSON.
		if response > math.MaxUint64-amount {
			return preparedSubscriptionRound{}, fmt.Errorf("runtime: subscription control ownership overflows: %w", rpc.ErrInvalidRequest)
		}
		// Six bytes per source byte cover JSON/HTML escaping. 84 is the full
		// unsubscribe envelope with an empty string and a 20-digit uint64 ID.
		// Requiring the full envelope is conservative for Request.MaxBytes,
		// whose ordinary input scan accounts only the parameter tree.
		if response > (math.MaxUint64-84)/6 || uint64(limits.Request.MaxBytes) < response*6+84 || limits.Request.MaxItems < 1 || limits.Request.MaxDepth < 1 {
			return preparedSubscriptionRound{}, fmt.Errorf("runtime: small request bound cannot clean up every bounded subscription ID: %w", rpc.ErrInvalidRequest)
		}
		prepared.controlBytes = amount + response
		prepared.control = transport.SubscriptionCallLimits{
			SetupResponseLimit: spec.ResponseLimit, CleanupResponseLimit: spec.ResponseLimit,
			MaxIDBytes: response, MaxRequestBytes: limits.Request.MaxBytes,
		}
	}
	return prepared, nil
}

func (p *subscriptionResources) AcquireResident(ctx context.Context, bytes, maxRound uint64) (func(), error) {
	if p.setup != nil {
		p.setup.mu.Lock()
		defer p.setup.mu.Unlock()
		if p.setup.finished || p.setup.inputRequired && (!p.setup.inputPrepared || p.setup.processing) || p.setup.adapter != nil && !p.setup.adapter.inputLive() {
			return nil, fmt.Errorf("runtime: subscription setup owner is already transferred or finished: %w", rpc.ErrInvalidRequest)
		}
		maxRound = max(maxRound, p.setup.maxRound)
	}
	owner, err := p.owner.TryAcquireResident(ctx, bytes, maxRound)
	if err != nil {
		return nil, err
	}
	if p.setup != nil {
		p.setup.finished = true
		if p.setup.adapter != nil {
			p.setup.adapter.handedOff = true
		}
		p.setup.lease.Release()
	}
	return owner.Release, nil
}

func (p *preparedSubscriptionRound) Bytes() uint64        { return p.bytes }
func (p *preparedSubscriptionRound) ControlBytes() uint64 { return p.controlBytes }

func (p *preparedSubscriptionRound) BeginEntry(life, parent, request context.Context) (sub.Round, error) {
	if life == nil || parent == nil || request == nil {
		return nil, errCallReservation
	}
	scopes := subscriptionAdmission{life: life, parent: parent, request: request}
	budget := p.owner.callMemory
	// Control setup retains its original ordinary entry/queue share; a smaller
	// single-source declaration must not consume Small's reserved fast slots.
	fast := p.kind != sub.RoundControl && budget.isFast(p.bytes)
	lease, err := budget.acquireEntry(request, p.bytes, fast, &scopes)
	if err != nil {
		return nil, err
	}
	return &subscriptionRound{prepared: p, lease: lease, scopes: scopes}, nil
}

func (s *subscriptionRound) AwaitAdmission() error {
	return s.lease.awaitAdmission(s.scopes.request, &s.scopes)
}

func (s *subscriptionRound) live(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	b := s.lease.budget
	b.mu.Lock()
	defer b.mu.Unlock()
	if s.lease.released || s.lease.bytes == 0 {
		return errCallReservation
	}
	if b.closed {
		return pool.ErrClosed
	}
	return nil
}

func (s *subscriptionRound) AcquireProcessing(ctx context.Context) (func(), error) {
	if err := s.live(ctx); err != nil {
		return nil, err
	}
	release, err := s.prepared.owner.processing.Acquire(ctx)
	if err != nil {
		return nil, err
	}
	if err := s.live(ctx); err != nil {
		release()
		return nil, err
	}
	return release, nil
}

func (s *subscriptionRound) source(ctx context.Context, source sub.Source) (*pool.Source, error) {
	if err := s.live(ctx); err != nil {
		return nil, err
	}
	member, ok := source.(*pool.Source)
	if !ok || member == nil {
		return nil, fmt.Errorf("runtime: subscription round requires its original pool member: %w", rpc.ErrInvalidRequest)
	}
	actual, ok := s.prepared.owner.pool.SourceByID(member.ID())
	if !ok || actual != member {
		return nil, fmt.Errorf("runtime: subscription round cannot cross client ownership: %w", rpc.ErrInvalidRequest)
	}
	return member, nil
}

func (s *subscriptionRound) Call(ctx context.Context, source sub.Source, method string, args ...any) rpc.Response {
	failed := func(err error) rpc.Response { return rpc.Response{Exchange: rpc.Exchange{Cause: err}} }
	member, err := s.source(ctx, source)
	if err != nil {
		return failed(err)
	}
	if s.prepared.kind == sub.RoundControl {
		return failed(errCallMemoryUnsupported)
	}
	processing, err := s.AcquireProcessing(ctx)
	if err != nil {
		return failed(err)
	}
	_, err = adjudication.CheckRequestInput(args, s.prepared.limits.Request)
	processing()
	if err != nil {
		return failed(err)
	}
	return member.CallWithLimits(ctx, s.prepared.limits.ResponseLimit, s.prepared.limits.IdentityResponseLimit, method, args...)
}

func (s *subscriptionRound) Subscribe(ctx context.Context, source sub.Source, policy transport.NotificationPolicy, kind string, args ...any) (transport.Subscription, error) {
	member, err := s.source(ctx, source)
	if err != nil {
		return nil, err
	}
	if s.prepared.kind != sub.RoundControl || kind != "newHeads" || len(args) != 0 {
		return nil, errCallMemoryUnsupported
	}
	return member.SubscribeWithLimits(ctx, policy, s.prepared.control, s.prepared.limits.IdentityResponseLimit, kind, args...)
}

func (s *subscriptionRound) Release() { s.lease.Release() }
