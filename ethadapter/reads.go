package ethadapter

import (
	"context"
	"math/big"

	"github.com/codermaybe/ethguard"
	"github.com/codermaybe/ethguard/ethapi"
	"github.com/codermaybe/ethguard/internal/client/adapterbridge"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
)

// ChainID executes through the shared core and preserves its result capture.
func (c *Client) ChainID(ctx context.Context) (*big.Int, error) {
	return execute(c, ctx, "ChainID", unchangedInput, memoryInput(), func(ctx context.Context, core *ethguard.Client) (*big.Int, ethguard.CallResult, error) {
		return core.ChainID(ctx)
	}, identity[*big.Int])
}

// NetworkID executes through the shared core and preserves its result capture.
func (c *Client) NetworkID(ctx context.Context) (*big.Int, error) {
	return execute(c, ctx, "NetworkID", unchangedInput, memoryInput(), func(ctx context.Context, core *ethguard.Client) (*big.Int, ethguard.CallResult, error) {
		return core.NetworkID(ctx)
	}, identity[*big.Int])
}

// BlockNumber executes through the shared core and preserves its result capture.
func (c *Client) BlockNumber(ctx context.Context) (uint64, error) {
	return execute(c, ctx, "BlockNumber", unchangedInput, memoryInput(), func(ctx context.Context, core *ethguard.Client) (uint64, ethguard.CallResult, error) {
		return core.BlockNumber(ctx)
	}, identity[uint64])
}

// PeerCount executes through the shared core and preserves its result capture.
func (c *Client) PeerCount(ctx context.Context) (uint64, error) {
	return execute(c, ctx, "PeerCount", unchangedInput, memoryInput(), func(ctx context.Context, core *ethguard.Client) (uint64, ethguard.CallResult, error) {
		return core.PeerCount(ctx)
	}, identity[uint64])
}

// PendingTransactionCount executes through the shared core and preserves its result capture.
func (c *Client) PendingTransactionCount(ctx context.Context) (uint, error) {
	return execute(c, ctx, "PendingTransactionCount", unchangedInput, memoryInput(), func(ctx context.Context, core *ethguard.Client) (uint, ethguard.CallResult, error) {
		return core.PendingTransactionCount(ctx)
	}, identity[uint])
}

// SuggestGasPrice executes through the shared core and preserves its result capture.
func (c *Client) SuggestGasPrice(ctx context.Context) (*big.Int, error) {
	return execute(c, ctx, "SuggestGasPrice", unchangedInput, memoryInput(), func(ctx context.Context, core *ethguard.Client) (*big.Int, ethguard.CallResult, error) {
		return core.SuggestGasPrice(ctx)
	}, identity[*big.Int])
}

// SuggestGasTipCap executes through the shared core and preserves its result capture.
func (c *Client) SuggestGasTipCap(ctx context.Context) (*big.Int, error) {
	return execute(c, ctx, "SuggestGasTipCap", unchangedInput, memoryInput(), func(ctx context.Context, core *ethguard.Client) (*big.Int, ethguard.CallResult, error) {
		return core.SuggestGasTipCap(ctx)
	}, identity[*big.Int])
}

// BlobBaseFee executes through the shared core and preserves its result capture.
func (c *Client) BlobBaseFee(ctx context.Context) (*big.Int, error) {
	return execute(c, ctx, "BlobBaseFee", unchangedInput, memoryInput(), func(ctx context.Context, core *ethguard.Client) (*big.Int, ethguard.CallResult, error) {
		return core.BlobBaseFee(ctx)
	}, identity[*big.Int])
}

// BalanceAt executes through the shared core and preserves its result capture.
func (c *Client) BalanceAt(ctx context.Context, account common.Address, blockNumber *big.Int) (*big.Int, error) {
	var nativeAccount ethapi.Address
	return execute(c, ctx, "BalanceAt", func(adapterbridge.Scope) (ConversionReport, error) {
		nativeAccount = address(account)
		return ConversionReport{}, nil
	}, memoryInput(account, blockNumber), func(ctx context.Context, core *ethguard.Client) (*big.Int, ethguard.CallResult, error) {
		return core.BalanceAt(ctx, nativeAccount, blockNumber)
	}, identity[*big.Int])
}

// BalanceAtHash executes through the shared core and preserves its result capture.
func (c *Client) BalanceAtHash(ctx context.Context, account common.Address, blockHash common.Hash) (*big.Int, error) {
	var nativeAccount ethapi.Address
	var nativeBlockHash ethapi.Hash
	return execute(c, ctx, "BalanceAtHash", func(adapterbridge.Scope) (ConversionReport, error) {
		nativeAccount = address(account)
		nativeBlockHash = hash(blockHash)
		return ConversionReport{}, nil
	}, memoryInput(account, blockHash), func(ctx context.Context, core *ethguard.Client) (*big.Int, ethguard.CallResult, error) {
		return core.BalanceAtHash(ctx, nativeAccount, nativeBlockHash)
	}, identity[*big.Int])
}

