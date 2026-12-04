package client

import (
	"context"
	"errors"
	"time"

	"github.com/codermaybe/ethguard/internal/rpccall/methods"
	"github.com/codermaybe/ethguard/internal/rpccall/sourcecapture"
	"github.com/codermaybe/ethguard/internal/runtime"
	"github.com/codermaybe/ethguard/internal/sources/pool"
	"github.com/codermaybe/ethguard/rpc"
)

// The shared public-operation entry.
//
// Every public business operation — typed reads, writes, anchors, the
// generic Call — passes through here exactly once. The entry owns the facts
// that must be identical across all of them: the capture is bound atomically
// before any validation, the operation's context merges the caller's context
// with the owner lifecycle, the per-call material collector is created only
// for a call with a consumer, the closed gate rejects new work before any
// network contact, and the completion result is published exactly once at
// the outermost layer. Internal sub-operations call shared private
// implementations with explicit state — they never re-enter this entry, so
// an anchor or a reference round can never bind, consume, or publish on a
// capture owned by the outer call.
//
// execution carries one public operation's shared state across its body.
type execution struct {
	client *Client
	// reservation owns the bounded entry and then the whole call, including
	// typed conversion and final publication. Only done releases it;
	// cancellation is not a release.
	reservation *runtime.CallReservation
	tracking    *operationTracking
	// ctx is the merged operation context: the caller's context with the
	// owner lifecycle cancellation attached.
	ctx context.Context
	// cancel releases the merged context; the owner cause is recognizable
	// through context.Cause when the owner fired first.
	cancel func()
	// capture is the caller's result capture; nil when none was bound.
	capture *ResultCapture
	// publishable reports that this operation won the capture binding and
	// must publish the completion result. A losing operation runs its
	// normal business contract and only skips publication.
	publishable bool
	// collector is this call's material collector; nil when collection is
	// off (no explicit per-call material configuration).
	collector *sourcecapture.Capture
}

// begin binds the capture before validation and starts the total deadline.
// Controlled calls attach the owner only after claiming a bounded entry;
// ordinary calls retain their existing merged context and collection order.
func (e *execution) begin(ctx context.Context) {
	e.bindCapture(ctx)
	e.beginContext(ctx)
}

func (e *execution) bindCapture(ctx context.Context) {
	e.capture = captureFromContext(ctx)
	e.publishable = e.capture.bind()
}

func (e *execution) beginContext(ctx context.Context) {
	if e.client.runtime.CallMemoryEnabled() {
		e.ctx, e.cancel = pool.OperationContext(ctx)
		return
	}
	e.ctx, e.cancel = e.client.operationContextObserved(ctx, e.tracking)
}

// attachOwner runs only while the execution holds a bounded entry, before its
// byte waiter becomes visible. The callback is internal cancellation only; its
// completion also precedes entry release so started callbacks cannot outlive
// their metadata ownership and accumulate beyond the entry limit.
func (e *execution) attachOwner() {
	boundedDone := e.cancel
	merged, cancel := context.WithCancelCause(e.ctx)
	callbackDone := make(chan struct{})
	var stop func() bool
	e.ctx = merged
	// Install cleanup before registering the callback. A propagated panic
	// during registration still cleans up the context and its entry.
	e.cancel = func() {
		if stop != nil && !stop() {
			<-callbackDone
		}
		cancel(nil)
		boundedDone()
	}
	stop = context.AfterFunc(e.client.lifeCtx, func() {
		defer close(callbackDone)
		cancel(pool.ErrClosed)
	})
}

// admitRoot is shared by decision roots and raw Sample. It only owns the
// entry/owner/A lifecycle; capture binding, evidence and delivery stay with
// the calling surface. e.ctx already carries the original total deadline.
func (e *execution) admitRoot(ctx context.Context, entry runtime.CallEntry, method string) (rpc.Decision, error) {
	if sourcecapture.CollectorFromContext(ctx) != nil {
		entry = runtime.CallEntryUnsupported
	}
	reservation, decision, err := e.client.runtime.BeginCallEntry(e.ctx, entry, method)
	if err != nil {
		return decision, mapLifecycleError(e.ctx, err)
	}
	e.reservation = reservation
	e.attachOwner()
	if e.client.isClosed() {
		return rpc.Decision{}, ErrPoolClosed
	}
	decision, err = reservation.AwaitAdmission(e.ctx)
	if err != nil {
		return decision, mapLifecycleError(e.ctx, err)
	}
	return rpc.Decision{}, e.commitError(ctx)
}

