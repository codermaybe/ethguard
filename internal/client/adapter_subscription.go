package client

import (
	"context"
	"reflect"
	"sync"

	"github.com/codermaybe/ethguard/internal/client/adapterbridge"
	"github.com/codermaybe/ethguard/internal/runtime"
	sub "github.com/codermaybe/ethguard/internal/subscription"
	"github.com/codermaybe/ethguard/internal/subscription/bridge"
)

// adapterSubscription is one exact setup view and its bridge coordinator. The
// entry initially covers setup; its state moves to the bridge's fixed R before
// native admission retires the entry and allows producers to start.
type adapterSubscription struct {
	mu             sync.Mutex
	self           *adapterSubscription
	view           *Client
	e              *execution
	setup          *runtime.AdapterSubscriptionSetup
	stream         *adapterSubscriptionStream
	kind           adapterbridge.SubscriptionKind
	phase          adapterPhase
	active         int
	streamGiven    bool
	bound          bool
	commitAsked    bool
	workExited     bool
	setupExited    bool
	sealed         bool
	owner          adapterbridge.SubscriptionOwner
	run            func(adapterbridge.SubscriptionOutcome)
	detach         func()
	nativeClose    func() error
	gate           chan struct{}
	started        chan struct{}
	finished       chan struct{}
	stopCancel     func() bool
	cancelFinished chan struct{}
	out            adapterbridge.SubscriptionOutcome
}

type adapterSubscriptionStream struct {
	self   *adapterSubscriptionStream
	stream *runtime.AdapterStream
}

func (s *adapterSubscriptionStream) FixedBytes() uint64 {
	if s == nil || s.self != s {
		return 0
	}
	return s.stream.FixedBytes()
}
func (s *adapterSubscriptionStream) Reserve(n uint64) (adapterbridge.LocalReservation, error) {
	if s == nil || s.self != s {
		return nil, errAdapterOperation
	}
	return s.stream.Reserve(n)
}
func (s *adapterSubscriptionStream) Release() {
	if s != nil && s.self == s {
		s.stream.Release()
	}
}

func subscriptionDeclaration(kind adapterbridge.SubscriptionKind) (runtime.AdapterSubscriptionKind, bool) {
	switch kind {
	case adapterbridge.SubscriptionHeads:
		return runtime.AdapterSubscriptionHeads, true
	case adapterbridge.SubscriptionLogs:
		return runtime.AdapterSubscriptionLogs, true
	case adapterbridge.SubscriptionReceipts:
		return runtime.AdapterSubscriptionReceipts, true
	default:
		return 0, false
	}
}

// TryAdapterSubscription does no work in ordinary mode. Controlled work is
// synchronous; Bind installs the only cleanup coordinator before native entry.
func (c *Client) TryAdapterSubscription(ctx context.Context, declaration adapterbridge.SubscriptionDeclaration, work func(context.Context, *Client, adapterbridge.SubscriptionScope) error) (out adapterbridge.SubscriptionOutcome) {
	if c == nil || c.owner == nil || c.runtime == nil || !c.runtime.CallMemoryEnabled() {
		return out
	}
	out.Handled = true
	kind, valid := subscriptionDeclaration(declaration.Kind)
	if !valid || c.adapter != nil || c.subscriptionAdapter != nil || ctx == nil || work == nil {
		out.AdapterErr = errAdapterOperation
		return out
	}
	e := &execution{client: c}
	e.beginContext(ctx)
	setup, err := c.runtime.BeginAdapterSubscriptionEntry(e.ctx, kind)
	if err != nil {
		out.AdapterErr = mapLifecycleError(e.ctx, err)
		e.done()
		return out
	}
	e.attachOwner()
	if err = e.commitError(ctx); err == nil {
		err = setup.Admit(e.ctx)
	}
	if err != nil {
		out.AdapterErr = mapLifecycleError(e.ctx, err)
		e.done()
		setup.FinishInput()
		return out
	}
	a := &adapterSubscription{e: e, setup: setup, stream: &adapterSubscriptionStream{stream: setup.Stream()}, kind: declaration.Kind,
		gate: make(chan struct{}), started: make(chan struct{}), finished: make(chan struct{}), cancelFinished: make(chan struct{}), out: out}
	a.self = a
	a.stream.self = a.stream
	a.view = &Client{owner: c.owner, subscriptionAdapter: a}
	a.stopCancel = context.AfterFunc(e.ctx, func() {
		defer close(a.cancelFinished)
		a.mu.Lock()
		var owner adapterbridge.SubscriptionOwner
		if !a.out.Committed {
			if a.out.AdapterErr == nil {
				a.out.AdapterErr = mapLifecycleError(e.ctx, e.ctx.Err())
			}
			owner = a.owner
		}
		a.mu.Unlock()
		if owner != nil {
			owner.Stop()
		}
	})
	// A panic still seals setup and lets the existing coordinator retire it.
	returned := false
	defer func() {
		if !returned {
			a.endWork(errAdapterOperation)
		}
	}()
	workErr := work(e.ctx, a.view, a)
	work = nil //nolint:ineffassign,wastedassign // No From input or setup callback may survive the stack handoff and its input-token refund.
	escaped := a.endWork(workErr)
	returned = true
	a.mu.Lock()
	out = a.out
	bound := a.bound
	a.mu.Unlock()
	if !escaped && bound && !out.Committed {
		<-a.finished // includes Complete and registry detach, not just Done.
	}
	return out
}