// PendingBalanceAt executes through the shared core and preserves its result capture.
func (c *Client) PendingBalanceAt(ctx context.Context, account common.Address) (*big.Int, error) {
	var nativeAccount ethapi.Address
	return execute(c, ctx, "PendingBalanceAt", func(adapterbridge.Scope) (ConversionReport, error) {
		nativeAccount = address(account)
		return ConversionReport{}, nil
	}, memoryInput(account), func(ctx context.Context, core *ethguard.Client) (*big.Int, ethguard.CallResult, error) {
		return core.PendingBalanceAt(ctx, nativeAccount)
	}, identity[*big.Int])
}

// NonceAt executes through the shared core and preserves its result capture.
func (c *Client) NonceAt(ctx context.Context, account common.Address, blockNumber *big.Int) (uint64, error) {
	var nativeAccount ethapi.Address
	return execute(c, ctx, "NonceAt", func(adapterbridge.Scope) (ConversionReport, error) {
		nativeAccount = address(account)
		return ConversionReport{}, nil
	}, memoryInput(account, blockNumber), func(ctx context.Context, core *ethguard.Client) (uint64, ethguard.CallResult, error) {
		return core.NonceAt(ctx, nativeAccount, blockNumber)
	}, identity[uint64])
}

// NonceAtHash executes through the shared core and preserves its result capture.
func (c *Client) NonceAtHash(ctx context.Context, account common.Address, blockHash common.Hash) (uint64, error) {
	var nativeAccount ethapi.Address
	var nativeBlockHash ethapi.Hash
	return execute(c, ctx, "NonceAtHash", func(adapterbridge.Scope) (ConversionReport, error) {
		nativeAccount = address(account)
		nativeBlockHash = hash(blockHash)
		return ConversionReport{}, nil
	}, memoryInput(account, blockHash), func(ctx context.Context, core *ethguard.Client) (uint64, ethguard.CallResult, error) {
		return core.NonceAtHash(ctx, nativeAccount, nativeBlockHash)
	}, identity[uint64])
}

// PendingNonceAt executes through the shared core and preserves its result capture.
func (c *Client) PendingNonceAt(ctx context.Context, account common.Address) (uint64, error) {
	var nativeAccount ethapi.Address
	return execute(c, ctx, "PendingNonceAt", func(adapterbridge.Scope) (ConversionReport, error) {
		nativeAccount = address(account)
		return ConversionReport{}, nil
	}, memoryInput(account), func(ctx context.Context, core *ethguard.Client) (uint64, ethguard.CallResult, error) {
		return core.PendingNonceAt(ctx, nativeAccount)
	}, identity[uint64])
}

// StorageAt executes through the shared core and preserves its result capture.
func (c *Client) StorageAt(ctx context.Context, account common.Address, key common.Hash, blockNumber *big.Int) ([]byte, error) {
	var nativeAccount ethapi.Address
	var nativeKey ethapi.Hash
	return execute(c, ctx, "StorageAt", func(adapterbridge.Scope) (ConversionReport, error) {
		nativeAccount = address(account)
		nativeKey = hash(key)
		return ConversionReport{}, nil
	}, memoryInput(account, key, blockNumber), func(ctx context.Context, core *ethguard.Client) ([]byte, ethguard.CallResult, error) {
		return core.StorageAt(ctx, nativeAccount, nativeKey, blockNumber)
	}, identity[[]byte])
}

// StorageAtHash executes through the shared core and preserves its result capture.
func (c *Client) StorageAtHash(ctx context.Context, account common.Address, key common.Hash, blockHash common.Hash) ([]byte, error) {
	var nativeAccount ethapi.Address
	var nativeKey ethapi.Hash
	var nativeBlockHash ethapi.Hash
	return execute(c, ctx, "StorageAtHash", func(adapterbridge.Scope) (ConversionReport, error) {
		nativeAccount = address(account)
		nativeKey = hash(key)
		nativeBlockHash = hash(blockHash)
		return ConversionReport{}, nil
	}, memoryInput(account, key, blockHash), func(ctx context.Context, core *ethguard.Client) ([]byte, ethguard.CallResult, error) {
		return core.StorageAtHash(ctx, nativeAccount, nativeKey, nativeBlockHash)
	}, identity[[]byte])
}

