package client

import (
	"context"
	"fmt"
	"math/big"
	"sync"

	"github.com/codermaybe/ethguard/ethapi"
	"github.com/codermaybe/ethguard/internal/client/adapterbridge"
	"github.com/codermaybe/ethguard/internal/rpccall/sourcecapture"
	"github.com/codermaybe/ethguard/internal/runtime"
	"github.com/codermaybe/ethguard/rpc"
)

var errAdapterOperation = fmt.Errorf("ethguard: adapter requires its exact live operation phase: %w", rpc.ErrInvalidRequest)

type adapterPhase uint8

const (
	adapterFresh adapterPhase = iota
	adapterPreparing
	adapterConvertingInput
	adapterReady
	adapterNative
	adapterNativeDone
	adapterFinishing
	adapterFinished
	adapterFailed
)

// The shell and view are created only after A/R admission. Callbacks are
// synchronous. If an invalid caller escapes a callback, sealing never waits or
// refunds its live work: the final active callback performs the actual cleanup.
type adapterExecution struct {
	mu              sync.Mutex
	e               *execution
	view            *Client
	ctx             context.Context
	caller          context.Context
	declaration     adapterbridge.Declaration
	entry           runtime.CallEntry
	phase           adapterPhase
	active          int
	sealed, cleaned bool
	nativeStarted   bool
	result          CallResult
	adapterErr      error
	binary          *adapterBinary
}

func adapterDeclaration(declaration adapterbridge.Declaration) (runtime.CallEntry, runtime.AdapterOutput, error) {
	var entry runtime.CallEntry
	switch declaration.Kind {
	case adapterbridge.NativeRead:
		entry = runtime.CallEntryNativeRead
	case adapterbridge.Broadcast:
		entry = runtime.CallEntryBroadcast
	case adapterbridge.TransactionSync:
		entry = runtime.CallEntryTransactionSync
	default:
		return 0, 0, errAdapterOperation
	}
	if declaration.LibraryBinary && declaration.Kind == adapterbridge.NativeRead {
		return 0, 0, errAdapterOperation
	}
	var output runtime.AdapterOutput
	switch declaration.Output {
	case adapterbridge.Identity:
		output = runtime.AdapterIdentity
	case adapterbridge.Header:
		output = runtime.AdapterHeader
	case adapterbridge.FullBlock:
		output = runtime.AdapterFullBlock
	case adapterbridge.Transaction:
		output = runtime.AdapterTransaction
	case adapterbridge.Receipt:
		output = runtime.AdapterReceipt
	case adapterbridge.BlockReceipts:
		output = runtime.AdapterBlockReceipts
	case adapterbridge.Logs:
		output = runtime.AdapterLogs
	case adapterbridge.FeeHistory:
		output = runtime.AdapterFeeHistory
	case adapterbridge.Simulate:
		output = runtime.AdapterSimulate
	case adapterbridge.SyncProgress:
		output = runtime.AdapterSyncProgress
	default:
		return 0, 0, errAdapterOperation
	}
	return entry, output, nil
}

func adapterNativeOutput[V any]() adapterbridge.OutputKind {
	switch any((*V)(nil)).(type) {
	case **ethapi.Header:
		return adapterbridge.Header
	case **ethapi.Block:
		return adapterbridge.FullBlock
	case **ethapi.Transaction, *pairOf[*ethapi.Transaction, bool]:
		return adapterbridge.Transaction
	case **ethapi.Receipt:
		return adapterbridge.Receipt
	case *[]ethapi.Receipt:
		return adapterbridge.BlockReceipts
	case *[]ethapi.Log:
		return adapterbridge.Logs
	case **ethapi.FeeHistoryResult:
		return adapterbridge.FeeHistory
	case *[]ethapi.SimulateBlock:
		return adapterbridge.Simulate
	case **ethapi.SyncProgress:
		return adapterbridge.SyncProgress
	case **big.Int, *uint64, *uint, *bool, *[]byte, *ethapi.Address, *struct{}:
		return adapterbridge.Identity
	default:
		return 0
	}
}

