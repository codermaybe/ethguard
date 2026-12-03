package client

import (
	"context"
	"fmt"
	"math/big"

	"github.com/codermaybe/ethguard/ethapi"
	"github.com/codermaybe/ethguard/rpc"
)

// BlockByHash returns the corroborated block with the given hash.
func (c *Client) BlockByHash(ctx context.Context, hash ethapi.Hash) (*ethapi.Block, CallResult, error) {
	return operation(c, ctx, func(opCtx context.Context) (*ethapi.Block, CallResult, error) {
		hash, err := validateHash(hash)
		if err != nil {
			return nil, CallResult{}, err
		}
		block, decision, err := c.runtime.Block(opCtx, string(hash))
		return block, CallResult{Decision: decision}, err
	})
}

// BlockByNumber returns the corroborated block at number. Nil requests the
// latest common reference. Negative values preserve the geth tag conventions.
func (c *Client) BlockByNumber(ctx context.Context, number *big.Int) (*ethapi.Block, CallResult, error) {
	return operation(c, ctx, func(opCtx context.Context) (*ethapi.Block, CallResult, error) {
		arg, err := blockProjectionArg(number, "block")
		if err != nil {
			return nil, CallResult{}, err
		}
		block, decision, err := c.runtime.Block(opCtx, arg)
		return block, CallResult{Decision: decision}, err
	})
}

// HeaderByHash requests only the header of the corroborated block.
func (c *Client) HeaderByHash(ctx context.Context, hash ethapi.Hash) (*ethapi.Header, CallResult, error) {
	return operation(c, ctx, func(opCtx context.Context) (*ethapi.Header, CallResult, error) {
		hash, err := validateHash(hash)
		if err != nil {
			return nil, CallResult{}, err
		}
		header, decision, err := c.runtime.Header(opCtx, string(hash))
		return header, CallResult{Decision: decision}, err
	})
}

// HeaderByNumber follows the same reference rules as BlockByNumber while
// requesting only the header.
func (c *Client) HeaderByNumber(ctx context.Context, number *big.Int) (*ethapi.Header, CallResult, error) {
	return operation(c, ctx, func(opCtx context.Context) (*ethapi.Header, CallResult, error) {
		arg, err := blockProjectionArg(number, "header")
		if err != nil {
			return nil, CallResult{}, err
		}
		header, decision, err := c.runtime.Header(opCtx, arg)
		return header, CallResult{Decision: decision}, err
	})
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
	return operation(c, ctx, c.blockNumberExec)
}
func (c *Client) blockNumberExec(ctx context.Context) (uint64, CallResult, error) {
	value, result, err := readQuantityExec(ctx, c, nil, "eth_blockNumber")
	if err != nil {
		return 0, result, err
	}
	if !value.IsUint64() {
		return 0, result, fmt.Errorf("%w: block height exceeds uint64", rpc.ErrMalformedResponse)
	}
	return value.Uint64(), result, nil
}
