package subscription

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"github.com/codermaybe/ethguard/ethapi"
	"github.com/codermaybe/ethguard/rpc"
)

// HeadSubscription owns setup, typed delivery and the completion barrier.
// Source attempts live in head_sources.go and recovery scheduling in head_recovery.go.

// HeadSubscriptionPolicy has no implicit resource or business-time defaults.
// MemoryBytes, RetainedNodes and MaxConcurrentRequests must be positive.
// Zero durations disable that deadline/TTL; RetryDelay zero disables retries.
// MaxRecoveryAttempts zero disables the attempt limit (the memory limit remains).
type HeadSubscriptionPolicy struct {
	MemoryBytes                                                       uint64
	WireMessages                                                      int
	WireBytes, MaxMessageBytes                                        uint64
	RetainedNodes, MaxConcurrentRequests                              int
	RequestTimeout, RecoveryTimeout, AuditTimeout, TipTTL, RetryDelay time.Duration
	MaxRecoveryAttempts                                               uint64
	Gate                                                              HeadGatePolicy
}

// DefaultHeadSubscriptionPolicy returns a bounded general-purpose preset. It
// retains enough topology for a 20-block reorganization and several sources.
// Manual zero policies remain invalid. Limits bound ownership, not finality.
func DefaultHeadSubscriptionPolicy() HeadSubscriptionPolicy {
	return HeadSubscriptionPolicy{
		MemoryBytes: 32 << 20, RetainedNodes: 128, MaxConcurrentRequests: 4,
		WireMessages: 64, WireBytes: 1 << 20, MaxMessageBytes: 64 << 10,
		RequestTimeout: 10 * time.Second, RecoveryTimeout: 2 * time.Minute,
		AuditTimeout: 2 * time.Minute, RetryDelay: 250 * time.Millisecond,
	}
}

type HeadCommittedSample struct {
	Node          AnchorNode
	ArrivalSpread time.Duration
	Sources       int
}

// Estimate runs outside all core locks and sees only committed, same-hash
// observations. Initial is retained until a sample from at least two sources.
// The callback must return promptly and must not call this subscription's Close.
type HeadGatePolicy struct {
	Initial, Min, Max time.Duration
	Estimate          func(HeadCommittedSample) time.Duration
}

type HeadDelivery struct {
	Node           AnchorNode
	Header         *ethapi.Header
	ObjectSupplier ObjectSupplier
	Tier           EvidenceTier
}

type HeadPathDelta struct {
	BaseVersion, NewVersion uint64
	CommonAncestor          AnchorNode
	Retracted               []AnchorNode
	Appended                []HeadDelivery
	PreBirthProof           []AnchorNode
	Reason                  PathChangeReason
}

type HeadEvent struct {
	Path       HeadPathDelta
	Evaluation EvaluationSnapshot
	Audit      AuditRange
}

// HeadSubscription owns all work for one stream. Next transfers event ownership;
// active Close discards queued events and joins every network operation.
type HeadSubscription struct {
	progress        progressObserver
	life            context.Context
	cancel          context.CancelFunc
	done            chan struct{}
	terminated      chan struct{}
	terminalCause   error
	watcherDone     chan struct{}
	queue           *EventQueue
	budget          *AtomicMemoryBudget
	arena           *PayloadArena
	tracker         *HeadTracker
	epochs          *EpochGate
	sources         []Source
	policy          HeadSubscriptionPolicy
	mu              sync.Mutex
	wg              sync.WaitGroup
	stopping        bool
	fetches         []*headFetch
	activeRequests  int
	wake            chan struct{}
	gateDuration    time.Duration
	gateDeadline    time.Time
	sourceProducers int
	sample          *HeadCommittedSample
	sampleWake      chan struct{}
	fixedRelease    func()
	work            PreparedRound
	control         PreparedRound
	observation     *MemoryObservationOptions
}

var headDomainSequence atomic.Uint64

func (s *HeadSubscription) Basis() EvidenceBasis {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.tracker.Basis()
}

func (s *HeadSubscription) Next(ctx context.Context) (HeadEvent, error) {
	event, _, err := s.nextTyped(ctx, nil)
	return event, err
}

