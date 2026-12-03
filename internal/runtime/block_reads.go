package runtime

import (
	"context"
	"strings"

	"github.com/codermaybe/ethguard/ethapi"
	"github.com/codermaybe/ethguard/internal/client/values"
	"github.com/codermaybe/ethguard/internal/rpccall/methods"
	"github.com/codermaybe/ethguard/internal/rpcschema/codec"
	"github.com/codermaybe/ethguard/rpc"
)

// Block lets the registered read plan establish and bind the block reference.
func (r *Runtime) Block(ctx context.Context, ref string, scopes ...*CallReservation) (*ethapi.Block, *rpc.Decision, error) {
	scope, err := r.nativeReservation(scopes)
	if err != nil {
		decision := r.callRejection(err)
		return nil, &decision, err
	}
	decision, err := r.readBlock(ctx, ref, true, scope)
	if err != nil {
		return nil, &decision, err
	}
	release, err := scope.AcquireProcessing(ctx)
	if err != nil {
		return nil, &decision, err
	}
	defer release()
	block, err := values.DecodeBlockAdmitted(decision.Value)
	return block, &decision, err
}

func (r *Runtime) Header(ctx context.Context, ref string, scopes ...*CallReservation) (*ethapi.Header, *rpc.Decision, error) {
	scope, err := r.nativeReservation(scopes)
	if err != nil {
		decision := r.callRejection(err)
		return nil, &decision, err
	}
	decision, err := r.readBlock(ctx, ref, false, scope)
	if err != nil {
		return nil, &decision, err
	}
	release, err := scope.AcquireProcessing(ctx)
	if err != nil {
		return nil, &decision, err
	}
	defer release()
	header, err := values.DecodeBlockHeaderOnly(decision.Value)
	return header, &decision, err
}

func (r *Runtime) readBlock(ctx context.Context, ref string, full bool, scope *CallReservation) (rpc.Decision, error) {
	method := methods.MethodGetBlockByNumber
	if codec.IsLowerFixedHex(strings.ToLower(ref), 64) {
		method = methods.MethodGetBlockByHash
	}
	return r.ReadStrict(ctx, rpc.Request{Method: method, Params: []any{ref, full}}, scope)
}

// TransactionReceipt is shared by the public read and synchronous write. The
// receipt plan owns transaction binding and current inclusion evidence.
func (r *Runtime) TransactionReceipt(ctx context.Context, hash ethapi.Hash, scopes ...*CallReservation) (*ethapi.Receipt, *rpc.Decision, error) {
	scope, err := r.nativeReservation(scopes)
	if err != nil {
		decision := r.callRejection(err)
		return nil, &decision, err
	}
	decision, err := r.ReadStrict(ctx, rpc.Request{Method: methods.MethodGetTransactionReceipt, Params: []any{string(hash)}}, scope)
	if err != nil {
		return nil, &decision, err
	}
	release, err := scope.AcquireProcessing(ctx)
	if err != nil {
		return nil, &decision, err
	}
	defer release()
	receipt, err := values.DecodeReceiptAdmitted(decision.Value)
	return receipt, &decision, err
}

func (r *Runtime) BlockReceipts(ctx context.Context, ref ethapi.BlockReference, scopes ...*CallReservation) ([]ethapi.Receipt, *rpc.Decision, error) {
	scope, err := r.nativeReservation(scopes)
	if err != nil {
		decision := r.callRejection(err)
		return nil, &decision, err
	}
	arg, err := methods.BlockReceiptsArgument(ref)
	if err != nil {
		return nil, nil, err
	}
	decision, err := r.ReadStrict(ctx, rpc.Request{Method: methods.MethodGetBlockReceipts, Params: []any{arg}}, scope)
	if err != nil {
		return nil, &decision, err
	}
	release, err := scope.AcquireProcessing(ctx)
	if err != nil {
		return nil, &decision, err
	}
	defer release()
	receipts, err := values.DecodeReceiptsAdmitted(decision.Value)
	return receipts, &decision, err
}

// The optional argument preserves ordinary internal subscription/write callers.
// Controlled native roots always supply their one live reservation explicitly.
func (r *Runtime) nativeReservation(scopes []*CallReservation) (*CallReservation, error) {
	if len(scopes) > 1 {
		return nil, errCallReservation
	}
	var scope *CallReservation
	if len(scopes) == 1 {
		scope = scopes[0]
	}
	if r.CallMemoryEnabled() && (scope == nil || scope.owner != r) || !r.CallMemoryEnabled() && scope != nil {
		return nil, errCallReservation
	}
	return scope, nil
}
