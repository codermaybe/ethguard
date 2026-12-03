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

// BalanceAt returns the corroborated balance of account at blockNumber; nil
// means the currently corroborated reference behind "latest".
func (c *Client) BalanceAt(ctx context.Context, account ethapi.Address, blockNumber *big.Int) (*big.Int, CallResult, error) {
	return nativeRead(c, ctx, methods.MethodGetBalance, []any{account, blockNumber}, func(e *execution) (*big.Int, CallResult, error) {
		return e.balanceAtExec(account, blockNumber)
	})
}

func (e *execution) balanceAtExec(account ethapi.Address, blockNumber *big.Int) (*big.Int, CallResult, error) {
	account, err := validateAddress(account)
	if err != nil {
		return nil, CallResult{}, err
	}
	blockArg, err := e.checkedBlockNumArg(blockNumber)
	if err != nil {
		return nil, CallResult{}, err
	}
	value, decision, err := aggregateScalar(e, methods.MethodGetBalance, ethapi.NewQuantity256, string(account), blockArg)
	if err != nil {
		return nil, CallResult{Decision: decisionOf(decision)}, err
	}
	release, err := e.reservation.AcquireProcessing(e.ctx)
	if err != nil {
		return nil, CallResult{Decision: decisionOf(decision)}, err
	}
	defer release()
	decoded, _ := new(big.Int).SetString(string(*value)[2:], 16)
	return decoded, CallResult{Decision: decisionOf(decision)}, nil
}

// BalanceAtHash returns the corroborated balance of account in the state at
// blockHash. The hash pin is sent as EIP-1898 with requireCanonical=false,
// matching go-ethereum's BalanceAtHash contract.
func (c *Client) BalanceAtHash(ctx context.Context, account ethapi.Address, blockHash ethapi.Hash) (*big.Int, CallResult, error) {
	return nativeRead(c, ctx, methods.MethodGetBalance, []any{account, blockHash}, func(e *execution) (*big.Int, CallResult, error) {
		return e.balanceAtHashExec(account, blockHash)
	})
}

func (e *execution) balanceAtHashExec(account ethapi.Address, blockHash ethapi.Hash) (*big.Int, CallResult, error) {
	account, err := validateAddress(account)
	if err != nil {
		return nil, CallResult{}, err
	}
	blockHash, err = validateHash(blockHash)
	if err != nil {
		return nil, CallResult{}, err
	}
	value, decision, err := aggregateScalar(e, methods.MethodGetBalance, ethapi.NewQuantity256, string(account), hashBlockArg(blockHash))
	if err != nil {
		return nil, CallResult{Decision: decisionOf(decision)}, err
	}
	release, err := e.reservation.AcquireProcessing(e.ctx)
	if err != nil {
		return nil, CallResult{Decision: decisionOf(decision)}, err
	}
	defer release()
	decoded, _ := new(big.Int).SetString(string(*value)[2:], 16)
	return decoded, CallResult{Decision: decisionOf(decision)}, nil
}

func (c *Client) PendingBalanceAt(ctx context.Context, account ethapi.Address) (*big.Int, CallResult, error) {
	return nativeRead(c, ctx, methods.MethodGetBalance, []any{account, "pending"}, func(e *execution) (*big.Int, CallResult, error) {
		return e.pendingBalanceAtExec(account)
	})
}

func (e *execution) pendingBalanceAtExec(account ethapi.Address) (*big.Int, CallResult, error) {
	account, err := validateAddress(account)
	if err != nil {
		return nil, CallResult{}, err
	}
	return readQuantityExec(e.ctx, e.client, e.reservation, methods.MethodGetBalance, string(account), "pending")
}

// NonceAt returns the corroborated account nonce of account at blockNumber;
// nil pins the moving tag to the currently corroborated reference.
func (c *Client) NonceAt(ctx context.Context, account ethapi.Address, blockNumber *big.Int) (uint64, CallResult, error) {
	return nativeRead(c, ctx, methods.MethodGetTransactionCount, []any{account, blockNumber}, func(e *execution) (uint64, CallResult, error) {
		return e.nonceAtExec(account, blockNumber)
	})
}