// NextWithBudget transfers a complete event or terminal to destination before
// releasing source accounting. The reservation includes the typed delivery
// projection. Retain release until the event/error is discarded or externally
// delivered. Reserve must be nonblocking and must not synchronously call Close.
// A failed transfer returns only audit under its source reservation, owned by
// release; the unread payload remains in the native queue.
func (s *HeadSubscription) NextWithBudget(ctx context.Context, destination MemoryBudget) (HeadEvent, func(), error) {
	if destination == nil {
		return HeadEvent{}, nil, fmt.Errorf("subscription: missing destination budget")
	}
	budget := headTransferBudget{destination}
	if processor, ok := destination.(interface {
		Process(context.Context, func() error) error
	}); ok {
		return s.nextTyped(ctx, headProcessingTransferBudget{headTransferBudget: budget, processor: processor})
	}
	return s.nextTyped(ctx, budget)
}

type headTransferBudget struct{ MemoryBudget }

type headProcessingTransferBudget struct {
	headTransferBudget
	processor interface {
		Process(context.Context, func() error) error
	}
}

// Preserve the optional exact destination token capability across this byte
// scaling wrapper. Ordinary destinations keep their original projection path.
func (b headProcessingTransferBudget) Process(ctx context.Context, fn func() error) error {
	return b.processor.Process(ctx, fn)
}

func (b headTransferBudget) Reserve(n uint64) (func(), error) {
	if n > (^uint64(0)-4096)/2 {
		return nil, ErrMemoryBudget
	}
	return b.MemoryBudget.Reserve(2*n + 4096)
}

func (s *HeadSubscription) nextTyped(ctx context.Context, destination MemoryBudget) (HeadEvent, func(), error) {
	var out HeadEvent
	var projected MemoryObservation
	defer func() { releaseObservation(projected) }()
	_, release, err := s.queue.nextProjected(ctx, destination, func(e Event) error {
		if e.Delta == nil {
			return fmt.Errorf("ethguard: missing head path delta")
		}
		if destination == nil {
			projected = s.observation.active(headProjectionBytes(e), false, headProjectionBytes(e) == ^uint64(0))
		} else {
			projected = s.observation.activity()
		}
		d := e.Delta
		out = HeadEvent{Path: HeadPathDelta{BaseVersion: d.BaseVersion, NewVersion: d.NewVersion, CommonAncestor: d.CommonAncestor, Retracted: d.Retracted, PreBirthProof: d.PreBirthProof, Reason: d.Reason, Appended: make([]HeadDelivery, len(d.Appended))}, Evaluation: e.Evaluation, Audit: e.Audit}
		for i, a := range d.Appended {
			h, ok := a.HeaderValue.(*ethapi.Header)
			if !ok {
				out = HeadEvent{}
				return fmt.Errorf("ethguard: missing admitted header")
			}
			out.Path.Appended[i] = HeadDelivery{Node: a.Node, Header: h, ObjectSupplier: a.ObjectSupplier, Tier: e.EvidenceTier}
		}
		return nil
	})
	if err != nil {
		if failed, ok := err.(*projectionFailure); ok { //nolint:errorlint // Only this queue's direct projection marker owns the retained destination release.
			out = HeadEvent{}
			if release != nil {
				release()
			}
			release, err = nil, failed.cause
		}
		if ctx.Err() != nil {
			_ = s.Close()
		}
		return HeadEvent{}, release, err
	}
	s.mu.Lock()
	s.progress.report(Progress{Stage: "head_delivered"})
	s.mu.Unlock()
	return out, release, nil
}

// Reserve only the new Appended backing storage; headers and topology already
// belong to the queued event. The factor two covers allocation rounding.
func headProjectionBytes(e Event) uint64 {
	if e.Delta == nil {
		return 0
	}
	unit := 2 * uint64(unsafe.Sizeof(HeadDelivery{}))
	if uint64(len(e.Delta.Appended)) > ^uint64(0)/unit {
		return ^uint64(0)
	}
	return uint64(len(e.Delta.Appended)) * unit
}

