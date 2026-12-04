package runtime

import (
	"context"
	"fmt"
	"math"
	"sync"
	"unsafe"

	sub "github.com/codermaybe/ethguard/internal/subscription"
	"github.com/codermaybe/ethguard/rpc"
)

type AdapterSubscriptionKind uint8

const (
	AdapterSubscriptionHeads AdapterSubscriptionKind = iota + 1
	AdapterSubscriptionLogs
	AdapterSubscriptionReceipts
	adapterSubscriptionResidentBytes uint64 = 256 << 20
)

var errAdapterSubscription = fmt.Errorf("runtime: adapter subscription requires its exact live owner: %w", rpc.ErrInvalidRequest)

// AdapterSubscriptionSetup is allocated under the entry metadata bound. The
// setup's complete A is distinct from its real dependent round requirement.
// After native R succeeds, the bridge R owns this shell until setup exits.
type AdapterSubscriptionSetup struct {
	self       *AdapterSubscriptionSetup
	resources  *subscriptionResources
	limits     AdapterInputLimits
	stream     *AdapterStream
	input      *AdapterLocalReservation
	prepared   bool // guarded by resources.setup.mu
	handedOff  bool // guarded by resources.setup.mu
	processing bool // guarded by resources.setup.mu
}

func (r *Runtime) BeginAdapterSubscriptionEntry(ctx context.Context, kind AdapterSubscriptionKind) (*AdapterSubscriptionSetup, error) {
	if !r.CallMemoryEnabled() || ctx == nil {
		return nil, errAdapterSubscription
	}
	var amount uint64
	var err error
	input := kind != AdapterSubscriptionHeads
	switch kind {
	case AdapterSubscriptionHeads:
		amount, err = r.headSubscriptionSetupAmount(sub.DefaultHeadSubscriptionPolicy())
	case AdapterSubscriptionLogs:
		p := sub.DefaultLogsSubscriptionPolicy()
		amount, err = r.contentSubscriptionSetupAmount(p.Head, p.MaxResponseBytes)
	case AdapterSubscriptionReceipts:
		p := sub.DefaultReceiptsSubscriptionPolicy()
		amount, err = r.contentSubscriptionSetupAmount(p.Head, p.MaxResponseBytes)
	default:
		return nil, errAdapterSubscription
	}
	if err != nil {
		return nil, err
	}
	var limits AdapterInputLimits
	var from uint64
	if input {
		request := r.callPolicy.Heavy.Limits.Request
		limits = AdapterInputLimits{request.MaxBytes, request.MaxItems, request.MaxDepth, request.MaxDependencies}
		if limits.MaxBytes <= 0 {
			return nil, errCallMemoryUnsupported
		}
		shape, sumErr := adapterAdd(uint64(limits.MaxBytes), limits.MaxItems)
		if sumErr != nil {
			return nil, sumErr
		}
		from, err = adapterScale(shape)
		if err != nil {
			return nil, err
		}
	}
	requested, err := adapterAdd(amount, from, 65536)
	if err != nil {
		return nil, err
	}
	lease, err := r.callMemory.AcquireEntry(ctx, requested)
	if err != nil {
		return nil, residentAdmissionError(err)
	}
	setup := &AdapterSubscriptionSetup{limits: limits}
	setup.self = setup
	setup.resources = &subscriptionResources{owner: r, setup: &subscriptionSetup{lease: lease, maxRound: amount, inputRequired: input, adapter: setup}}
	return setup, nil
}

// Admit acquires complete setup A before measuring the finite topology and
// allocating any bridge shell. Native R remains a separate ledger owner.
func (s *AdapterSubscriptionSetup) Admit(ctx context.Context) error {
	if s == nil || s.self != s {
		return errAdapterSubscription
	}
	state := s.resources.setup
	if err := state.lease.awaitAdmission(ctx, nil); err != nil {
		return err
	}
	state.mu.Lock()
	defer state.mu.Unlock()
	if state.finished || s.stream != nil {
		return errAdapterSubscription
	}
	fixed, err := s.resources.owner.adapterSubscriptionFixedBytes()
	if err != nil {
		return err
	}
	resident, err := s.resources.owner.TryAcquireResident(ctx, adapterSubscriptionResidentBytes, state.maxRound)
	if err != nil {
		return err
	}
	s.stream = newAdapterStream(s.resources.owner, resident, fixed)
	return nil
}