func (e *execution) nonceAtExec(account ethapi.Address, blockNumber *big.Int) (uint64, CallResult, error) {
	account, err := validateAddress(account)
	if err != nil {
		return 0, CallResult{}, err
	}
	blockArg, err := e.checkedBlockNumArg(blockNumber)
	if err != nil {
		return 0, CallResult{}, err
	}
	nonce, decision, err := aggregateScalar(e, methods.MethodGetTransactionCount, ethapi.NewQuantity64, string(account), blockArg)
	if err != nil {
		return 0, CallResult{Decision: decisionOf(decision)}, err
	}
	release, err := e.reservation.AcquireProcessing(e.ctx)
	if err != nil {
		return 0, CallResult{Decision: decisionOf(decision)}, err
	}
	defer release()
	decoded, _ := strconv.ParseUint(string(*nonce)[2:], 16, 64)
	return decoded, CallResult{Decision: decisionOf(decision)}, nil
}

// NonceAtHash returns the corroborated account nonce in the state at
// blockHash. The hash pin is sent as EIP-1898 with requireCanonical=false.
func (c *Client) NonceAtHash(ctx context.Context, account ethapi.Address, blockHash ethapi.Hash) (uint64, CallResult, error) {
	return nativeRead(c, ctx, methods.MethodGetTransactionCount, []any{account, blockHash}, func(e *execution) (uint64, CallResult, error) {
		return e.nonceAtHashExec(account, blockHash)
	})
}

func (e *execution) nonceAtHashExec(account ethapi.Address, blockHash ethapi.Hash) (uint64, CallResult, error) {
	account, err := validateAddress(account)
	if err != nil {
		return 0, CallResult{}, err
	}
	blockHash, err = validateHash(blockHash)
	if err != nil {
		return 0, CallResult{}, err
	}
	nonce, decision, err := aggregateScalar(e, methods.MethodGetTransactionCount, ethapi.NewQuantity64, string(account), hashBlockArg(blockHash))
	if err != nil {
		return 0, CallResult{Decision: decisionOf(decision)}, err
	}
	release, err := e.reservation.AcquireProcessing(e.ctx)
	if err != nil {
		return 0, CallResult{Decision: decisionOf(decision)}, err
	}
	defer release()
	decoded, _ := strconv.ParseUint(string(*nonce)[2:], 16, 64)
	return decoded, CallResult{Decision: decisionOf(decision)}, nil
}

func (c *Client) PendingNonceAt(ctx context.Context, account ethapi.Address) (uint64, CallResult, error) {
	return nativeRead(c, ctx, methods.MethodGetTransactionCount, []any{account, "pending"}, func(e *execution) (uint64, CallResult, error) { return e.pendingNonceAtExec(account) })
}

func (e *execution) pendingNonceAtExec(account ethapi.Address) (uint64, CallResult, error) {
	account, err := validateAddress(account)
	if err != nil {
		return 0, CallResult{}, err
	}
	value, decision, err := aggregateScalar(e, methods.MethodGetTransactionCount, ethapi.NewQuantity64, string(account), "pending")
	if err != nil {
		return 0, CallResult{Decision: decisionOf(decision)}, err
	}
	release, err := e.reservation.AcquireProcessing(e.ctx)
	if err != nil {
		return 0, CallResult{Decision: decisionOf(decision)}, err
	}
	defer release()
	decoded, _ := strconv.ParseUint(string(*value)[2:], 16, 64)
	return decoded, CallResult{Decision: decisionOf(decision)}, nil
}

// StorageAt returns the corroborated value of key in account's storage at
// blockNumber; nil pins the moving tag to the currently corroborated reference.
func (c *Client) StorageAt(ctx context.Context, account ethapi.Address, key ethapi.Hash, blockNumber *big.Int) ([]byte, CallResult, error) {
	return nativeRead(c, ctx, methods.MethodGetStorageAt, []any{account, key, blockNumber}, func(e *execution) ([]byte, CallResult, error) {
		return e.storageAtExec(account, key, blockNumber)
	})
}

func (e *execution) storageAtExec(account ethapi.Address, key ethapi.Hash, blockNumber *big.Int) ([]byte, CallResult, error) {
	account, key, err := validateAddressHash(account, key)
	if err != nil {
		return nil, CallResult{}, err
	}
	blockArg, err := e.checkedBlockNumArg(blockNumber)
	if err != nil {
		return nil, CallResult{}, err
	}
	value, decision, err := aggregateScalar(e, methods.MethodGetStorageAt, ethapi.NewData, string(account), string(key), blockArg)
	if err != nil {
		return nil, CallResult{Decision: decisionOf(decision)}, err
	}
	release, err := e.reservation.AcquireProcessing(e.ctx)
	if err != nil {
		return nil, CallResult{Decision: decisionOf(decision)}, err
	}
	defer release()
	decoded, _ := hex.DecodeString(string(*value)[2:])
	return decoded, CallResult{Decision: decisionOf(decision)}, nil
}