// Terminated closes at the producer terminal cut, independently of queued
// delivery and cleanup. Next retains its FIFO drain and full audit contract.
func (s *HeadSubscription) Terminated() <-chan struct{} { return s.terminated }

// TerminalError reports the stable producer cause after Terminated closes.
// Explicit cancellation has no failure cause. Complete audit is available via Next.
func (s *HeadSubscription) TerminalError() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.terminalCause
}

func (s *HeadSubscription) abort() {
	s.mu.Lock()
	// Publish intentional termination before waking queue consumers. A bridge
	// must never observe ErrClosed while the stable terminal cause is undecided.
	s.finishLocked(nil)
	// An already failed producer still needs its unread FIFO discarded.
	s.queue.Abort()
	s.progress.report(Progress{Stage: "head_discarded"})
	s.mu.Unlock()
}

func (s *HeadSubscription) Close() error {
	s.abort()
	// Join only the in-flight ownership transfer. Cleanup waits below must
	// remain outside this mutex so concurrent Close callers can join together.
	s.queue.nextMu.Lock()
	s.queue.nextMu.Unlock() //nolint:staticcheck // Intentional empty critical section: join the current Next transfer.
	<-s.done
	<-s.watcherDone
	return nil
}

func (s *HeadSubscription) launchLocked(fn func()) {
	s.wg.Add(1)
	go func() { defer s.wg.Done(); fn() }()
}

func (s *HeadSubscription) finishLocked(err error) {
	if s.stopping {
		return
	}
	// Owner cancellation may reach a source before the owner watcher obtains
	// this lock. Visible cancellation owns the stop; it cannot become a new
	// producer failure merely because the source runs first.
	if lifecycleAdmission(err) || (s.life.Err() != nil && !committedResource(err)) {
		err = nil
	}
	s.stopping = true
	s.terminalCause = stableTerminalCause(err)
	s.progress.report(Progress{Stage: "head_terminal", Error: s.terminalCause})
	close(s.terminated)
	s.cancel()
	for _, f := range s.fetches {
		f.cancel()
	}
	if err != nil {
		_ = s.queue.Close(s.tracker.Terminal(err))
	} else {
		s.queue.Abort()
	}
	go s.reapWork()
}

// reapWork joins only actual producers and requests. Unread delivery belongs
// to queue; its owner watcher remains independently alive until drain/abort.
func (s *HeadSubscription) reapWork() {
	s.wg.Wait()
	s.mu.Lock()
	for _, f := range s.fetches {
		f.release()
		f.targets = nil
	}
	s.fetches = nil
	s.tracker.Close()
	s.epochs.Close()
	s.sources = nil
	s.sample = nil
	s.work, s.control = nil, nil
	s.fixedRelease()
	s.fixedRelease = nil
	s.mu.Unlock()
	s.budget.retire()
	close(s.done)
}

func validateHeadPolicy(p HeadSubscriptionPolicy) error {
	if p.WireMessages <= 0 || p.MaxMessageBytes == 0 || p.WireBytes < p.MaxMessageBytes || p.MemoryBytes < p.WireBytes {
		return fmt.Errorf("%w: positive wire limits with message <= wire <= memory required", rpc.ErrInvalidRequest)
	}
	if p.MemoryBytes == 0 || p.RetainedNodes <= 0 || p.MaxConcurrentRequests <= 0 {
		return fmt.Errorf("%w: positive head memory, retention and concurrency required", rpc.ErrInvalidRequest)
	}
	if p.RequestTimeout < 0 || p.RecoveryTimeout < 0 || p.AuditTimeout < 0 || p.TipTTL < 0 || p.RetryDelay < 0 || p.Gate.Initial < 0 || p.Gate.Min < 0 || p.Gate.Max < 0 {
		return fmt.Errorf("%w: negative head policy duration", rpc.ErrInvalidRequest)
	}
	g := p.Gate
	if g.Initial == 0 {
		if g.Min != 0 || g.Max != 0 || g.Estimate != nil {
			return fmt.Errorf("%w: enabled gate requires an initial duration", rpc.ErrInvalidRequest)
		}
	} else if g.Min <= 0 || g.Max < g.Min || g.Initial < g.Min || g.Initial > g.Max {
		return fmt.Errorf("%w: invalid head gate bounds", rpc.ErrInvalidRequest)
	}
	return nil
}