// PendingStorageAt executes through the shared core and preserves its result capture.
func (c *Client) PendingStorageAt(ctx context.Context, account common.Address, key common.Hash) ([]byte, error) {
	var nativeAccount ethapi.Address
	var nativeKey ethapi.Hash
	return execute(c, ctx, "PendingStorageAt", func(adapterbridge.Scope) (ConversionReport, error) {
		nativeAccount = address(account)
		nativeKey = hash(key)
		return ConversionReport{}, nil
	}, memoryInput(account, key), func(ctx context.Context, core *ethguard.Client) ([]byte, ethguard.CallResult, error) {
		return core.PendingStorageAt(ctx, nativeAccount, nativeKey)
	}, identity[[]byte])
}

// CodeAt executes through the shared core and preserves its result capture.
func (c *Client) CodeAt(ctx context.Context, account common.Address, blockNumber *big.Int) ([]byte, error) {
	var nativeAccount ethapi.Address
	return execute(c, ctx, "CodeAt", func(adapterbridge.Scope) (ConversionReport, error) {
		nativeAccount = address(account)
		return ConversionReport{}, nil
	}, memoryInput(account, blockNumber), func(ctx context.Context, core *ethguard.Client) ([]byte, ethguard.CallResult, error) {
		return core.CodeAt(ctx, nativeAccount, blockNumber)
	}, identity[[]byte])
}

// CodeAtHash executes through the shared core and preserves its result capture.
func (c *Client) CodeAtHash(ctx context.Context, account common.Address, blockHash common.Hash) ([]byte, error) {
	var nativeAccount ethapi.Address
	var nativeBlockHash ethapi.Hash
	return execute(c, ctx, "CodeAtHash", func(adapterbridge.Scope) (ConversionReport, error) {
		nativeAccount = address(account)
		nativeBlockHash = hash(blockHash)
		return ConversionReport{}, nil
	}, memoryInput(account, blockHash), func(ctx context.Context, core *ethguard.Client) ([]byte, ethguard.CallResult, error) {
		return core.CodeAtHash(ctx, nativeAccount, nativeBlockHash)
	}, identity[[]byte])
}

// PendingCodeAt executes through the shared core and preserves its result capture.
func (c *Client) PendingCodeAt(ctx context.Context, account common.Address) ([]byte, error) {
	var nativeAccount ethapi.Address
	return execute(c, ctx, "PendingCodeAt", func(adapterbridge.Scope) (ConversionReport, error) {
		nativeAccount = address(account)
		return ConversionReport{}, nil
	}, memoryInput(account), func(ctx context.Context, core *ethguard.Client) ([]byte, ethguard.CallResult, error) {
		return core.PendingCodeAt(ctx, nativeAccount)
	}, identity[[]byte])
}

// TransactionCount executes through the shared core and preserves its result capture.
func (c *Client) TransactionCount(ctx context.Context, blockHash common.Hash) (uint, error) {
	var nativeBlockHash ethapi.Hash
	return execute(c, ctx, "TransactionCount", func(adapterbridge.Scope) (ConversionReport, error) {
		nativeBlockHash = hash(blockHash)
		return ConversionReport{}, nil
	}, memoryInput(blockHash), func(ctx context.Context, core *ethguard.Client) (uint, ethguard.CallResult, error) {
		return core.TransactionCount(ctx, nativeBlockHash)
	}, identity[uint])
}

// HeaderByHash executes through core and validates the target representation.
func (c *Client) HeaderByHash(ctx context.Context, h common.Hash) (*types.Header, error) {
	var nativeH ethapi.Hash
	return execute(c, ctx, "HeaderByHash", func(adapterbridge.Scope) (ConversionReport, error) { nativeH = hash(h); return ConversionReport{}, nil }, memoryInput(h), func(ctx context.Context, core *ethguard.Client) (*ethapi.Header, ethguard.CallResult, error) {
		return core.HeaderByHash(ctx, nativeH)
	}, headerResult)
}

// HeaderByNumber executes through core and validates the target representation.
func (c *Client) HeaderByNumber(ctx context.Context, number *big.Int) (*types.Header, error) {
	return execute(c, ctx, "HeaderByNumber", unchangedInput, memoryInput(number), func(ctx context.Context, core *ethguard.Client) (*ethapi.Header, ethguard.CallResult, error) {
		return core.HeaderByNumber(ctx, number)
	}, headerResult)
}

// BlockByHash executes through core and validates the target representation.
func (c *Client) BlockByHash(ctx context.Context, h common.Hash) (*types.Block, error) {
	var nativeH ethapi.Hash
	return execute(c, ctx, "BlockByHash", func(adapterbridge.Scope) (ConversionReport, error) { nativeH = hash(h); return ConversionReport{}, nil }, memoryInput(h), func(ctx context.Context, core *ethguard.Client) (*ethapi.Block, ethguard.CallResult, error) {
		return core.BlockByHash(ctx, nativeH)
	}, blockResult)
}