// StorageAtHash returns the corroborated value of key in account's storage
// at blockHash. The hash pin is sent as EIP-1898 with
// requireCanonical=false.
func (c *Client) StorageAtHash(ctx context.Context, account ethapi.Address, key ethapi.Hash, blockHash ethapi.Hash) ([]byte, CallResult, error) {
	return nativeRead(c, ctx, methods.MethodGetStorageAt, []any{account, key, blockHash}, func(e *execution) ([]byte, CallResult, error) {
		return e.storageAtHashExec(account, key, blockHash)
	})
}

func (e *execution) storageAtHashExec(account ethapi.Address, key ethapi.Hash, blockHash ethapi.Hash) ([]byte, CallResult, error) {
	account, key, err := validateAddressHash(account, key)
	if err != nil {
		return nil, CallResult{}, err
	}
	blockHash, err = validateHash(blockHash)
	if err != nil {
		return nil, CallResult{}, err
	}
	value, decision, err := aggregateScalar(e, methods.MethodGetStorageAt, ethapi.NewData, string(account), string(key), hashBlockArg(blockHash))
	if err != nil {
		return nil, CallResult{Decision: decisionOf(decision)}, err
	}
	release, err := e.reservation.AcquireProcessing(e.ctx)
	if err != nil {
		return nil, CallResult{Decision: decisionOf(decision)}, err
	}
	defer release()
	decoded, _ := hex.DecodeString(string(*value)[2:])
	return decoded, CallResult{Decision: decisionOf(decision)}, nil
}

func (c *Client) PendingStorageAt(ctx context.Context, account ethapi.Address, key ethapi.Hash) ([]byte, CallResult, error) {
	return nativeRead(c, ctx, methods.MethodGetStorageAt, []any{account, key, "pending"}, func(e *execution) ([]byte, CallResult, error) {
		return e.pendingStorageAtExec(account, key)
	})
}

func (e *execution) pendingStorageAtExec(account ethapi.Address, key ethapi.Hash) ([]byte, CallResult, error) {
	account, key, err := validateAddressHash(account, key)
	if err != nil {
		return nil, CallResult{}, err
	}
	value, decision, err := aggregateScalar(e, methods.MethodGetStorageAt, ethapi.NewData, string(account), string(key), "pending")
	if err != nil {
		return nil, CallResult{Decision: decisionOf(decision)}, err
	}
	release, err := e.reservation.AcquireProcessing(e.ctx)
	if err != nil {
		return nil, CallResult{Decision: decisionOf(decision)}, err
	}
	defer release()
	decoded, _ := hex.DecodeString(string(*value)[2:])
	return decoded, CallResult{Decision: decisionOf(decision)}, nil
}

// CodeAt returns the corroborated contract code of account at blockNumber; nil
// pins the moving tag to the currently corroborated reference. An externally
// owned account answers empty code, not an error.
func (c *Client) CodeAt(ctx context.Context, account ethapi.Address, blockNumber *big.Int) ([]byte, CallResult, error) {
	return nativeRead(c, ctx, methods.MethodGetCode, []any{account, blockNumber}, func(e *execution) ([]byte, CallResult, error) {
		return e.codeAtExec(account, blockNumber)
	})
}

func (e *execution) codeAtExec(account ethapi.Address, blockNumber *big.Int) ([]byte, CallResult, error) {
	account, err := validateAddress(account)
	if err != nil {
		return nil, CallResult{}, err
	}
	blockArg, err := e.checkedBlockNumArg(blockNumber)
	if err != nil {
		return nil, CallResult{}, err
	}
	code, decision, err := aggregateScalar(e, methods.MethodGetCode, ethapi.NewData, string(account), blockArg)
	if err != nil {
		return nil, CallResult{Decision: decisionOf(decision)}, err
	}
	release, err := e.reservation.AcquireProcessing(e.ctx)
	if err != nil {
		return nil, CallResult{Decision: decisionOf(decision)}, err
	}
	defer release()
	decoded, _ := hex.DecodeString(string(*code)[2:])
	return decoded, CallResult{Decision: decisionOf(decision)}, nil
}