// NewHead captures fixed membership before validating and starting its stream.
func NewHead(owner, setup context.Context, load func() ([]Source, error), p HeadSubscriptionPolicy, mode rpc.CorroborationMode, resources Resources) (*HeadSubscription, error) {
	return NewHeadObserved(owner, setup, load, p, mode, resources, nil)
}

func NewHeadObserved(owner, setup context.Context, load func() ([]Source, error), p HeadSubscriptionPolicy, mode rpc.CorroborationMode, resources Resources, observation *MemoryObservationOptions) (*HeadSubscription, error) {
	sources, err := snapshotSources(load, mode)
	if err != nil {
		return nil, err
	}
	return startNewHeadSubscriptionObserved(owner, setup, sources, p, mode, resources, observation)
}

func startNewHeadSubscription(ownerCtx, setupCtx context.Context, sources []Source, policy HeadSubscriptionPolicy, mode rpc.CorroborationMode) (*HeadSubscription, error) {
	return startNewHeadSubscriptionWithResources(ownerCtx, setupCtx, sources, policy, mode, nil)
}

func startNewHeadSubscriptionWithResources(ownerCtx, setupCtx context.Context, sources []Source, policy HeadSubscriptionPolicy, mode rpc.CorroborationMode, resources Resources) (*HeadSubscription, error) {
	return startNewHeadSubscriptionObserved(ownerCtx, setupCtx, sources, policy, mode, resources, nil)
}

func startNewHeadSubscriptionObserved(ownerCtx, setupCtx context.Context, sources []Source, policy HeadSubscriptionPolicy, mode rpc.CorroborationMode, resources Resources, observation *MemoryObservationOptions) (*HeadSubscription, error) {
	if err := validateHeadPolicy(policy); err != nil {
		return nil, err
	}
	if err := setupCtx.Err(); err != nil {
		return nil, err
	}
	m := StrictMode
	if mode == rpc.CorroborationForwarded {
		m = ForwardedMode
	}
	var resident MemoryObservation
	if resources == nil {
		resident = observation.residentOwner(policy.MemoryBytes, false)
	}
	if observation == nil || observation.resident == nil {
		defer releaseObservation(resident)
	}
	budget, work, control, controls, err := prepareHeadResources(ownerCtx, setupCtx, policy, len(sources), resources)
	if err != nil {
		return nil, err
	}
	if resident != nil {
		budget.onDrained = resident.Retain()
	}
	started := false
	defer func() {
		if !started {
			for _, release := range controls {
				release()
			}
			budget.retire()
		}
	}()
	members := make([]string, len(sources))
	for i, p := range sources {
		members[i] = p.ID()
	}
	// Admit fixed source/epoch slots, owned control channels and task control
	// allowance before creating the subscription's goroutines.
	fixedBytes, err := headSubscriptionFixedBytes(uint64(len(sources)))
	if err != nil {
		return nil, err
	}
	fixedRelease, err := budget.Reserve(fixedBytes)
	if err != nil {
		return nil, err
	}
	tracker, err := NewHeadTracker(HeadTrackerConfig{DomainID: fmt.Sprintf("newHeads/%d", headDomainSequence.Add(1)), Members: members, Quorum: len(members)/2 + 1, Mode: m, RetainedNodes: policy.RetainedNodes, Budget: budget, TipTTL: policy.TipTTL, RecoveryTimeout: policy.RecoveryTimeout, AuditTimeout: policy.AuditTimeout, MaxRecoveryAttempts: policy.MaxRecoveryAttempts})
	if err != nil {
		fixedRelease()
		return nil, err
	}
	epochs, err := NewEpochGate(members)
	if err != nil {
		tracker.Close()
		fixedRelease()
		return nil, err
	}
	life, cancel := context.WithCancel(ownerCtx)
	s := &HeadSubscription{progress: observerFrom(setupCtx), life: life, cancel: cancel, done: make(chan struct{}), terminated: make(chan struct{}), watcherDone: make(chan struct{}), queue: NewEventQueue(budget), budget: budget, arena: NewPayloadArena(budget), tracker: tracker, epochs: epochs, sources: append([]Source(nil), sources...), policy: policy, wake: make(chan struct{}, 1), gateDuration: policy.Gate.Initial, sourceProducers: len(sources), sampleWake: make(chan struct{}, 1), fixedRelease: fixedRelease, work: work, control: control, observation: observation}
	if work != nil {
		s.queue.projectionBytes = headProjectionBytes
	}
	basis := tracker.Basis()
	s.progress.report(Progress{Stage: "basis", Required: basis.Quorum, Basis: len(basis.Members)})
	s.mu.Lock()
	for i, source := range sources {
		var release func()
		if controls != nil {
			release = controls[i]
		}
		s.launchLocked(func() {
			if release != nil {
				defer release()
			}
			s.runSource(source)
		})
	}
	s.launchLocked(s.runClock)
	if policy.Gate.Estimate != nil {
		s.launchLocked(s.runEstimator)
	}
	s.mu.Unlock()
	watcherRelease := retainObservation(resident)
	go func() {
		defer watcherRelease()
		defer close(s.watcherDone)
		select {
		case <-ownerCtx.Done():
			s.abort()
		case <-s.queue.Done():
		}
	}()
	started = true
	return s, nil
}

