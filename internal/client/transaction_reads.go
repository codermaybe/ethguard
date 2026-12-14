package client

import (
	"bytes"
	"context"
	"fmt"
	"math/big"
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
		tx, pending, err := values.DecodeTransactionAdmitted(decision.Value)
		if err != nil {
			return txWithPending{}, CallResult{Decision: &decision}, err
		}
		declared, err := transactionobject.DeclaredHash(tx)
		if err != nil || declared != hash {
			got := string(declared)
			if err != nil {
				got = err.Error()
			}
			return txWithPending{}, CallResult{Decision: &decision}, fmt.Errorf("%w: transaction hash %s does not match requested hash %s",
				rpc.ErrMalformedResponse, got, hash)
		}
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
		decision, err := e.callTyped(methods.MethodGetBlockTransactionCountByHash, string(blockHash))
		if err != nil {
			return 0, CallResult{Decision: &decision}, err
		}
		if bytes.Equal(bytes.TrimSpace(decision.Value), []byte("null")) {
			return 0, CallResult{Decision: &decision}, rpc.ErrNotFound
		}
		decimal, err := c.Normalize(methods.MethodGetBlockTransactionCountByHash, decision.Value)
		if err != nil {
			return 0, CallResult{Decision: &decision}, fmt.Errorf("%w: decode %s: %v", rpc.ErrMalformedResponse, methods.MethodGetBlockTransactionCountByHash, err)
		}
		value, ok := new(big.Int).SetString(decimal, 10)
		if !ok || !value.IsUint64() || (strconv.IntSize == 32 && value.BitLen() > 32) {
			return 0, CallResult{Decision: &decision}, fmt.Errorf("%w: transaction count out of range %q", rpc.ErrMalformedResponse, decimal)
		}
		return uint(value.Uint64()), CallResult{Decision: &decision}, nil
	})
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
		decoded, err := values.DecodeTransactionInBlockAdmitted(decision.Value, blockHash, uint64(index))
		if err != nil {
			return nil, CallResult{Decision: &decision}, err
		}
		return decoded.Tx, CallResult{Decision: &decision}, nil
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
		decoded, err := values.DecodeTransactionInBlockAdmitted(decision.Value, blockHash, uint64(index))
		if err != nil {
			return "", CallResult{Decision: &decision}, err
		}
		if string(decoded.TxHash) != payload.Hash().Hex() {
			return "", CallResult{Decision: &decision}, fmt.Errorf("%w: remote transaction hash %s does not match input %s", rpc.ErrMalformedResponse, decoded.TxHash, payload.Hash())
		}
		if !decoded.HasFrom {
			return "", CallResult{Decision: &decision}, fmt.Errorf("%w: transaction response has no sender", rpc.ErrMalformedResponse)
		}
		return decoded.From, CallResult{Decision: &decision}, nil
	})
}

// PendingTransactionCount returns a node-local observation of the pending
// transaction count. Pending mempools are not a network-wide consensus value.
func (c *Client) PendingTransactionCount(ctx context.Context) (uint, CallResult, error) {
	return executeOperation(c, ctx, func(e *execution) (uint, CallResult, error) {
		decision, err := e.callTyped(methods.MethodGetBlockTransactionCountByNumber, "pending")
		if err != nil {
			return 0, CallResult{Decision: &decision}, err
		}
		quantity, err := codec.CanonicalQuantity(decision.Value)
		if err != nil {
			return 0, CallResult{Decision: &decision}, fmt.Errorf("%w: decode %s: %w", rpc.ErrMalformedResponse, methods.MethodGetBlockTransactionCountByNumber, err)
		}
		value, err := strconv.ParseUint(quantity[2:], 16, strconv.IntSize)
		if err != nil {
			return 0, CallResult{Decision: &decision}, fmt.Errorf("%w: transaction count out of range %q", rpc.ErrMalformedResponse, quantity)
		}
		return uint(value), CallResult{Decision: &decision}, nil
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