// TryAdapterOperation owns the complete adapter/native lifetime. Ordinary mode
// does absolutely no work, allowing the adapter to retain its original order.
func (c *Client) TryAdapterOperation(ctx context.Context, declaration adapterbridge.Declaration, work func(context.Context, *Client, adapterbridge.Scope) error, observe func(context.Context, CallResult, adapterbridge.Outcome)) (out adapterbridge.Outcome) {
	if c == nil || c.owner == nil || c.runtime == nil || !c.runtime.CallMemoryEnabled() {
		return out
	}
	out.Handled = true
	observeResult := func(result CallResult) {
		if observe != nil {
			func() { defer func() { _ = recover() }(); observe(ctx, result, out) }()
		}
	}
	entry, output, err := adapterDeclaration(declaration)
	if err == nil && (c.adapter != nil || c.subscriptionAdapter != nil || work == nil || ctx == nil) {
		err = errAdapterOperation
	}
	if err != nil {
		out.AdapterErr = err
		observeResult(CallResult{})
		return out
	}
	e := &execution{client: c}
	e.beginContext(ctx)
	owned := false
	defer func() {
		if !owned {
			e.done()
		}
	}()
	if sourcecapture.FromContext(ctx) != nil {
		out.AdapterErr = errAdapterOperation
		observeResult(CallResult{})
		return out
	}
	reservation, _, err := c.runtime.BeginAdapterCallEntry(e.ctx, entry, declaration.Method, output)
	if err != nil {
		out.AdapterErr = mapLifecycleError(e.ctx, err)
		observeResult(CallResult{})
		return out
	}
	e.reservation = reservation
	e.attachOwner()
	if c.isClosed() {
		out.AdapterErr = ErrPoolClosed
		observeResult(CallResult{})
		return out
	}
	if _, err = reservation.AwaitAdmission(e.ctx); err != nil {
		out.AdapterErr = mapLifecycleError(e.ctx, err)
		observeResult(CallResult{})
		return out
	}
	if err = e.commitError(ctx); err != nil {
		out.AdapterErr = err
		observeResult(CallResult{})
		return out
	}
	a := &adapterExecution{e: e, ctx: e.ctx, caller: ctx, declaration: declaration, entry: entry}
	a.view = &Client{owner: c.owner, adapter: a}
	e.client = a.view
	owned = true
	defer a.seal()
	defer e.recoverPanic()
	workErr := work(a.ctx, a.view, a)
	a.mu.Lock()
	out.NativeStarted = a.nativeStarted
	out.AdapterErr = a.adapterErr
	if out.AdapterErr == nil {
		out.AdapterErr = workErr
	}
	valid := a.active == 0 && (a.phase == adapterFinished || !a.nativeStarted && a.phase == adapterFailed)
	if !valid && out.AdapterErr == nil {
		out.AdapterErr = errAdapterOperation
	}
	result := a.result
	a.mu.Unlock()
	if !out.NativeStarted {
		observeResult(CallResult{})
		return out
	}
	if !valid {
		out.CoreErr = result.Err
		return out
	}
	delivery := e.prepareDeliveryFor(result, observe != nil)
	if canceled := e.commitError(ctx); canceled != nil {
		delivery.cancel(canceled)
	}
	out.CoreErr = delivery.direct.Err
	if e.publishable {
		e.capture.publishOwned(delivery.captured)
	}
	observeResult(delivery.audit)
	return out
}

func (a *adapterExecution) finishActive(phase adapterPhase, err error) {
	a.mu.Lock()
	a.active--
	a.phase = phase
	if err != nil && a.adapterErr == nil {
		a.adapterErr = err
	}
	cleanup := a.sealed && a.active == 0 && !a.cleaned
	if cleanup {
		a.cleaned = true
		a.clearLocked()
	}
	a.mu.Unlock()
	if cleanup {
		a.e.capture.abort()
		a.e.done()
	}
}

func (a *adapterExecution) clearLocked() {
	if a.binary != nil {
		a.binary.encode = nil
		a.binary = nil
	}
	a.result = CallResult{}
	a.ctx, a.caller = nil, nil
}

func (a *adapterExecution) seal() {
	a.mu.Lock()
	a.sealed = true
	cleanup := a.active == 0 && !a.cleaned
	if cleanup {
		a.cleaned = true
		a.clearLocked()
	}
	a.mu.Unlock()
	if cleanup {
		a.e.capture.abort()
		a.e.done()
	}
}

func (a *adapterExecution) Prepare(check func(adapterbridge.InputLimits) error, convert func() error) (err error) {
	a.mu.Lock()
	if a.sealed || a.phase != adapterFresh || check == nil || convert == nil {
		a.mu.Unlock()
		return errAdapterOperation
	}
	a.phase, a.active = adapterPreparing, a.active+1
	a.mu.Unlock()
	completed := false
	defer func() {
		phase := adapterFailed
		if completed && err == nil {
			phase = adapterReady
		}
		a.finishActive(phase, err)
	}()
	release, err := a.e.reservation.AcquireProcessing(a.ctx)
	if err != nil {
		return mapLifecycleError(a.ctx, err)
	}
	defer release()
	limits := a.e.reservation.AdapterLimits()
	if err = check(adapterbridge.InputLimits{MaxBytes: limits.MaxBytes, MaxItems: limits.MaxItems, MaxDepth: limits.MaxDepth, MaxDependencies: limits.MaxDependencies}); err != nil {
		return err
	}
	a.mu.Lock()
	if a.sealed {
		a.mu.Unlock()
		return errAdapterOperation
	}
	a.phase = adapterConvertingInput
	a.mu.Unlock()
	err = convert()
	completed = true
	return err
}

