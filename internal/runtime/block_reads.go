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
func (r *Runtime) Block(ctx context.Context, ref string) (*ethapi.Block, *rpc.Decision, error) {
	decision, err := r.readBlock(ctx, ref, true)
	if err != nil {
		return nil, &decision, err
	}
	block, err := values.DecodeBlockAdmitted(decision.Value)
	return block, &decision, err
}

func (r *Runtime) Header(ctx context.Context, ref string) (*ethapi.Header, *rpc.Decision, error) {
	decision, err := r.readBlock(ctx, ref, false)
	if err != nil {
		return nil, &decision, err
	}
	header, err := values.DecodeBlockHeaderOnly(decision.Value)
	return header, &decision, err
}

func (r *Runtime) readBlock(ctx context.Context, ref string, full bool) (rpc.Decision, error) {
	method := methods.MethodGetBlockByNumber
	if codec.IsLowerFixedHex(strings.ToLower(ref), 64) {
		method = methods.MethodGetBlockByHash
	}
	return r.ReadStrict(ctx, rpc.Request{Method: method, Params: []any{ref, full}}, nil)
}

// TransactionReceipt is shared by the public read and synchronous write. The
// receipt plan owns transaction binding and current inclusion evidence.
func (r *Runtime) TransactionReceipt(ctx context.Context, hash ethapi.Hash) (*ethapi.Receipt, *rpc.Decision, error) {
	decision, err := r.ReadStrict(ctx, rpc.Request{Method: methods.MethodGetTransactionReceipt, Params: []any{string(hash)}}, nil)
	if err != nil {
		return nil, &decision, err
	}
	receipt, err := values.DecodeReceiptAdmitted(decision.Value)
	return receipt, &decision, err
}

func (r *Runtime) BlockReceipts(ctx context.Context, ref ethapi.BlockReference) ([]ethapi.Receipt, *rpc.Decision, error) {
	arg, err := methods.BlockReceiptsArgument(ref)
	if err != nil {
		return nil, nil, err
	}
	decision, err := r.ReadStrict(ctx, rpc.Request{Method: methods.MethodGetBlockReceipts, Params: []any{arg}}, nil)
	if err != nil {
		return nil, &decision, err
	}
	receipts, err := values.DecodeReceiptsAdmitted(decision.Value)
	return receipts, &decision, err
}