func (e *execution) collectMaterial(ctx context.Context) {
	// Material collection: the per-call budget is this operation's own.
	// A native operation always publishes its explicit result.
	if cfg, ok := sourcecapture.ConfigFromContext(ctx); ok {
		e.tracking.collect(cfg)
		e.collector = sourcecapture.NewCollector(cfg)
		e.ctx = sourcecapture.WithCollector(e.ctx, e.collector)
	}
}

// done releases context resources and then the reservation after publication.
// The merged context and byte ownership both span the complete operation.
func (e *execution) done() {
	if e.cancel != nil {
		e.cancel()
	}
	if e.reservation != nil || e.tracking != nil {
		// All producers have exited and the delivered snapshots are independent.
		// Drop the private collector/context references before refunding E.
		e.collector, e.ctx, e.cancel = nil, nil, nil
	}
	e.reservation.Release()
	e.tracking.done()
}

// closedGate rejects a new operation on a closed client before any network
// contact. A valid capture still receives this completion result.
func (e *execution) closedGate() (CallResult, error) {
	if !e.client.isClosed() {
		return CallResult{}, nil
	}
	result := CallResult{Err: ErrPoolClosed}
	result = e.finish(result)
	return result, ErrPoolClosed
}

// finish completes the result — attaching this call's material snapshot —
// and publishes it exactly once. A capture that lost its binding is not
// written. The completed result comes back so the caller returns the same
// delivery it published.
func (e *execution) finish(result CallResult) CallResult {
	if e.collector != nil {
		snapshot := e.collector.Snapshot()
		result.SourceEvidence = &snapshot
	}
	if e.publishable {
		e.capture.publish(result)
	}
	return result
}

// operationContext binds a caller's work to the client lifetime without
// binding a result capture or choosing a read/write execution path.
func (c *Client) operationContext(ctx context.Context) (context.Context, func()) {
	return c.operationContextObserved(ctx, nil)
}

func (c *Client) operationContextObserved(ctx context.Context, tracking *operationTracking) (context.Context, func()) {
	bounded, finish := pool.OperationContext(ctx)
	merged, cancel := context.WithCancelCause(bounded)
	drop := tracking.retain()
	stop := context.AfterFunc(c.lifeCtx, func() { defer drop(); cancel(pool.ErrClosed) })
	return merged, func() {
		if stop() {
			drop()
		}
		cancel(nil)
		finish()
	}
}

// mapLifecycleError keeps the two cancellation causes distinguishable: a
// user cancellation or deadline that fired first keeps its context error;
// an owner close that fired first is recognizable as ErrPoolClosed. The
// joined error preserves both matches.
func mapLifecycleError(ctx context.Context, err error) error {
	cause := context.Cause(ctx)
	if cause == nil || !errors.Is(err, context.Canceled) {
		return err
	}
	if errors.Is(cause, pool.ErrClosed) && !errors.Is(err, ErrPoolClosed) {
		return errors.Join(ErrPoolClosed, err)
	}
	return err
}

// recover aborts the capture and rethrows a propagated panic. Capture
// publication never masks a panic with a half result.
func (e *execution) recoverPanic() {
	if r := recover(); r != nil {
		e.capture.abort()
		panic(r)
	}
}

// operation is the full read-shaped entry: it runs body under the shared
// entry rules and returns the business value, the completion result (Err
// identical to the trailing error), and that error. The generic parameter is
// the operation's business value.
func operation[V any](c *Client, ctx context.Context, body func(opCtx context.Context) (V, CallResult, error)) (V, CallResult, error) {
	return executeOperation(c, ctx, runtime.CallEntryUnsupported, "", func(e *execution) (V, CallResult, error) {
		return body(e.ctx)
	})
}

