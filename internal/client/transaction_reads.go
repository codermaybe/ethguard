package client

import (
	"context"
	"fmt"
	"strconv"

	"github.com/codermaybe/ethguard/ethapi"
	"github.com/codermaybe/ethguard/internal/client/values"
	objectlog "github.com/codermaybe/ethguard/internal/ethobject/log"
	transactionobject "github.com/codermaybe/ethguard/internal/ethobject/transaction"
	"github.com/codermaybe/ethguard/internal/rpccall/methods"
	"github.com/codermaybe/ethguard/internal/rpcschema/codec"
	"github.com/codermaybe/ethguard/rpc"
)

// TransactionByHash returns the fleet-corroborated transaction for the hash and
// whether the fleet saw it as still pending; ErrNotFound when the
// fleet corroborates no such transaction exists. Pending transactions are
// ordinary corroborated objects here: while they stay pending, honest sources
// hold identical payloads.
func (c *Client) TransactionByHash(ctx context.Context, hash ethapi.Hash) (*ethapi.Transaction, bool, CallResult, error) {
	type txWithPending struct {
		tx      *ethapi.Transaction
		pending bool
	}
	out, result, err := executeOperation(c, ctx, func(e *execution) (txWithPending, CallResult, error) {
		hash, err := validateHash(hash)
		if err != nil {
			return txWithPending{}, CallResult{}, err
		}
		decision, err := e.callTyped(methods.MethodGetTransactionByHash, string(hash))
		if err != nil {
			return txWithPending{}, CallResult{Decision: &decision}, err
		}
		tx, err := values.DecodeTransactionAdmitted(decision.Value)
		if err != nil {
			return txWithPending{}, CallResult{Decision: &decision}, err
		}
		pending, _ := transactionobject.QueryContext(tx)
		return txWithPending{tx: tx, pending: pending}, CallResult{Decision: &decision}, nil
	})
	return out.tx, out.pending, result, err
}

// TransactionCount returns the fleet-corroborated transaction count for an
// immutable block hash. A corroborated JSON null maps to ErrNotFound.
func (c *Client) TransactionCount(ctx context.Context, blockHash ethapi.Hash) (uint, CallResult, error) {
	return executeOperation(c, ctx, func(e *execution) (uint, CallResult, error) {
		blockHash, err := validateHash(blockHash)
		if err != nil {
			return 0, CallResult{}, err
		}
		return e.readTransactionCount(methods.MethodGetBlockTransactionCountByHash, string(blockHash))
	})
}

func (e *execution) readTransactionCount(method, block string) (uint, CallResult, error) {
	decision, err := e.callTyped(method, block)
	result := CallResult{Decision: &decision}
	if err != nil {
		return 0, result, err
	}
	if method == methods.MethodGetBlockTransactionCountByHash && codec.IsJSONNull(decision.Value) {
		return 0, result, rpc.ErrNotFound
	}
	quantity, err := ethapi.NewQuantity(decision.Value)
	if err != nil {
		return 0, result, fmt.Errorf("%w: decode %s: %w", rpc.ErrMalformedResponse, method, err)
	}
	value, err := strconv.ParseUint(string(quantity)[2:], 16, strconv.IntSize)
	if err != nil {
		display := string(quantity)
		if method == methods.MethodGetBlockTransactionCountByHash {
			display, _ = codec.QuantityDecimal(display)
		}
		return 0, result, fmt.Errorf("%w: transaction count out of range %q", rpc.ErrMalformedResponse, display)
	}
	return uint(value), result, nil
}

// TransactionInBlock returns the transaction at an index in an immutable
// block, or ErrNotFound when the block/index has no transaction.
func (c *Client) TransactionInBlock(ctx context.Context, blockHash ethapi.Hash, index uint) (*ethapi.Transaction, CallResult, error) {
	return executeOperation(c, ctx, func(e *execution) (*ethapi.Transaction, CallResult, error) {
		blockHash, err := validateHash(blockHash)
		if err != nil {
			return nil, CallResult{}, err
		}
		decision, err := e.callTyped(methods.MethodGetTransactionByBlockHashAndIndex, string(blockHash), "0x"+strconv.FormatUint(uint64(index), 16))
		if err != nil {
			return nil, CallResult{Decision: &decision}, err
		}
		tx, err := values.DecodeTransactionAdmitted(decision.Value)
		return tx, CallResult{Decision: &decision}, err
	})
}