// BlockByNumber executes through core and validates the target representation.
func (c *Client) BlockByNumber(ctx context.Context, number *big.Int) (*types.Block, error) {
	return execute(c, ctx, "BlockByNumber", unchangedInput, memoryInput(number), func(ctx context.Context, core *ethguard.Client) (*ethapi.Block, ethguard.CallResult, error) {
		return core.BlockByNumber(ctx, number)
	}, blockResult)
}

// TransactionInBlock executes through core and validates the target representation.
func (c *Client) TransactionInBlock(ctx context.Context, blockHash common.Hash, index uint) (*types.Transaction, error) {
	var nativeBlockHash ethapi.Hash
	return execute(c, ctx, "TransactionInBlock", func(adapterbridge.Scope) (ConversionReport, error) {
		nativeBlockHash = hash(blockHash)
		return ConversionReport{}, nil
	}, memoryInput(blockHash, index), func(ctx context.Context, core *ethguard.Client) (*ethapi.Transaction, ethguard.CallResult, error) {
		return core.TransactionInBlock(ctx, nativeBlockHash, index)
	}, transactionResult)
}

// TransactionReceipt executes through core and validates the target representation.
func (c *Client) TransactionReceipt(ctx context.Context, h common.Hash) (*types.Receipt, error) {
	var nativeH ethapi.Hash
	return execute(c, ctx, "TransactionReceipt", func(adapterbridge.Scope) (ConversionReport, error) { nativeH = hash(h); return ConversionReport{}, nil }, memoryInput(h), func(ctx context.Context, core *ethguard.Client) (*ethapi.Receipt, ethguard.CallResult, error) {
		return core.TransactionReceipt(ctx, nativeH)
	}, receiptResult)
}

func headerResult(v *ethapi.Header, _ ethguard.CallResult) (*types.Header, ConversionReport, error) {
	return ToGethHeader(v)
}
func transactionResult(v *ethapi.Transaction, _ ethguard.CallResult) (*types.Transaction, ConversionReport, error) {
	return ToGethTransaction(v)
}
func receiptResult(v *ethapi.Receipt, _ ethguard.CallResult) (*types.Receipt, ConversionReport, error) {
	return ToGethReceipt(v)
}

type nativeTransaction struct {
	tx      *ethapi.Transaction
	pending bool
}
type gethTransaction struct {
	tx      *types.Transaction
	pending bool
}

// TransactionByHash preserves core's pending determination and validates the transaction.
func (c *Client) TransactionByHash(ctx context.Context, h common.Hash) (*types.Transaction, bool, error) {
	var nativeH ethapi.Hash
	v, err := execute(c, ctx, "TransactionByHash", func(adapterbridge.Scope) (ConversionReport, error) { nativeH = hash(h); return ConversionReport{}, nil }, memoryInput(h), func(ctx context.Context, core *ethguard.Client) (nativeTransaction, ethguard.CallResult, error) {
		tx, pending, result, err := core.TransactionByHash(ctx, nativeH)
		return nativeTransaction{tx, pending}, result, err
	}, func(v nativeTransaction, _ ethguard.CallResult) (gethTransaction, ConversionReport, error) {
		tx, report, err := ToGethTransaction(v.tx)
		return gethTransaction{tx, v.pending}, report, err
	})
	return v.tx, v.pending, err
}

// TransactionSender uses core's fresh immutable block/index lookup; it does not
// return a cached or locally recovered sender.
func (c *Client) TransactionSender(ctx context.Context, tx *types.Transaction, blockHash common.Hash, index uint) (common.Address, error) {
	var nativeBlockHash ethapi.Hash
	var input *ethapi.Transaction
	prepare := func(adapterbridge.Scope) (ConversionReport, error) {
		var report ConversionReport
		var err error
		input, report, err = fromTransaction(tx)
		if err == nil {
			nativeBlockHash = hash(blockHash)
		}
		return report, err
	}
	return execute(c, ctx, "TransactionSender", prepare, memoryInput(tx, blockHash, index), func(ctx context.Context, core *ethguard.Client) (ethapi.Address, ethguard.CallResult, error) {
		return core.TransactionSender(ctx, input, nativeBlockHash, index)
	}, func(a ethapi.Address, _ ethguard.CallResult) (common.Address, ConversionReport, error) {
		check := converter{kind: "TransactionSender"}
		out := check.address("from", string(a))
		return out, check.report, check.err
	})
}
