package ethadapter

import (
	"context"
	"math/big"
	"time"

	"github.com/codermaybe/ethguard"
	"github.com/codermaybe/ethguard/ethapi"
	"github.com/ethereum/go-ethereum"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/ethclient"
	gethrpc "github.com/ethereum/go-ethereum/rpc"
)

// CallContract converts the call input and executes it through core.
func (c *Client) CallContract(ctx context.Context, msg ethereum.CallMsg, blockNumber *big.Int) ([]byte, error) {
	var input ethapi.CallMsg
	prepare := func() (ConversionReport, error) {
		var report ConversionReport
		var err error
		input, report, err = FromGethCallMsg(msg)
		return report, err
	}
	return execute(c, ctx, "CallContract", prepare, func(ctx context.Context, core *ethguard.Client) ([]byte, ethguard.CallResult, error) {
		return core.CallContract(ctx, input, blockNumber)
	}, identity[[]byte])
}

// CallContractAtHash pins the call to an immutable block hash through core.
func (c *Client) CallContractAtHash(ctx context.Context, msg ethereum.CallMsg, blockHash common.Hash) ([]byte, error) {
	var nativeBlockHash ethapi.Hash
	var input ethapi.CallMsg
	prepare := func() (ConversionReport, error) {
		var report ConversionReport
		var err error
		input, report, err = FromGethCallMsg(msg)
		if err == nil {
			nativeBlockHash = hash(blockHash)
		}
		return report, err
	}
	return execute(c, ctx, "CallContractAtHash", prepare, func(ctx context.Context, core *ethguard.Client) ([]byte, ethguard.CallResult, error) {
		return core.CallContractAtHash(ctx, input, nativeBlockHash)
	}, identity[[]byte])
}

// PendingCallContract keeps core's node-local pending call semantics.
func (c *Client) PendingCallContract(ctx context.Context, msg ethereum.CallMsg) ([]byte, error) {
	var input ethapi.CallMsg
	prepare := func() (ConversionReport, error) {
		var report ConversionReport
		var err error
		input, report, err = FromGethCallMsg(msg)
		return report, err
	}
	return execute(c, ctx, "PendingCallContract", prepare, func(ctx context.Context, core *ethguard.Client) ([]byte, ethguard.CallResult, error) {
		return core.PendingCallContract(ctx, input)
	}, identity[[]byte])
}

// EstimateGas executes a gas estimate through core's reference pipeline.
func (c *Client) EstimateGas(ctx context.Context, msg ethereum.CallMsg) (uint64, error) {
	var input ethapi.CallMsg
	prepare := func() (ConversionReport, error) {
		var report ConversionReport
		var err error
		input, report, err = FromGethCallMsg(msg)
		return report, err
	}
	return execute(c, ctx, "EstimateGas", prepare, func(ctx context.Context, core *ethguard.Client) (uint64, ethguard.CallResult, error) {
		return core.EstimateGas(ctx, input)
	}, identity[uint64])
}

// EstimateGasAtBlock estimates against the requested block through core.
func (c *Client) EstimateGasAtBlock(ctx context.Context, msg ethereum.CallMsg, blockNumber *big.Int) (uint64, error) {
	var input ethapi.CallMsg
	prepare := func() (ConversionReport, error) {
		var report ConversionReport
		var err error
		input, report, err = FromGethCallMsg(msg)
		return report, err
	}
	return execute(c, ctx, "EstimateGasAtBlock", prepare, func(ctx context.Context, core *ethguard.Client) (uint64, ethguard.CallResult, error) {
		return core.EstimateGasAtBlock(ctx, input, blockNumber)
	}, identity[uint64])
}

// EstimateGasAtBlockHash estimates against an immutable hash through core.
func (c *Client) EstimateGasAtBlockHash(ctx context.Context, msg ethereum.CallMsg, blockHash common.Hash) (uint64, error) {
	var nativeBlockHash ethapi.Hash
	var input ethapi.CallMsg
	prepare := func() (ConversionReport, error) {
		var report ConversionReport
		var err error
		input, report, err = FromGethCallMsg(msg)
		if err == nil {
			nativeBlockHash = hash(blockHash)
		}
		return report, err
	}
	return execute(c, ctx, "EstimateGasAtBlockHash", prepare, func(ctx context.Context, core *ethguard.Client) (uint64, ethguard.CallResult, error) {
		return core.EstimateGasAtBlockHash(ctx, input, nativeBlockHash)
	}, identity[uint64])
}

// FilterLogs preserves core's range and reorganization guarantees.
func (c *Client) FilterLogs(ctx context.Context, q ethereum.FilterQuery) ([]types.Log, error) {
	var input ethapi.FilterQuery
	prepare := func() (ConversionReport, error) {
		var report ConversionReport
		var err error
		input, report, err = FromGethFilterQuery(q)
		return report, err
	}
	return execute(c, ctx, "FilterLogs", prepare, func(ctx context.Context, core *ethguard.Client) ([]ethapi.Log, ethguard.CallResult, error) {
		return core.FilterLogs(ctx, input)
	}, func(logs []ethapi.Log, _ ethguard.CallResult) ([]types.Log, ConversionReport, error) {
		out := make([]types.Log, len(logs))
		report := ConversionReport{}
		for i, l := range logs {
			v, item, err := ToGethLog(l)
			report.merge(item)
			if err != nil {
				return nil, report, err
			}
			out[i] = v
		}
		return out, report, nil
	})
}