func headSubscriptionFixedBytes(sources uint64) (uint64, error) {
	const (
		controlBytes = uint64(16384) // Owned control channels and shared task bookkeeping.
		sourceBytes  = uint64(4608)  // Source/epoch slots and producer task allowance per member.
	)
	bytes := uint64(unsafe.Sizeof(HeadSubscription{})) + controlBytes
	if sources > (^uint64(0)-bytes)/sourceBytes {
		return 0, ErrMemoryBudget
	}
	return bytes + sources*sourceBytes, nil
}

func (s *HeadSubscription) runClock() {
	timer := time.NewTimer(time.Hour)
	if !timer.Stop() {
		<-timer.C
	}
	defer timer.Stop()
	for {
		s.mu.Lock()
		if s.stopping {
			s.mu.Unlock()
			return
		}
		deadline := s.tracker.NextDeadline()
		include := func(t time.Time) {
			if !t.IsZero() && (deadline.IsZero() || t.Before(deadline)) {
				deadline = t
			}
		}
		include(s.gateDeadline)
		s.mu.Unlock()
		var tick <-chan time.Time
		if !deadline.IsZero() {
			d := time.Until(deadline)
			if d < 0 {
				d = 0
			}
			timer.Reset(d)
			tick = timer.C
		}
		select {
		case <-s.life.Done():
			return
		case <-s.wake:
			if tick != nil && !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			continue
		case now := <-tick:
			s.mu.Lock()
			if !s.stopping {
				if !s.gateDeadline.IsZero() && !now.Before(s.gateDeadline) {
					if err := s.tracker.GateExpired(now); err != nil {
						s.finishLocked(err)
					}
					s.gateDeadline = time.Time{}
				}
				s.driveLocked(now)
			}
			s.mu.Unlock()
		}
	}
}

func (s *HeadSubscription) runEstimator() {
	for {
		select {
		case <-s.life.Done():
			return
		case <-s.sampleWake:
			s.mu.Lock()
			if s.stopping || s.life.Err() != nil {
				s.mu.Unlock()
				return
			}
			sample := s.sample
			s.sample = nil
			s.mu.Unlock()
			if sample == nil {
				continue
			}
			gate := s.policy.Gate.Estimate(*sample)
			if gate < s.policy.Gate.Min {
				gate = s.policy.Gate.Min
			}
			if gate > s.policy.Gate.Max {
				gate = s.policy.Gate.Max
			}
			s.mu.Lock()
			if !s.stopping {
				s.gateDuration = gate
			}
			s.mu.Unlock()
		}
	}
}