// nativeRead bounds the original borrowed input after whole-call admission
// and before native adapters can encode, clone, or validate variable objects.
func nativeRead[V any](c *Client, ctx context.Context, method string, original []any, body func(*execution) (V, CallResult, error), auxiliary ...any) (V, CallResult, error) {
	return executeOperation(c, ctx, runtime.CallEntryNativeRead, method, func(e *execution) (V, CallResult, error) {
		if e.reservation != nil {
			if err := checkNativeFixedInputs(original); err != nil {
				var zero V
				return zero, CallResult{}, err
			}
		}
		release, err := e.reservation.AcquireProcessing(e.ctx)
		if err != nil {
			var zero V
			return zero, CallResult{}, err
		}
		decision, err := func() (rpc.Decision, error) {
			defer release()
			return e.reservation.CheckInput(method, original, auxiliary...)
		}()
		if err != nil {
			var zero V
			return zero, CallResult{Decision: decisionOf(decision)}, err
		}
		return body(e)
	})
}

func nativeReadPair[A, B any](c *Client, ctx context.Context, method string, original []any, body func(*execution) (A, B, CallResult, error)) (A, B, CallResult, error) {
	out, result, err := nativeRead(c, ctx, method, original, func(e *execution) (pairOf[A, B], CallResult, error) {
		a, b, r, err := body(e)
		return pairOf[A, B]{first: a, second: b}, r, err
	})
	return out.first, out.second, result, err
}

// executeOperation is the one public root. The explicit internal experiment
// admits the complete working set before the body or material collector can
// allocate. Ordinary mode uses the same root and its existing delivery rules.
func executeOperation[V any](c *Client, ctx context.Context, entry runtime.CallEntry, method string, body func(*execution) (V, CallResult, error)) (V, CallResult, error) {
	if c.subscriptionAdapter != nil {
		var zero V
		return zero, CallResult{Err: errAdapterOperation}, errAdapterOperation
	}
	if c.adapter != nil {
		return executeAdapterNative(c, ctx, entry, method, body)
	}
	e := &execution{client: c}
	if c.observation != nil {
		e.tracking = c.observation.claim(c, entry, method, adapterNativeOutput[V]())
	}
	if e.tracking == nil {
		e.tracking = newOperationTracking(c, entry, method, 0, c.observation != nil || c.subscriptionObservation != nil)
	}
	defer e.done()
	defer e.recoverPanic()
	e.begin(ctx)
	controlled := c.runtime.CallMemoryEnabled()
	if !controlled {
		e.collectMaterial(ctx)
	}
	if result, err := e.closedGate(); err != nil {
		var zero V
		return zero, result, err
	}
	if controlled {
		decision, err := e.admitRoot(ctx, entry, method)
		if err != nil {
			var zero V
			result := entryRejection(entry, decision)
			result.Err = err
			result = e.finish(result)
			return zero, result, err
		}
		if cfg, enabled := sourcecapture.ConfigFromContext(ctx); enabled {
			collector, err := e.reservation.PrepareEvidence(e.ctx, cfg)
			if err != nil {
				var zero V
				err = mapLifecycleError(e.ctx, err)
				return zero, e.finish(CallResult{Err: err}), err
			}
			e.collector = collector
			e.ctx = sourcecapture.WithCollector(e.ctx, collector)
		}
	}
	value, result, err := body(e)
	result.Err = err
	if e.reservation != nil {
		delivery := e.prepareDelivery(result)
		if canceled := e.commitError(ctx); canceled != nil {
			var zero V
			value = zero
			delivery.cancel(canceled)
		}
		if e.publishable {
			e.capture.publishOwned(delivery.captured)
		}
		return value, delivery.direct, delivery.direct.Err
	}
	if result.Err != nil {
		result.Err = mapLifecycleError(e.ctx, result.Err)
	}
	result = e.finish(result)
	return value, result, result.Err
}

// Reject before publication in the root's own result shape. Fixed admission
// facts do not imply that a write hash was computed or a submission occurred.
func entryRejection(entry runtime.CallEntry, decision rpc.Decision) CallResult {
	if entry == runtime.CallEntryBroadcast || entry == runtime.CallEntryTransactionSync {
		return CallResult{WriteDecision: &rpc.WriteDecision{Status: rpc.WriteUnknown, Adjudication: decision.Adjudication}}
	}
	return CallResult{Decision: decisionOf(decision)}
}