// BlockReceipts fetches the complete receipt set through core.
func (c *Client) BlockReceipts(ctx context.Context, ref gethrpc.BlockNumberOrHash) ([]*types.Receipt, error) {
	var input ethapi.BlockReference
	prepare := func() (ConversionReport, error) {
		var err error
		input, err = fromBlockReference(ref)
		return ConversionReport{}, err
	}
	return execute(c, ctx, "BlockReceipts", prepare, func(ctx context.Context, core *ethguard.Client) ([]ethapi.Receipt, ethguard.CallResult, error) {
		return core.BlockReceipts(ctx, input)
	}, func(rows []ethapi.Receipt, _ ethguard.CallResult) ([]*types.Receipt, ConversionReport, error) {
		return toGethReceipts(rows)
	})
}

// SyncProgress converts the standard counters and reports unavailable geth-specific fields.
func (c *Client) SyncProgress(ctx context.Context) (*ethereum.SyncProgress, error) {
	return execute(c, ctx, "SyncProgress", noPrepare, func(ctx context.Context, core *ethguard.Client) (*ethapi.SyncProgress, ethguard.CallResult, error) {
		return core.SyncProgress(ctx)
	}, syncProgressResult)
}

// FeeHistory preserves arbitrary-precision fees and reports blob-only data absent from geth's result.
func (c *Client) FeeHistory(ctx context.Context, blockCount uint64, lastBlock *big.Int, rewardPercentiles []float64) (*ethereum.FeeHistory, error) {
	return execute(c, ctx, "FeeHistory", noPrepare, func(ctx context.Context, core *ethguard.Client) (*ethapi.FeeHistoryResult, ethguard.CallResult, error) {
		return core.FeeHistory(ctx, blockCount, lastBlock, rewardPercentiles)
	}, feeHistoryResult)
}

// SimulateV1 keeps execution and adjudication in core; extra simulation block
// fields absent from ethclient.SimulateBlockResult are reported to the observer.
func (c *Client) SimulateV1(ctx context.Context, opts ethclient.SimulateOptions, ref *gethrpc.BlockNumberOrHash) ([]ethclient.SimulateBlockResult, error) {
	var input ethapi.SimulateV1Request
	var base *ethapi.SimulateBlockReference
	prepare := func() (ConversionReport, error) {
		var report ConversionReport
		var err error
		input, report, err = fromSimulate(opts)
		if err == nil && ref != nil {
			var v ethapi.BlockReference
			v, err = fromBlockReference(*ref)
			base = &v
		}
		return report, err
	}
	return execute(c, ctx, "SimulateV1", prepare, func(ctx context.Context, core *ethguard.Client) ([]ethapi.SimulateBlock, ethguard.CallResult, error) {
		return core.SimulateV1(ctx, input, base)
	}, simulateResult)
}

// SendTransaction broadcasts the original signed transaction through core.
func (c *Client) SendTransaction(ctx context.Context, tx *types.Transaction) error {
	prepare := func() (ConversionReport, error) {
		if tx == nil {
			return ConversionReport{}, conversionError("Transaction", "value", "nil transaction", nil)
		}
		return ConversionReport{}, nil
	}
	_, err := execute(c, ctx, "SendTransaction", prepare, func(ctx context.Context, core *ethguard.Client) (struct{}, ethguard.CallResult, error) {
		result, err := core.SendTransaction(ctx, tx)
		return struct{}{}, result, err
	}, identity[struct{}])
	return err
}

// SendTransactionSync broadcasts through core and converts its observed receipt.
func (c *Client) SendTransactionSync(ctx context.Context, tx *types.Transaction, timeout *time.Duration) (*types.Receipt, error) {
	prepare := func() (ConversionReport, error) {
		if tx == nil {
			return ConversionReport{}, conversionError("Transaction", "value", "nil transaction", nil)
		}
		return ConversionReport{}, nil
	}
	return execute(c, ctx, "SendTransactionSync", prepare, func(ctx context.Context, core *ethguard.Client) (*ethapi.Receipt, ethguard.CallResult, error) {
		return core.SendTransactionSync(ctx, tx, timeout)
	}, receiptResult)
}

// SendRawTransactionSync preserves core's broadcast and receipt-wait decisions.
func (c *Client) SendRawTransactionSync(ctx context.Context, rawTx []byte, timeout *time.Duration) (*types.Receipt, error) {
	return execute(c, ctx, "SendRawTransactionSync", noPrepare, func(ctx context.Context, core *ethguard.Client) (*ethapi.Receipt, ethguard.CallResult, error) {
		return core.SendRawTransactionSync(ctx, rawTx, timeout)
	}, receiptResult)
}