// The 64 KiB fixed allowance owns the setup/view, coordinator, eight local
// shells, worker/channel controls, cancellation callback and observation
// controls. Basis copies add member strings and slice backing separately.
func (r *Runtime) adapterSubscriptionFixedBytes() (uint64, error) {
	sources, err := r.pool.SubscriptionSources()
	if err != nil {
		return 0, fmt.Errorf("%w: %v", rpc.ErrInvalidRequest, err)
	}
	amount := uint64(65536 + 29) // newHeads/ followed by a uint64 domain id.
	for _, source := range sources {
		// Two string/slice generations conservatively cover immutable Basis
		// metadata retained across observation preparation and delivery.
		member, err := adapterAdd(uint64(len(source.ID())), uint64(unsafe.Sizeof("")))
		if err != nil || member > math.MaxUint64/2 {
			return 0, adapterAmountError()
		}
		amount, err = adapterAdd(amount, member*2)
		if err != nil {
			return 0, err
		}
	}
	if amount >= adapterSubscriptionResidentBytes {
		return 0, adapterAmountError()
	}
	return amount, nil
}

func (s *AdapterSubscriptionSetup) Limits() AdapterInputLimits {
	if s == nil || s.self != s {
		return AdapterInputLimits{}
	}
	return s.limits
}
func (s *AdapterSubscriptionSetup) Stream() *AdapterStream {
	if s == nil || s.self != s {
		return nil
	}
	return s.stream
}
func (s *AdapterSubscriptionSetup) Resources() sub.Resources {
	if s == nil || s.self != s {
		return nil
	}
	return s.resources
}

// Process holds setup A and the common D for the finite input check and From.
func (s *AdapterSubscriptionSetup) Process(ctx context.Context, fn func() error) error {
	if s == nil || s.self != s || ctx == nil || fn == nil {
		return errAdapterSubscription
	}
	state := s.resources.setup
	state.mu.Lock()
	if state.finished || s.processing || s.prepared || s.stream == nil {
		state.mu.Unlock()
		return errAdapterSubscription
	}
	s.processing = true
	state.mu.Unlock()
	defer func() { state.mu.Lock(); s.processing = false; state.mu.Unlock() }()
	release, err := s.resources.owner.processing.Acquire(ctx)
	if err != nil {
		return err
	}
	defer release()
	if err := ctx.Err(); err != nil {
		return err
	}
	return fn()
}

// RetainInput is called inside Process after the bounded shape check and
// before From. Its private token crosses the native early-A handoff.
func (s *AdapterSubscriptionSetup) RetainInput(bytes, items uint64) error {
	if s == nil || s.self != s {
		return errAdapterSubscription
	}
	state := s.resources.setup
	state.mu.Lock()
	defer state.mu.Unlock()
	if s.self != s || !s.processing || s.prepared || state.finished || bytes > uint64(s.limits.MaxBytes) || items > s.limits.MaxItems {
		return errAdapterSubscription
	}
	shape, err := adapterAdd(bytes, items)
	if err != nil {
		return err
	}
	amount, err := adapterScale(shape)
	if err != nil {
		return err
	}
	if amount != 0 {
		s.input, err = s.stream.Reserve(amount)
		if err != nil {
			return err
		}
	}
	s.prepared = true
	return nil
}

// inputLive is called with the setup lock held at the native resident cut.
func (s *AdapterSubscriptionSetup) inputLive() bool {
	return s.prepared && !s.processing && (s.input == nil || s.input.live())
}

func (s *AdapterSubscriptionSetup) HandedOff() bool {
	if s == nil || s.self != s {
		return false
	}
	state := s.resources.setup
	state.mu.Lock()
	defer state.mu.Unlock()
	return s.handedOff && s.inputLive()
}

// FinishInput runs only after work, Prepare and native have actually exited.
func (s *AdapterSubscriptionSetup) FinishInput() {
	if s == nil || s.self != s {
		return
	}
	state := s.resources.setup
	state.mu.Lock()
	if s.processing {
		state.mu.Unlock()
		return
	}
	input := s.input
	s.input = nil
	state.mu.Unlock()
	input.Release()
	state.finish()
}

// AdapterStream is the closed bridge resident owner; a general resident never
// obtains processing authority. Slots contain exact token pointers, never
// recycled token objects, which rejects copied handles and stale generations.
type AdapterStream struct {
	mu       sync.Mutex
	self     *AdapterStream
	owner    *Runtime
	resident *ResidentReservation
	fixed    uint64
	used     uint64
	slots    [8]*AdapterLocalReservation
	sealed   bool
	paused   bool
	onIdle   func()
	refunded bool
	done     chan struct{}
}

type AdapterLocalReservation struct {
	stream *AdapterStream
	bytes  uint64
	slot   int
	sealed bool // guarded by stream.mu
	active bool // includes waiting for D; guarded by stream.mu
}

