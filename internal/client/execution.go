package client

import (
	"context"

	"github.com/codermaybe/ethguard/internal/rpccall/sourcecapture"
	"github.com/codermaybe/ethguard/internal/sources/pool"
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

// entryError rejects already terminated work before validation or callbacks.
func (e *execution) entryError() error {
	if err := pool.ContextError(e.ctx); err != nil {
		return err
	}
	if e.client.isClosed() {
		return ErrPoolClosed
	}
	return nil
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

// recoverPanic aborts the capture and rethrows a propagated panic. Capture
// publication never masks a panic with a half result.
func (e *execution) recoverPanic() {
	if r := recover(); r != nil {
		e.capture.abort()
		panic(r)
	}
}

// executeOperation is the single unified public operation root.
func executeOperation[V any](c *Client, ctx context.Context, body func(*execution) (V, CallResult, error)) (V, CallResult, error) {
	e := &execution{client: c}
	defer e.done()
	defer e.recoverPanic()
	e.begin(ctx)
	var value V
	var result CallResult
	err := e.entryError()
	if err == nil {
		value, result, err = body(e)
	}
	result.Err = err
	result = e.finish(result)
	return value, result, err
}

// operationContext binds caller work to the owning client's lifecycle and
// supplies the bounded default total operation lifetime used by all entries.
// An existing caller deadline keeps priority; an owner close becomes a
// recognizable pool-closed cancellation cause.
func (c *Client) operationContext(ctx context.Context) (context.Context, context.CancelFunc) {
	bounded, finish := pool.OperationContext(ctx)
	merged, cancel := context.WithCancelCause(bounded)
	stop := context.AfterFunc(c.lifeCtx, func() { cancel(pool.ErrClosed) })
	// AfterFunc is asynchronous; an owner already canceled at entry must
	// participate in the merged context before any local input callback.
	if cause := context.Cause(c.lifeCtx); cause != nil {
		cancel(cause)
	}
	return merged, func() {
		stop()
		cancel(nil)
		finish()
	}
}
