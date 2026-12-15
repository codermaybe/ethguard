package client

import (
	"context"
	"encoding/hex"
	"fmt"
	"math/big"
	"strconv"

	"github.com/codermaybe/ethguard/ethapi"
	"github.com/codermaybe/ethguard/internal/client/values"
	"github.com/codermaybe/ethguard/internal/rpccall/methods"
	"github.com/codermaybe/ethguard/rpc"
)

// ChainID returns the fleet-corroborated chain ID.
func (c *Client) ChainID(ctx context.Context) (*big.Int, CallResult, error) {
	return readQuantity(ctx, c, methods.MethodChainID)
}

// NetworkID returns the corroborated legacy chain identity (net_version
// spells in decimal what eth_chainId spells in hex).
func (c *Client) NetworkID(ctx context.Context) (*big.Int, CallResult, error) {
	return readQuantity(ctx, c, methods.MethodNetVersion)
}

func (e *execution) readBalance(account ethapi.Address, blockArg any) (*big.Int, CallResult, error) {
	value, result, err := aggregateScalar(e, methods.MethodGetBalance, ethapi.NewQuantity256, string(account), blockArg)
	if err != nil {
		return nil, result, err
	}
	decoded, _ := new(big.Int).SetString(string(value)[2:], 16)
	return decoded, result, nil
}

// BalanceAt returns the corroborated balance of account at blockNumber; nil
// means the currently corroborated reference behind "latest".
func (c *Client) BalanceAt(ctx context.Context, account ethapi.Address, blockNumber *big.Int) (*big.Int, CallResult, error) {
	return executeOperation(c, ctx, func(e *execution) (*big.Int, CallResult, error) {
		account, err := validateAddress(account)
		if err != nil {
			return nil, CallResult{}, err
		}
		blockArg, err := checkedBlockNumArg(blockNumber)
		if err != nil {
			return nil, CallResult{}, err
		}
		return e.readBalance(account, blockArg)
	})
}

// BalanceAtHash returns the corroborated balance of account in the state at
// blockHash. The hash pin is sent as EIP-1898 with requireCanonical=false,
// matching go-ethereum's BalanceAtHash contract.
func (c *Client) BalanceAtHash(ctx context.Context, account ethapi.Address, blockHash ethapi.Hash) (*big.Int, CallResult, error) {
	return executeOperation(c, ctx, func(e *execution) (*big.Int, CallResult, error) {
		account, err := validateAddress(account)
		if err != nil {
			return nil, CallResult{}, err
		}
		blockHash, err = validateHash(blockHash)
		if err != nil {
			return nil, CallResult{}, err
		}
		return e.readBalance(account, hashBlockArg(blockHash))
	})
}

func (c *Client) PendingBalanceAt(ctx context.Context, account ethapi.Address) (*big.Int, CallResult, error) {
	return executeOperation(c, ctx, func(e *execution) (*big.Int, CallResult, error) {
		account, err := validateAddress(account)
		if err != nil {
			return nil, CallResult{}, err
		}
		return e.readQuantity(methods.MethodGetBalance, string(account), "pending")
	})
}

func (e *execution) readNonce(account ethapi.Address, blockArg any) (uint64, CallResult, error) {
	value, result, err := aggregateScalar(e, methods.MethodGetTransactionCount, ethapi.NewQuantity64, string(account), blockArg)
	if err != nil {
		return 0, result, err
	}
	decoded, _ := strconv.ParseUint(string(value)[2:], 16, 64)
	return decoded, result, nil
}

// NonceAt returns the corroborated account nonce of account at blockNumber;
// nil pins the moving tag to the currently corroborated reference.
func (c *Client) NonceAt(ctx context.Context, account ethapi.Address, blockNumber *big.Int) (uint64, CallResult, error) {
	return executeOperation(c, ctx, func(e *execution) (uint64, CallResult, error) {
		account, err := validateAddress(account)
		if err != nil {
			return 0, CallResult{}, err
		}
		blockArg, err := checkedBlockNumArg(blockNumber)
		if err != nil {
			return 0, CallResult{}, err
		}
		return e.readNonce(account, blockArg)
	})
}

// NonceAtHash returns the corroborated account nonce in the state at
// blockHash. The hash pin is sent as EIP-1898 with requireCanonical=false.
func (c *Client) NonceAtHash(ctx context.Context, account ethapi.Address, blockHash ethapi.Hash) (uint64, CallResult, error) {
	return executeOperation(c, ctx, func(e *execution) (uint64, CallResult, error) {
		account, err := validateAddress(account)
		if err != nil {
			return 0, CallResult{}, err
		}
		blockHash, err = validateHash(blockHash)
		if err != nil {
			return 0, CallResult{}, err
		}
		return e.readNonce(account, hashBlockArg(blockHash))
	})
}

func (c *Client) PendingNonceAt(ctx context.Context, account ethapi.Address) (uint64, CallResult, error) {
	return executeOperation(c, ctx, func(e *execution) (uint64, CallResult, error) {
		account, err := validateAddress(account)
		if err != nil {
			return 0, CallResult{}, err
		}
		return e.readNonce(account, "pending")
	})
}

// Code and storage share the same public byte projection. The method plan
// enforces the storage word width before this step.
func (e *execution) readData(method string, params ...any) ([]byte, CallResult, error) {
	value, result, err := aggregateScalar(e, method, ethapi.NewData, params...)
	if err != nil {
		return nil, result, err
	}
	decoded, _ := hex.DecodeString(string(value)[2:])
	return decoded, result, nil
}