// CodeAtHash returns the corroborated contract code of account at blockHash.
// The hash pin is sent as EIP-1898 with requireCanonical=false.
func (c *Client) CodeAtHash(ctx context.Context, account ethapi.Address, blockHash ethapi.Hash) ([]byte, CallResult, error) {
	return nativeRead(c, ctx, methods.MethodGetCode, []any{account, blockHash}, func(e *execution) ([]byte, CallResult, error) {
		return e.codeAtHashExec(account, blockHash)
	})
}

func (e *execution) codeAtHashExec(account ethapi.Address, blockHash ethapi.Hash) ([]byte, CallResult, error) {
	account, err := validateAddress(account)
	if err != nil {
		return nil, CallResult{}, err
	}
	blockHash, err = validateHash(blockHash)
	if err != nil {
		return nil, CallResult{}, err
	}
	code, decision, err := aggregateScalar(e, methods.MethodGetCode, ethapi.NewData, string(account), hashBlockArg(blockHash))
	if err != nil {
		return nil, CallResult{Decision: decisionOf(decision)}, err
	}
	release, err := e.reservation.AcquireProcessing(e.ctx)
	if err != nil {
		return nil, CallResult{Decision: decisionOf(decision)}, err
	}
	defer release()
	decoded, _ := hex.DecodeString(string(*code)[2:])
	return decoded, CallResult{Decision: decisionOf(decision)}, nil
}

func (c *Client) PendingCodeAt(ctx context.Context, account ethapi.Address) ([]byte, CallResult, error) {
	return nativeRead(c, ctx, methods.MethodGetCode, []any{account, "pending"}, func(e *execution) ([]byte, CallResult, error) { return e.pendingCodeAtExec(account) })
}

func (e *execution) pendingCodeAtExec(account ethapi.Address) ([]byte, CallResult, error) {
	account, err := validateAddress(account)
	if err != nil {
		return nil, CallResult{}, err
	}
	value, decision, err := aggregateScalar(e, methods.MethodGetCode, ethapi.NewData, string(account), "pending")
	if err != nil {
		return nil, CallResult{Decision: decisionOf(decision)}, err
	}
	release, err := e.reservation.AcquireProcessing(e.ctx)
	if err != nil {
		return nil, CallResult{Decision: decisionOf(decision)}, err
	}
	defer release()
	decoded, _ := hex.DecodeString(string(*value)[2:])
	return decoded, CallResult{Decision: decisionOf(decision)}, nil
}

// PeerCount returns one healthy source's count of its own peers — an
// upstream-local result, selected not compared.
func (c *Client) PeerCount(ctx context.Context) (uint64, CallResult, error) {
	return nativeRead(c, ctx, methods.MethodPeerCount, nil, func(e *execution) (uint64, CallResult, error) { return e.peerCountExec() })
}

func (e *execution) peerCountExec() (uint64, CallResult, error) {
	decision, err := e.callTyped(methods.MethodPeerCount)
	if err != nil {
		return 0, CallResult{Decision: decisionOf(decision)}, err
	}
	release, err := e.reservation.AcquireProcessing(e.ctx)
	if err != nil {
		return 0, CallResult{Decision: decisionOf(decision)}, err
	}
	defer release()
	value, projectErr := e.client.decodedQuantity(methods.MethodPeerCount, decision)
	if projectErr != nil {
		return 0, CallResult{Decision: decisionOf(decision)}, projectErr
	}
	if !value.IsUint64() {
		return 0, CallResult{Decision: decisionOf(decision)}, fmt.Errorf("%w: invalid %s %q", rpc.ErrMalformedResponse, methods.MethodPeerCount, decision.Value)
	}
	return value.Uint64(), CallResult{Decision: decisionOf(decision)}, nil
}

// SyncProgress reports the consulted source's sync state; nil means it
// considers itself fully synced.
func (c *Client) SyncProgress(ctx context.Context) (*ethapi.SyncProgress, CallResult, error) {
	return nativeRead(c, ctx, methods.MethodSyncing, nil, func(e *execution) (*ethapi.SyncProgress, CallResult, error) { return e.syncProgressExec() })
}

func (e *execution) syncProgressExec() (*ethapi.SyncProgress, CallResult, error) {
	decision, err := e.callTyped(methods.MethodSyncing)
	if err != nil {
		return nil, CallResult{Decision: decisionOf(decision)}, err
	}
	release, err := e.reservation.AcquireProcessing(e.ctx)
	if err != nil {
		return nil, CallResult{Decision: decisionOf(decision)}, err
	}
	defer release()
	progress, projectErr := values.DecodeSyncProgress(decision.Value)
	return progress, CallResult{Decision: decisionOf(decision)}, projectErr
}