func (a *adapterExecution) Finish(convert func() error) (err error) {
	a.mu.Lock()
	if a.sealed || a.phase != adapterNativeDone || convert == nil {
		a.mu.Unlock()
		return errAdapterOperation
	}
	a.phase, a.active = adapterFinishing, a.active+1
	a.mu.Unlock()
	defer func() { a.finishActive(adapterFinished, err) }()
	release, err := a.e.reservation.AcquireProcessing(context.WithoutCancel(a.ctx))
	if err != nil {
		return err
	}
	defer release()
	return convert()
}

func executeAdapterNative[V any](c *Client, ctx context.Context, entry runtime.CallEntry, method string, body func(*execution) (V, CallResult, error)) (value V, result CallResult, err error) {
	a := c.adapter
	a.mu.Lock()
	if a.sealed || c != a.view || c.owner != a.e.client.owner || ctx != a.ctx || a.phase != adapterReady || a.nativeStarted || entry != a.entry || method != a.declaration.Method || adapterNativeOutput[V]() != a.declaration.Output {
		a.mu.Unlock()
		return value, CallResult{Err: errAdapterOperation}, errAdapterOperation
	}
	// Preparation may have observed cancellation or Close after borrowing D.
	// Until this cut succeeds, the caller's native capture must stay unbound.
	if canceled := a.e.commitError(a.caller); canceled != nil {
		a.phase, a.adapterErr = adapterFailed, canceled
		a.mu.Unlock()
		return value, CallResult{Err: canceled}, canceled
	}
	a.phase, a.active, a.nativeStarted = adapterNative, a.active+1, true
	a.mu.Unlock()
	defer func() {
		result.Err = err
		a.mu.Lock()
		a.result = result
		a.mu.Unlock()
		a.finishActive(adapterNativeDone, nil)
	}()
	e := a.e
	e.bindCapture(a.caller)
	if cfg, enabled := sourcecapture.ConfigFromContext(a.caller); enabled {
		sourceCapture, evidenceErr := e.reservation.PrepareEvidence(e.ctx, cfg)
		if evidenceErr != nil {
			err = mapLifecycleError(e.ctx, evidenceErr)
			return value, CallResult{Err: err}, err
		}
		e.sourceCapture = sourceCapture
		e.ctx = sourcecapture.WithCapture(e.ctx, sourceCapture)
	}
	return body(e)
}

type adapterBinary struct {
	owner  *adapterExecution
	encode func() ([]byte, error) // guarded by owner.mu
}

func (*adapterBinary) MarshalBinary() ([]byte, error) { return nil, errAdapterOperation }

func (a *adapterExecution) LibraryBinary(encode func() ([]byte, error)) (adapterbridge.BinaryTransaction, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.sealed || a.phase != adapterConvertingInput || !a.declaration.LibraryBinary || a.binary != nil || encode == nil {
		return nil, errAdapterOperation
	}
	token := &adapterBinary{owner: a, encode: encode}
	a.binary = token
	return token, nil
}

// encodeTransaction recognizes only the exact token registered on this view.
// The caller supplies the actual Broadcast child in a Sync session.
func (e *execution) encodeTransaction(tx BinaryTransaction, reservation *runtime.CallReservation) ([]byte, error) {
	token, library := tx.(*adapterBinary)
	a := e.client.adapter
	if !library {
		if a != nil {
			return nil, errAdapterOperation
		}
		return encodeBinaryTransaction(tx, reservation != nil)
	}
	if a == nil || token == nil || token.owner != a {
		return nil, errAdapterOperation
	}
	a.mu.Lock()
	if a.sealed || a.phase != adapterNative || a.binary != token || token.encode == nil || !a.declaration.LibraryBinary {
		a.mu.Unlock()
		return nil, errAdapterOperation
	}
	encode := token.encode
	token.encode = nil
	a.mu.Unlock()
	release, err := reservation.AcquireProcessing(e.ctx)
	if err != nil {
		return nil, err
	}
	defer release()
	raw, err := encode()
	if err != nil {
		return nil, fmt.Errorf("%w: encode transaction", rpc.ErrInvalidRequest)
	}
	if len(raw) == 0 {
		return nil, fmt.Errorf("%w: empty raw transaction", rpc.ErrInvalidRequest)
	}
	return raw, nil
}