type preparedDelivery struct {
	direct, captured, audit CallResult
}

// prepareDelivery finishes all snapshots while the one live root owns A/E,
// or the Sync root's cross-round R/E after its final A has been returned.
// Cleanup remains necessary after cancellation or Close, so only this pure
// delivery segment uses WithoutCancel to borrow the same processing gate.
func (e *execution) prepareDelivery(result CallResult) preparedDelivery {
	return e.prepareDeliveryFor(result, false)
}

func (e *execution) prepareDeliveryFor(result CallResult, audit bool) preparedDelivery {
	release, err := e.reservation.AcquireProcessing(context.WithoutCancel(e.ctx))
	if err != nil {
		// A root cannot legitimately lose its reservation before done. Treat a
		// violated owner invariant as an abnormal exit, never a shallow publish.
		panic(err)
	}
	defer release()
	if e.collector != nil {
		snapshot := e.collector.Snapshot()
		result.SourceEvidence = &snapshot
	}
	prepared := preparedDelivery{direct: result}
	if e.publishable {
		prepared.captured = result.cloneForDelivery()
	}
	if audit {
		prepared.audit = result.cloneForDelivery()
	}
	return prepared
}

func (p *preparedDelivery) cancel(err error) {
	p.direct = cancelDelivery(p.direct, err)
	p.captured = cancelDelivery(p.captured, err)
	p.audit = cancelDelivery(p.audit, err)
}

func cancelDelivery(result CallResult, err error) CallResult {
	result.Err = err
	if result.Decision != nil {
		decision := *result.Decision
		decision.Status, decision.Value = rpc.Unknown, nil
		decision.Adjudication.Reason = rpc.ReasonUnassessed
		result.Decision = &decision
	}
	return result
}

// commitError is checked after typed conversion and source cleanup. The
// merged cause preserves caller/owner ordering; the direct checks also cover
// an expired deadline or owner close whose cancellation callback is pending.
// Nothing checks cancellation again after the completed value is published.
func (e *execution) commitError(caller context.Context) error {
	if err := e.ctx.Err(); err != nil {
		return mapLifecycleError(e.ctx, err)
	}
	if err := caller.Err(); err != nil {
		return err
	}
	if deadline, ok := e.ctx.Deadline(); ok && !time.Now().Before(deadline) {
		return context.DeadlineExceeded
	}
	if e.client.isClosed() {
		return errors.Join(ErrPoolClosed, context.Canceled)
	}
	return nil
}

// operationPair is the entry for reads with two business values (the
// pending-flagged transaction read). It rides the single-value entry with a
// transient pair, so the entry rules stay defined exactly once.
func operationPair[A, B any](c *Client, ctx context.Context, body func(opCtx context.Context) (A, B, CallResult, error)) (A, B, CallResult, error) {
	out, result, err := operation(c, ctx, func(opCtx context.Context) (pairOf[A, B], CallResult, error) {
		a, b, r, bodyErr := body(opCtx)
		return pairOf[A, B]{first: a, second: b}, r, bodyErr
	})
	return out.first, out.second, result, err
}

type pairOf[A, B any] struct {
	first  A
	second B
}

// writeOperation is the write-shaped entry: the body returns the broadcast
// result, the entry publishes and returns it with the mapped error.
func writeOperation(c *Client, ctx context.Context, body func(*execution) (CallResult, error)) (CallResult, error) {
	_, result, err := executeOperation(c, ctx, runtime.CallEntryBroadcast, methods.MethodSendRawTransaction, func(e *execution) (struct{}, CallResult, error) {
		result, err := body(e)
		return struct{}{}, result, err
	})
	return result, err
}

// establishAnchor is the shared private anchor execution: it establishes the
// reference for tag through the client's service and delivers the evidence
// explicitly to the caller. It does not reenter a public operation, so no
// nested capture binding and no early
// completion can happen. An empty tag means the default reference. Each call
// establishes afresh and keeps any partial evidence beside the error.
func (c *Client) establishAnchor(ctx context.Context, tag string, reservation *runtime.CallReservation) (rpc.ReferenceEvidence, error) {
	return c.runtime.Anchor(ctx, tag, reservation)
}
