package client

import (
	"context"
	"encoding/json"
	"fmt"
	"math/big"
	"strings"

	"github.com/codermaybe/ethguard/ethapi"
	"github.com/codermaybe/ethguard/internal/client/values"
	"github.com/codermaybe/ethguard/internal/rpccall/methods"
	"github.com/codermaybe/ethguard/internal/rpcschema/codec"
	"github.com/codermaybe/ethguard/rpc"
)

// BlockByHash returns the corroborated block with the given hash.
func (c *Client) BlockByHash(ctx context.Context, hash ethapi.Hash) (*ethapi.Block, CallResult, error) {
	return executeOperation(c, ctx, func(e *execution) (*ethapi.Block, CallResult, error) {
		hash, err := validateHash(hash)
		if err != nil {
			return nil, CallResult{}, err
		}
		return e.readBlock(methods.MethodGetBlockByHash, string(hash))
	})
}

// BlockByNumber returns the corroborated block at number. Nil requests the
// latest common reference. Negative values preserve the geth tag conventions.
func (c *Client) BlockByNumber(ctx context.Context, number *big.Int) (*ethapi.Block, CallResult, error) {
	return executeOperation(c, ctx, func(e *execution) (*ethapi.Block, CallResult, error) {
		arg, err := blockProjectionArg(number, "block")
		if err != nil {
			return nil, CallResult{}, err
		}
		return e.readBlock(methods.MethodGetBlockByNumber, arg)
	})
}

// HeaderByHash requests only the header of the corroborated block.
func (c *Client) HeaderByHash(ctx context.Context, hash ethapi.Hash) (*ethapi.Header, CallResult, error) {
	return executeOperation(c, ctx, func(e *execution) (*ethapi.Header, CallResult, error) {
		hash, err := validateHash(hash)
		if err != nil {
			return nil, CallResult{}, err
		}
		return e.readHeader(methods.MethodGetBlockByHash, string(hash))
	})
}

// HeaderByNumber follows the same reference rules as BlockByNumber while
// requesting only the header.
func (c *Client) HeaderByNumber(ctx context.Context, number *big.Int) (*ethapi.Header, CallResult, error) {
	return executeOperation(c, ctx, func(e *execution) (*ethapi.Header, CallResult, error) {
		arg, err := blockProjectionArg(number, "header")
		if err != nil {
			return nil, CallResult{}, err
		}
		return e.readHeader(methods.MethodGetBlockByNumber, arg)
	})
}

func (e *execution) readBlock(method, ref string) (*ethapi.Block, CallResult, error) {
	decision, err := e.callTyped(method, ref, true)
	if err != nil {
		return nil, CallResult{Decision: &decision}, err
	}
	block, err := values.DecodeBlockAdmitted(decision.Value)
	return block, CallResult{Decision: &decision}, err
}

func (e *execution) readHeader(method, ref string) (*ethapi.Header, CallResult, error) {
	decision, err := e.callTyped(method, ref, false)
	if err != nil {
		return nil, CallResult{Decision: &decision}, err
	}
	header, err := values.DecodeBlockHeaderOnly(decision.Value)
	return header, CallResult{Decision: &decision}, err
}

func blockProjectionArg(number *big.Int, kind string) (string, error) {
	if number != nil && number.Sign() >= 0 && !number.IsUint64() {
		return "", fmt.Errorf("block number exceeds supported height range: %w", ErrInvalidRequest)
	}
	arg, err := checkedBlockNumArg(number)
	if err == nil && arg == "pending" {
		return "", fmt.Errorf("ethguard: pending %s typed projection is not supported: %w", kind, ErrInvalidRequest)
	}
	return arg, err
}

// BlockNumber reports the height of the latest complete header accepted by
// the fixed source rule. The same method plan serves typed and raw callers.
func (c *Client) BlockNumber(ctx context.Context) (uint64, CallResult, error) {
	return executeOperation(c, ctx, func(e *execution) (uint64, CallResult, error) {
		value, result, err := e.readQuantity(methods.MethodBlockNumber)
		if err != nil {
			return 0, result, err
		}
		if !value.IsUint64() {
			return 0, result, fmt.Errorf("%w: block height exceeds uint64", rpc.ErrMalformedResponse)
		}
		return value.Uint64(), result, nil
	})
}

// BlockReceipts returns the corroborated receipt list for a hash, height, or
// moving tag. The read plan binds every receipt to the requested block.
func (c *Client) BlockReceipts(ctx context.Context, blockRef ethapi.BlockReference) ([]ethapi.Receipt, CallResult, error) {
	return executeOperation(c, ctx, func(e *execution) ([]ethapi.Receipt, CallResult, error) {
		arg, err := blockReceiptsArgument(blockRef)
		if err != nil {
			return nil, CallResult{}, err
		}
		decision, err := e.callTyped(methods.MethodGetBlockReceipts, arg)
		if err != nil {
			return nil, CallResult{Decision: &decision}, err
		}
		receipts, err := values.DecodeReceiptsAdmitted(decision.Value)
		return receipts, CallResult{Decision: &decision}, err
	})
}

// blockReceiptsArgument normalizes the public reference while preserving its
// wire form. The read plan and receipt admission own response binding.
func blockReceiptsArgument(input ethapi.BlockReference) (any, error) {
	raw, err := json.Marshal(input)
	if err != nil {
		return nil, fmt.Errorf("ethguard: block reference: %w", rpc.ErrInvalidRequest)
	}
	ref, err := ethapi.NewBlockReference(raw)
	if err != nil {
		return nil, fmt.Errorf("ethguard: block reference: %w", rpc.ErrInvalidRequest)
	}
	switch {
	case ref.BlockHash != nil:
		return string(*ref.BlockHash), nil
	case ref.BlockNumber != nil:
		value := string(*ref.BlockNumber)
		// A 32-byte word can parse through the generated quantity branch.
		if strings.HasPrefix(value, "0x") && codec.IsLowerFixedHex(strings.ToLower(value), 64) {
			return strings.ToLower(value), nil
		}
		return blockReceiptsHeight(value)
	case ref.BlockTag != nil:
		switch tag := string(*ref.BlockTag); tag {
		case "earliest":
			return "0x0", nil
		case "latest", "safe", "finalized":
			return tag, nil
		case "pending":
			return nil, fmt.Errorf("ethguard: pending block reference is not supported: %w", rpc.ErrInvalidRequest)
		default:
			return nil, fmt.Errorf("ethguard: block tag %q is not a reference this method binds: %w", tag, rpc.ErrInvalidRequest)
		}
	case ref.Eip1898BlockNumberObject != nil:
		value, err := blockReceiptsHeight(string(ref.Eip1898BlockNumberObject.BlockNumber))
		if err != nil {
			return nil, err
		}
		return map[string]any{"blockNumber": value}, nil
	case ref.Eip1898BlockHashObject != nil:
		object := ref.Eip1898BlockHashObject
		arg := map[string]any{"blockHash": string(object.BlockHash)}
		if object.RequireCanonical != nil {
			arg["requireCanonical"] = *object.RequireCanonical
		}
		return arg, nil
	default:
		return nil, fmt.Errorf("ethguard: empty block reference: %w", rpc.ErrInvalidRequest)
	}
}

func blockReceiptsHeight(value string) (string, error) {
	if _, err := rpc.ParseHexQuantity(value); err != nil {
		return "", fmt.Errorf("ethguard: block number %s: %w", value, rpc.ErrInvalidRequest)
	}
	return value, nil
}