func newAdapterStream(owner *Runtime, resident *ResidentReservation, fixed uint64) *AdapterStream {
	s := &AdapterStream{owner: owner, resident: resident, fixed: fixed, done: make(chan struct{})}
	s.self = s
	return s
}

func (s *AdapterStream) FixedBytes() uint64    { return s.fixed }
func (s *AdapterStream) Done() <-chan struct{} { return s.done }

func (s *AdapterStream) Reserve(amount uint64) (*AdapterLocalReservation, error) {
	if s == nil || s.self != s {
		return nil, errAdapterSubscription
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.sealed || s.paused || amount == 0 {
		return nil, errAdapterSubscription
	}
	if amount > adapterSubscriptionResidentBytes-s.used {
		return nil, fmt.Errorf("runtime: adapter local bytes exhausted: %w", rpc.ErrMemoryBudget)
	}
	for i, current := range s.slots {
		if current == nil {
			token := &AdapterLocalReservation{stream: s, slot: i, bytes: amount}
			s.slots[i], s.used = token, s.used+amount
			return token, nil
		}
	}
	return nil, fmt.Errorf("runtime: adapter local slots exhausted: %w", rpc.ErrMemoryBudget)
}

func (s *AdapterStream) Processing() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.processingLocked()
}

func (s *AdapterStream) processingLocked() bool {
	for _, token := range s.slots {
		if token != nil && token.active {
			return true
		}
	}
	return false
}

// PauseSetup seals setup's local processing admission at work's return. The
// last real Process exit wakes the existing coordinator without another task.
func (s *AdapterStream) PauseSetup(onIdle func()) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.paused = true
	if s.processingLocked() {
		s.onIdle = onIdle
		return false
	}
	return true
}

// Start belongs only to the successful setup cut, before workers are released.
func (s *AdapterStream) Start() {
	s.mu.Lock()
	if !s.sealed && !s.processingLocked() {
		s.paused = false
	}
	s.mu.Unlock()
}

func (s *AdapterStream) Release() {
	if s == nil || s.self != s {
		return
	}
	s.mu.Lock()
	s.sealed = true
	s.refundLocked()
	s.mu.Unlock()
}

// refundLocked runs only after every local and its real D have retired.
func (s *AdapterStream) refundLocked() {
	if s.sealed && s.used == 0 && !s.refunded {
		s.refunded = true
		s.resident.Release()
		s.resident = nil
		close(s.done)
	}
}

func (t *AdapterLocalReservation) validLocked() bool {
	return t.slot >= 0 && t.slot < len(t.stream.slots) && t.stream.slots[t.slot] == t
}

func (t *AdapterLocalReservation) live() bool {
	if t == nil || t.stream == nil {
		return false
	}
	s := t.stream
	s.mu.Lock()
	defer s.mu.Unlock()
	return t.validLocked() && !t.sealed && !s.sealed
}

func (t *AdapterLocalReservation) Process(ctx context.Context, fn func() error) error {
	if t == nil || t.stream == nil || ctx == nil || fn == nil {
		return errAdapterSubscription
	}
	s := t.stream
	s.mu.Lock()
	if !t.validLocked() || t.sealed || s.sealed || s.paused || t.active {
		s.mu.Unlock()
		return errAdapterSubscription
	}
	t.active = true
	s.mu.Unlock()
	var release func()
	defer func() {
		fn, ctx = nil, nil
		if release != nil {
			release() // D really retires before the local or whole R can retire.
		}
		s.mu.Lock()
		t.active = false
		t.retireLocked()
		var idle func()
		if !s.processingLocked() {
			idle, s.onIdle = s.onIdle, nil
		}
		s.mu.Unlock()
		if idle != nil {
			idle()
		}
	}()
	var err error
	release, err = s.owner.processing.Acquire(ctx)
	if err != nil {
		return err
	}
	s.mu.Lock()
	valid := t.validLocked() && !t.sealed && !s.sealed && !s.paused
	s.mu.Unlock()
	if !valid {
		return errAdapterSubscription
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return fn()
}

func (t *AdapterLocalReservation) Release() {
	if t == nil || t.stream == nil {
		return
	}
	s := t.stream
	s.mu.Lock()
	if t.validLocked() {
		t.sealed = true
		t.retireLocked()
	}
	s.mu.Unlock()
}

func (t *AdapterLocalReservation) retireLocked() {
	if t.sealed && !t.active && t.validLocked() {
		s := t.stream
		s.slots[t.slot] = nil
		s.used -= t.bytes
		s.refundLocked()
	}
}