// TransactionSender returns the sender reported for the transaction at the
// requested immutable block/index. It deliberately performs a fresh RPC read
// and never relies on hidden sender state attached to the transaction value;
// the returned address is the RPC-declared sender at this decision's trust
// level, not a recovered or inclusion-proven identity.
func (c *Client) TransactionSender(ctx context.Context, tx *ethapi.Transaction, blockHash ethapi.Hash, index uint) (ethapi.Address, CallResult, error) {
	return executeOperation(c, ctx, func(e *execution) (ethapi.Address, CallResult, error) {
		// The caller's value is re-validated and its signed-payload hash
		// recomputed before any network contact: a nil, zero-selected,
		// multi-selected, structurally illegal, unsigned, or misdeclared input
		// fails locally instead of binding a foreign sender.
		payload, err := transactionPayload(tx)
		if err != nil {
			return "", CallResult{}, err
		}
		blockHash, err = validateHash(blockHash)
		if err != nil {
			return "", CallResult{}, err
		}
		decision, err := e.callTyped(methods.MethodGetTransactionByBlockHashAndIndex, string(blockHash), "0x"+strconv.FormatUint(uint64(index), 16))
		if err != nil {
			return "", CallResult{Decision: &decision}, err
		}
		remote, err := values.DecodeTransactionAdmitted(decision.Value)
		if err != nil {
			return "", CallResult{Decision: &decision}, err
		}
		declared, err := transactionobject.DeclaredHash(remote)
		if err != nil {
			return "", CallResult{Decision: &decision}, fmt.Errorf("%w: remote transaction hash: %w", rpc.ErrMalformedResponse, err)
		}
		if string(declared) != payload.Hash().Hex() {
			return "", CallResult{Decision: &decision}, fmt.Errorf("%w: remote transaction hash %s does not match input %s", rpc.ErrMalformedResponse, declared, payload.Hash())
		}
		_, from := transactionobject.QueryContext(remote)
		return from, CallResult{Decision: &decision}, nil
	})
}

// PendingTransactionCount returns a node-local observation of the pending
// transaction count. Pending mempools are not a network-wide consensus value.
func (c *Client) PendingTransactionCount(ctx context.Context) (uint, CallResult, error) {
	return executeOperation(c, ctx, func(e *execution) (uint, CallResult, error) {
		return e.readTransactionCount(methods.MethodGetBlockTransactionCountByNumber, "pending")
	})
}

// TransactionReceipt returns the corroborated receipt for the requested
// transaction, or ErrNotFound for a corroborated absence.
func (c *Client) TransactionReceipt(ctx context.Context, hash ethapi.Hash) (*ethapi.Receipt, CallResult, error) {
	return executeOperation(c, ctx, func(e *execution) (*ethapi.Receipt, CallResult, error) {
		hash, err := validateHash(hash)
		if err != nil {
			return nil, CallResult{}, err
		}
		decision, err := e.callTyped(methods.MethodGetTransactionReceipt, string(hash))
		if err != nil {
			return nil, CallResult{Decision: &decision}, err
		}
		receipt, err := values.DecodeReceiptAdmitted(decision.Value)
		return receipt, CallResult{Decision: &decision}, err
	})
}

// FilterLogs returns the fleet-corroborated logs matching q. Range filters are
// pinned to the corroborated reference exactly like any other anchored read —
// the policy rewrites moving tags and defaults missing bounds inside the
// filter object; a blockHash query addresses immutable content directly.
func (c *Client) FilterLogs(ctx context.Context, q ethapi.FilterQuery) ([]ethapi.Log, CallResult, error) {
	return executeOperation(c, ctx, func(e *execution) ([]ethapi.Log, CallResult, error) {
		arg, err := objectlog.FilterArgument(q)
		if err != nil {
			return nil, CallResult{}, err
		}
		decision, err := e.callTyped(methods.MethodGetLogs, arg)
		if err != nil {
			return nil, CallResult{Decision: &decision}, err
		}
		logs, err := values.DecodeLogsAdmitted(decision.Value)
		return logs, CallResult{Decision: &decision}, err
	})
}