func (a *adapterSubscription) valid() bool { return a != nil && a.self == a }

func (a *adapterSubscription) Prepare(check func(adapterbridge.InputLimits) (adapterbridge.InputShape, error), convert func() error) (err error) {
	if !a.valid() || check == nil || convert == nil {
		return errAdapterOperation
	}
	a.mu.Lock()
	if a.sealed || a.phase != adapterFresh {
		a.mu.Unlock()
		return errAdapterOperation
	}
	a.phase, a.active = adapterPreparing, a.active+1
	a.mu.Unlock()
	defer func() { check, convert = nil, nil; a.endActive(adapterReady, err) }()
	return a.setup.Process(a.e.ctx, func() error {
		limits := a.setup.Limits()
		shape, err := check(adapterbridge.InputLimits{MaxBytes: limits.MaxBytes, MaxItems: limits.MaxItems, MaxDepth: limits.MaxDepth, MaxDependencies: limits.MaxDependencies})
		if err != nil {
			return err
		}
		if err := a.setup.RetainInput(shape.Bytes, shape.Items); err != nil {
			return err
		}
		if err := a.e.ctx.Err(); err != nil {
			return err
		}
		return convert()
	})
}

func (a *adapterSubscription) Stream() (adapterbridge.StreamScope, error) {
	if !a.valid() {
		return nil, errAdapterOperation
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.sealed || a.phase != adapterReady || a.streamGiven || a.out.AdapterErr != nil {
		return nil, errAdapterOperation
	}
	a.streamGiven = true
	return a.stream, nil
}

func (a *adapterSubscription) Bind(owner adapterbridge.SubscriptionOwner, run func(adapterbridge.SubscriptionOutcome)) error {
	if !a.valid() || owner == nil || run == nil {
		return errAdapterOperation
	}
	value := reflect.ValueOf(owner)
	if value.Kind() != reflect.Pointer || value.IsNil() || owner.Done() == nil {
		return errAdapterOperation
	}
	a.mu.Lock()
	if a.sealed || a.phase != adapterReady || !a.streamGiven || a.owner != nil || a.out.AdapterErr != nil {
		a.mu.Unlock()
		return errAdapterOperation
	}
	detach, ok := a.view.delivery.Attach(owner)
	if !ok {
		a.mu.Unlock()
		return ErrPoolClosed
	}
	a.owner, a.run, a.detach = owner, run, detach
	a.bound = true
	a.active++
	go a.coordinate()
	a.mu.Unlock()
	<-a.started
	a.endActive(adapterReady, nil)
	return nil
}

func (a *adapterSubscription) Commit() error {
	if !a.valid() {
		return errAdapterOperation
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.sealed || a.commitAsked || a.phase != adapterNativeDone || a.active != 0 || a.owner == nil || a.nativeClose == nil || a.out.CoreErr != nil || a.out.AdapterErr != nil || !a.setup.HandedOff() || a.stream.stream.Processing() {
		return errAdapterOperation
	}
	select {
	case <-a.started:
	default:
		return errAdapterOperation
	}
	if err := a.e.commitError(a.e.ctx); err != nil {
		a.out.AdapterErr = err
		return err
	}
	a.commitAsked = true
	return nil
}

func (a *adapterSubscription) endActive(phase adapterPhase, err error) {
	a.mu.Lock()
	a.active--
	if err != nil {
		a.phase = adapterFailed
		if a.out.AdapterErr == nil {
			a.out.AdapterErr = err
		}
	} else if a.phase != adapterFailed {
		a.phase = phase
	}
	finish := a.workExited
	a.mu.Unlock()
	if finish {
		a.finishWhenIdle()
	}
}

// endWork never synchronously joins escaped callbacks. Their final exit opens
// the existing coordinator gate and retains A/R until that actual exit.
func (a *adapterSubscription) endWork(err error) bool {
	a.mu.Lock()
	a.workExited, a.sealed = true, true
	// Pause and inspect under the same setup lock used by endActive. New
	// token work cannot slip between the escape decision and the final cut.
	idle := a.stream.stream.PauseSetup(a.finishWhenIdle)
	if a.out.AdapterErr == nil && !sameSubscriptionError(err, a.out.CoreErr) {
		a.out.AdapterErr = err
	}
	escaped := a.active != 0 || !idle
	if escaped || !a.commitAsked && a.out.AdapterErr == nil && a.out.CoreErr == nil {
		a.out.AdapterErr = errAdapterOperation
	}
	owner := a.owner
	failed := a.out.AdapterErr != nil || a.out.CoreErr != nil || !a.commitAsked
	a.mu.Unlock()
	if failed && owner != nil {
		owner.Stop()
	}
	if idle {
		a.finishWhenIdle()
	}
	return escaped
}

// Error identity is enough for the native immediate-return path. Do not run
// arbitrary Is/Unwrap methods while holding setup state or while retiring it.
func sameSubscriptionError(a, b error) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return reflect.ValueOf(a).Comparable() && reflect.ValueOf(b).Comparable() && a == b //nolint:errorlint // Compare only immediate native error identity; Is/Unwrap may run user code while setup state is held.
}

func (a *adapterSubscription) finishWhenIdle() {
	a.mu.Lock()
	finish := a.workExited && a.active == 0 && !a.setupExited && !a.stream.stream.Processing()
	if finish {
		a.setupExited = true
	}
	a.mu.Unlock()
	if finish {
		a.finishSetup()
	}
}

func (a *adapterSubscription) finishSetup() {
	a.mu.Lock()
	e := a.e
	if a.out.AdapterErr == nil && a.out.CoreErr == nil && a.commitAsked && a.nativeClose != nil && a.setup.HandedOff() && !a.stream.stream.Processing() {
		if err := e.commitError(e.ctx); err != nil {
			a.out.AdapterErr = err
		} else {
			a.out.Committed = true // cancellation hook and this cut share mu.
		}
	}
	owner, committed := a.owner, a.out.Committed
	a.mu.Unlock()
	if !committed && owner != nil {
		owner.Stop()
	}
	if !a.stopCancel() {
		<-a.cancelFinished
	}
	a.stopCancel = nil
	e.done()
	e.ctx, e.cancel = nil, nil
	a.setup.FinishInput()
	a.mu.Lock()
	a.e, a.view = nil, nil
	a.mu.Unlock()
	if owner != nil {
		if committed {
			a.stream.stream.Start()
		}
		close(a.gate)
	} else {
		a.stream.Release()
		// No coordinator was started. Released tokens retire the resident
		// synchronously; an illegally retained token keeps its accounting.
		close(a.finished)
	}
}

func (a *adapterSubscription) coordinate() {
	close(a.started)
	<-a.gate
	a.mu.Lock()
	out, run, nativeClose, owner, detach := a.out, a.run, a.nativeClose, a.owner, a.detach
	a.run, a.nativeClose = nil, nil
	a.mu.Unlock()
	if !out.Committed && nativeClose != nil {
		_ = nativeClose()
	}
	run(out)
	run, nativeClose = nil, nil //nolint:ineffassign,wastedassign // Release callback captures before refunding the stream and publishing owner completion.
	a.mu.Lock()
	a.setup, a.owner, a.detach = nil, nil, nil
	a.mu.Unlock()
	a.stream.Release()
	<-a.stream.stream.Done()
	owner.Complete()
	detach()
	close(a.finished)
}

type adapterNativeSubscription interface {
	*sub.HeadSubscription | *sub.LogsSubscription | *sub.ReceiptsSubscription
	Close() error
}

func adapterSubscribe[V adapterNativeSubscription](c *Client, ctx context.Context, kind adapterbridge.SubscriptionKind, defaultPolicy bool, method string, body func(context.Context, sub.Resources) (V, error)) (stream V, err error) {
	a := c.subscriptionAdapter
	if !a.valid() || ctx == nil {
		return stream, errAdapterOperation
	}
	a.mu.Lock()
	marker := bridge.FromContext(ctx)
	if a.sealed || c != a.view || c.owner != a.view.owner || kind != a.kind || !defaultPolicy || a.phase != adapterReady || a.owner == nil || marker == nil || marker.Worker() != a.owner || a.out.AdapterErr != nil {
		a.mu.Unlock()
		return stream, errAdapterOperation
	}
	if err = a.e.commitError(a.e.ctx); err != nil {
		a.out.AdapterErr = err
		a.mu.Unlock()
		return stream, err
	}
	a.phase, a.active, a.out.NativeStarted = adapterNative, a.active+1, true
	setupCtx := a.e.ctx
	a.mu.Unlock()
	defer func() {
		a.mu.Lock()
		a.out.CoreErr = err
		var zero V
		if stream != zero {
			a.nativeClose = stream.Close
		}
		a.mu.Unlock()
		// Native errors retain their core category, unlike protocol failures.
		a.endActive(adapterNativeDone, nil)
	}()
	// The original marker receives progress, but it cannot replace the setup
	// deadline or cancellation context chosen before entry admission.
	setupCtx, progress := c.subscriptionStatus.Start(setupCtx, method, true)
	marker.Bind(a.detach, progress)
	stream, err = body(setupCtx, a.setup.Resources())
	if err != nil {
		progress.StopCore(err)
	}
	return stream, err
}

// Explicit fields keep nondefault callbacks and policy changes out of this
// closed adapter path. A test pins the complete field list for future edits.
func defaultAdapterHeadPolicy(p sub.HeadSubscriptionPolicy) bool {
	d := sub.DefaultHeadSubscriptionPolicy()
	return p.MemoryBytes == d.MemoryBytes && p.WireMessages == d.WireMessages && p.WireBytes == d.WireBytes && p.MaxMessageBytes == d.MaxMessageBytes && p.RetainedNodes == d.RetainedNodes && p.MaxConcurrentRequests == d.MaxConcurrentRequests && p.RequestTimeout == d.RequestTimeout && p.RecoveryTimeout == d.RecoveryTimeout && p.AuditTimeout == d.AuditTimeout && p.TipTTL == d.TipTTL && p.RetryDelay == d.RetryDelay && p.MaxRecoveryAttempts == d.MaxRecoveryAttempts && p.Gate.Initial == d.Gate.Initial && p.Gate.Min == d.Gate.Min && p.Gate.Max == d.Gate.Max && p.Gate.Estimate == nil
}

func defaultAdapterLogsPolicy(p sub.LogsSubscriptionPolicy) bool {
	d := sub.DefaultLogsSubscriptionPolicy()
	return defaultAdapterHeadPolicy(p.Head) && p.MemoryBytes == d.MemoryBytes && p.MaxResponseBytes == d.MaxResponseBytes && p.MaxConcurrentRequests == d.MaxConcurrentRequests && p.RequestTimeout == d.RequestTimeout && p.RecoveryTimeout == d.RecoveryTimeout && p.RetryDelay == d.RetryDelay && p.MaxRecoveryAttempts == d.MaxRecoveryAttempts
}

func defaultAdapterReceiptsPolicy(p sub.ReceiptsSubscriptionPolicy) bool {
	d := sub.DefaultReceiptsSubscriptionPolicy()
	return defaultAdapterHeadPolicy(p.Head) && p.MemoryBytes == d.MemoryBytes && p.MaxResponseBytes == d.MaxResponseBytes && p.MaxConcurrentRequests == d.MaxConcurrentRequests && p.RequestTimeout == d.RequestTimeout && p.RecoveryTimeout == d.RecoveryTimeout && p.RetryDelay == d.RetryDelay && p.MaxRecoveryAttempts == d.MaxRecoveryAttempts
}
