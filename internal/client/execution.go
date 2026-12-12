package client

import (
	"context"
	"errors"

	"github.com/codermaybe/ethguard/internal/rpccall/sourcecapture"
	"github.com/codermaybe/ethguard/internal/sources/pool"
	"github.com/codermaybe/ethguard/rpc"
)

// The shared public-operation entry.
//
// Every public business operation — typed reads, writes, anchors, the
// generic Call — passes through here exactly once. The entry owns the facts
// that must be identical across all of them: the capture is bound atomically
// before any validation, the operation's context merges the caller's context
// with the owner lifecycle, the per-call material capture is created only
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
	// sourceCapture retains this call's source material; nil when collection is
	// off (no explicit per-call material configuration).
	sourceCapture *sourcecapture.Capture
}

// begin binds the capture before validation and starts the merged context.
func (e *execution) begin(ctx context.Context) {
	e.capture = captureFromContext(ctx)
	e.publishable = e.capture.bind()
	e.ctx, e.cancel = e.client.operationContext(ctx)
	if cfg, ok := sourcecapture.ConfigFromContext(ctx); ok {
		e.sourceCapture = sourcecapture.New(cfg)
		e.ctx = sourcecapture.WithCapture(e.ctx, e.sourceCapture)
	}
}

// done releases context resources after publication.
func (e *execution) done() {
	if e.cancel != nil {
		e.cancel()
	}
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
	if e.sourceCapture != nil {
		snapshot := e.sourceCapture.Snapshot()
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
	bounded, finish := pool.OperationContext(ctx)
	merged, cancel := context.WithCancelCause(bounded)
	stop := context.AfterFunc(c.lifeCtx, func() { cancel(pool.ErrClosed) })
	return merged, func() {
		stop()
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

// recoverPanic aborts the capture and rethrows a propagated panic. Capture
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
	return executeOperation(c, ctx, func(e *execution) (V, CallResult, error) {
		return body(e.ctx)
	})
}

func nativeRead[V any](c *Client, ctx context.Context, body func(*execution) (V, CallResult, error)) (V, CallResult, error) {
	return executeOperation(c, ctx, body)
}

func nativeReadPair[A, B any](c *Client, ctx context.Context, body func(*execution) (A, B, CallResult, error)) (A, B, CallResult, error) {
	out, result, err := executeOperation(c, ctx, func(e *execution) (pairOf[A, B], CallResult, error) {
		a, b, r, err := body(e)
		return pairOf[A, B]{first: a, second: b}, r, err
	})
	return out.first, out.second, result, err
}

// executeOperation is the single unified public operation root.
func executeOperation[V any](c *Client, ctx context.Context, body func(*execution) (V, CallResult, error)) (V, CallResult, error) {
	e := &execution{client: c}
	defer e.done()
	defer e.recoverPanic()
	e.begin(ctx)
	if result, err := e.closedGate(); err != nil {
		var zero V
		return zero, result, err
	}
	value, result, err := body(e)
	result.Err = err
	if result.Err != nil {
		result.Err = mapLifecycleError(e.ctx, result.Err)
	}
	result = e.finish(result)
	return value, result, result.Err
}

type pairOf[A, B any] struct {
	first  A
	second B
}

// writeOperation is the write-shaped entry: the body returns the broadcast
// result, the entry publishes and returns it with the mapped error.
func writeOperation(c *Client, ctx context.Context, body func(*execution) (CallResult, error)) (CallResult, error) {
	_, result, err := executeOperation(c, ctx, func(e *execution) (struct{}, CallResult, error) {
		result, err := body(e)
		return struct{}{}, result, err
	})
	return result, err
}

// establishAnchor is the shared private anchor execution: it establishes the
// reference for tag through the client's service and delivers the evidence
// explicitly to the caller. It does not reenter a public operation, so no
// nested capture binding and no early completion can happen. An empty tag means
// the default reference. Each call establishes afresh and keeps any partial
// evidence beside the error.
func (c *Client) establishAnchor(ctx context.Context, tag string) (rpc.ReferenceEvidence, error) {
	return c.runtime.Anchor(ctx, tag)
}