// StorageAt returns the corroborated value of key in account's storage at
// blockNumber; nil pins the moving tag to the currently corroborated reference.
func (c *Client) StorageAt(ctx context.Context, account ethapi.Address, key ethapi.Hash, blockNumber *big.Int) ([]byte, CallResult, error) {
	return executeOperation(c, ctx, func(e *execution) ([]byte, CallResult, error) {
		account, key, err := validateAddressHash(account, key)
		if err != nil {
			return nil, CallResult{}, err
		}
		blockArg, err := checkedBlockNumArg(blockNumber)
		if err != nil {
			return nil, CallResult{}, err
		}
		return e.readData(methods.MethodGetStorageAt, string(account), string(key), blockArg)
	})
}

// StorageAtHash returns the corroborated value of key in account's storage
// at blockHash. The hash pin is sent as EIP-1898 with
// requireCanonical=false.
func (c *Client) StorageAtHash(ctx context.Context, account ethapi.Address, key ethapi.Hash, blockHash ethapi.Hash) ([]byte, CallResult, error) {
	return executeOperation(c, ctx, func(e *execution) ([]byte, CallResult, error) {
		account, key, err := validateAddressHash(account, key)
		if err != nil {
			return nil, CallResult{}, err
		}
		blockHash, err = validateHash(blockHash)
		if err != nil {
			return nil, CallResult{}, err
		}
		return e.readData(methods.MethodGetStorageAt, string(account), string(key), hashBlockArg(blockHash))
	})
}

func (c *Client) PendingStorageAt(ctx context.Context, account ethapi.Address, key ethapi.Hash) ([]byte, CallResult, error) {
	return executeOperation(c, ctx, func(e *execution) ([]byte, CallResult, error) {
		account, key, err := validateAddressHash(account, key)
		if err != nil {
			return nil, CallResult{}, err
		}
		return e.readData(methods.MethodGetStorageAt, string(account), string(key), "pending")
	})
}

// CodeAt returns the corroborated contract code of account at blockNumber; nil
// pins the moving tag to the currently corroborated reference. An externally
// owned account answers empty code, not an error.
func (c *Client) CodeAt(ctx context.Context, account ethapi.Address, blockNumber *big.Int) ([]byte, CallResult, error) {
	return executeOperation(c, ctx, func(e *execution) ([]byte, CallResult, error) {
		account, err := validateAddress(account)
		if err != nil {
			return nil, CallResult{}, err
		}
		blockArg, err := checkedBlockNumArg(blockNumber)
		if err != nil {
			return nil, CallResult{}, err
		}
		return e.readData(methods.MethodGetCode, string(account), blockArg)
	})
}

// CodeAtHash returns the corroborated contract code of account at blockHash.
// The hash pin is sent as EIP-1898 with requireCanonical=false.
func (c *Client) CodeAtHash(ctx context.Context, account ethapi.Address, blockHash ethapi.Hash) ([]byte, CallResult, error) {
	return executeOperation(c, ctx, func(e *execution) ([]byte, CallResult, error) {
		account, err := validateAddress(account)
		if err != nil {
			return nil, CallResult{}, err
		}
		blockHash, err = validateHash(blockHash)
		if err != nil {
			return nil, CallResult{}, err
		}
		return e.readData(methods.MethodGetCode, string(account), hashBlockArg(blockHash))
	})
}

func (c *Client) PendingCodeAt(ctx context.Context, account ethapi.Address) ([]byte, CallResult, error) {
	return executeOperation(c, ctx, func(e *execution) ([]byte, CallResult, error) {
		account, err := validateAddress(account)
		if err != nil {
			return nil, CallResult{}, err
		}
		return e.readData(methods.MethodGetCode, string(account), "pending")
	})
}

// PeerCount returns one healthy source's count of its own peers — an
// upstream-local result, selected not compared.
func (c *Client) PeerCount(ctx context.Context) (uint64, CallResult, error) {
	return executeOperation(c, ctx, func(e *execution) (uint64, CallResult, error) {
		decision, err := e.callTyped(methods.MethodPeerCount)
		if err != nil {
			return 0, CallResult{Decision: &decision}, err
		}
		value, projectErr := decodeQuantity(methods.MethodPeerCount, decision)
		if projectErr != nil {
			return 0, CallResult{Decision: &decision}, projectErr
		}
		if !value.IsUint64() {
			return 0, CallResult{Decision: &decision}, fmt.Errorf("%w: invalid %s %q", rpc.ErrMalformedResponse, methods.MethodPeerCount, decision.Value)
		}
		return value.Uint64(), CallResult{Decision: &decision}, nil
	})
}

// SyncProgress reports the consulted source's sync state; nil means it
// considers itself fully synced.
func (c *Client) SyncProgress(ctx context.Context) (*ethapi.SyncProgress, CallResult, error) {
	return executeOperation(c, ctx, func(e *execution) (*ethapi.SyncProgress, CallResult, error) {
		decision, err := e.callTyped(methods.MethodSyncing)
		if err != nil {
			return nil, CallResult{Decision: &decision}, err
		}
		progress, projectErr := values.DecodeSyncProgressAdmitted(decision.Value)
		return progress, CallResult{Decision: &decision}, projectErr
	})
}
