package memorybench_test

import (
	"context"
	"encoding/json"
	"fmt"
	"math/big"
	"testing"
	"time"

	"github.com/codermaybe/ethguard"
	"github.com/codermaybe/ethguard/ethapi"
	"github.com/codermaybe/ethguard/rpc"
)

type mcMethodCase struct {
	Name, WireMethod, Kind string
	Status                 rpc.Status
	Raw                    json.RawMessage
	Run                    func(context.Context, *ethguard.Client) (ethguard.CallResult, error)
}

func mcCases(t testing.TB, f *mcFixtures) []mcMethodCase {
	t.Helper()
	key := ethapi.Hash("0x0000000000000000000000000000000000000000000000000000000000000001")
	height := big.NewInt(16)
	percentiles := []float64{50}
	syncTimeout := 2 * time.Second
	genericReference := map[string]any{"blockHash": string(f.BlockHash)}
	genericFilter := map[string]any{"blockHash": string(f.BlockHash)}
	genericSimulateBase := map[string]any{"blockHash": string(*f.SimulateBase.BlockHash)}
	cases := []mcMethodCase{
		{Name: "AnchorBlockHash", WireMethod: "eth_getBlockByNumber", Kind: "anchor", Status: rpc.Corroborated, Raw: f.Config.HeadersByHash[string(f.BlockHash)], Run: func(ctx context.Context, c *ethguard.Client) (ethguard.CallResult, error) {
			value, result, err := c.AnchorBlockHash(ctx)
			if err == nil && !(value == string(f.BlockHash)) {
				err = fmt.Errorf("AnchorBlockHash value witness failed")
			}
			return result, err
		}},
		{Name: "AnchorBlockHashForTag", WireMethod: "eth_getBlockByNumber", Kind: "anchor", Status: rpc.Corroborated, Raw: f.Config.HeadersByHash[string(f.BlockHash)], Run: func(ctx context.Context, c *ethguard.Client) (ethguard.CallResult, error) {
			value, result, err := c.AnchorBlockHashForTag(ctx, "safe")
			if err == nil && !(value == string(f.BlockHash)) {
				err = fmt.Errorf("AnchorBlockHashForTag value witness failed")
			}
			return result, err
		}},
		{Name: "AnchorBlockHeight", WireMethod: "eth_getBlockByNumber", Kind: "anchor", Status: rpc.Corroborated, Raw: f.Config.HeadersByHash[string(f.BlockHash)], Run: func(ctx context.Context, c *ethguard.Client) (ethguard.CallResult, error) {
			value, result, err := c.AnchorBlockHeight(ctx)
			if err == nil && !(value == 16) {
				err = fmt.Errorf("AnchorBlockHeight value witness failed")
			}
			return result, err
		}},
		{Name: "BlockByHash", WireMethod: "eth_getBlockByHash", Kind: "read", Status: rpc.Corroborated, Raw: f.BlockRaw, Run: func(ctx context.Context, c *ethguard.Client) (ethguard.CallResult, error) {
			value, result, err := c.BlockByHash(ctx, f.BlockHash)
			if err == nil && !(value != nil && value.Hash == f.BlockHash && value.Transactions.FullTransactions != nil && len(*value.Transactions.FullTransactions) == 1) {
				err = fmt.Errorf("BlockByHash value witness failed")
			}
			return result, err
		}},
		{Name: "BlockByNumber", WireMethod: "eth_getBlockByHash", Kind: "read", Status: rpc.Corroborated, Raw: f.BlockRaw, Run: func(ctx context.Context, c *ethguard.Client) (ethguard.CallResult, error) {
			value, result, err := c.BlockByNumber(ctx, nil)
			if err == nil && !(value != nil && value.Hash == f.BlockHash && value.Transactions.FullTransactions != nil && len(*value.Transactions.FullTransactions) == 1) {
				err = fmt.Errorf("BlockByNumber value witness failed")
			}
			return result, err
		}},
		{Name: "HeaderByHash", WireMethod: "eth_getBlockByHash", Kind: "read", Status: rpc.Corroborated, Raw: f.Config.HeadersByHash[string(f.BlockHash)], Run: func(ctx context.Context, c *ethguard.Client) (ethguard.CallResult, error) {
			value, result, err := c.HeaderByHash(ctx, f.BlockHash)
			if err == nil && !(value != nil && value.Hash == f.BlockHash && value.Number == "0x10") {
				err = fmt.Errorf("HeaderByHash value witness failed")
			}
			return result, err
		}},
		{Name: "HeaderByNumber", WireMethod: "eth_getBlockByHash", Kind: "read", Status: rpc.Corroborated, Raw: f.Config.HeadersByHash[string(f.BlockHash)], Run: func(ctx context.Context, c *ethguard.Client) (ethguard.CallResult, error) {
			value, result, err := c.HeaderByNumber(ctx, nil)
			if err == nil && !(value != nil && value.Hash == f.BlockHash && value.Number == "0x10") {
				err = fmt.Errorf("HeaderByNumber value witness failed")
			}
			return result, err
		}},
		{Name: "BlockNumber", WireMethod: "eth_getBlockByNumber", Kind: "read", Status: rpc.Corroborated, Raw: json.RawMessage(`"0x10"`), Run: func(ctx context.Context, c *ethguard.Client) (ethguard.CallResult, error) {
			value, result, err := c.BlockNumber(ctx)
			if err == nil && !(value == 16) {
				err = fmt.Errorf("BlockNumber value witness failed")
			}
			return result, err
		}},
		{Name: "ChainID", WireMethod: "eth_chainId", Kind: "read", Status: rpc.Corroborated, Raw: f.Config.Routes["eth_chainId"], Run: func(ctx context.Context, c *ethguard.Client) (ethguard.CallResult, error) {
			value, result, err := c.ChainID(ctx)
			if err == nil && !(value != nil && value.Int64() == 1) {
				err = fmt.Errorf("ChainID value witness failed")
			}
			return result, err
		}},
		{Name: "NetworkID", WireMethod: "net_version", Kind: "read", Status: rpc.Corroborated, Raw: f.Config.Routes["net_version"], Run: func(ctx context.Context, c *ethguard.Client) (ethguard.CallResult, error) {
			value, result, err := c.NetworkID(ctx)
			if err == nil && !(value != nil && value.Int64() == 1) {
				err = fmt.Errorf("NetworkID value witness failed")
			}
			return result, err
		}},
		{Name: "BalanceAt", WireMethod: "eth_getBalance", Kind: "read", Status: rpc.Corroborated, Raw: f.Config.Routes["eth_getBalance"], Run: func(ctx context.Context, c *ethguard.Client) (ethguard.CallResult, error) {
			value, result, err := c.BalanceAt(ctx, f.Address, nil)
			if err == nil && !(value != nil && value.Int64() == 100) {
				err = fmt.Errorf("BalanceAt value witness failed")
			}
			return result, err
		}},
		{Name: "BalanceAtHash", WireMethod: "eth_getBalance", Kind: "read", Status: rpc.Corroborated, Raw: f.Config.Routes["eth_getBalance"], Run: func(ctx context.Context, c *ethguard.Client) (ethguard.CallResult, error) {
			value, result, err := c.BalanceAtHash(ctx, f.Address, f.BlockHash)
			if err == nil && !(value != nil && value.Int64() == 100) {
				err = fmt.Errorf("BalanceAtHash value witness failed")
			}
			return result, err
		}},
		{Name: "PendingBalanceAt", WireMethod: "eth_getBalance", Kind: "read", Status: rpc.Selected, Raw: f.Config.Routes["eth_getBalance"], Run: func(ctx context.Context, c *ethguard.Client) (ethguard.CallResult, error) {
			value, result, err := c.PendingBalanceAt(ctx, f.Address)
			if err == nil && !(value != nil && value.Int64() == 100) {
				err = fmt.Errorf("PendingBalanceAt value witness failed")
			}
			return result, err
		}},
		{Name: "NonceAt", WireMethod: "eth_getTransactionCount", Kind: "read", Status: rpc.Corroborated, Raw: f.Config.Routes["eth_getTransactionCount"], Run: func(ctx context.Context, c *ethguard.Client) (ethguard.CallResult, error) {
			value, result, err := c.NonceAt(ctx, f.Address, nil)
			if err == nil && !(value == 7) {
				err = fmt.Errorf("NonceAt value witness failed")
			}
			return result, err
		}},
		{Name: "NonceAtHash", WireMethod: "eth_getTransactionCount", Kind: "read", Status: rpc.Corroborated, Raw: f.Config.Routes["eth_getTransactionCount"], Run: func(ctx context.Context, c *ethguard.Client) (ethguard.CallResult, error) {
			value, result, err := c.NonceAtHash(ctx, f.Address, f.BlockHash)
			if err == nil && !(value == 7) {
				err = fmt.Errorf("NonceAtHash value witness failed")
			}
			return result, err
		}},
		{Name: "PendingNonceAt", WireMethod: "eth_getTransactionCount", Kind: "read", Status: rpc.Selected, Raw: f.Config.Routes["eth_getTransactionCount"], Run: func(ctx context.Context, c *ethguard.Client) (ethguard.CallResult, error) {
			value, result, err := c.PendingNonceAt(ctx, f.Address)
			if err == nil && !(value == 7) {
				err = fmt.Errorf("PendingNonceAt value witness failed")
			}
			return result, err
		}},
		{Name: "StorageAt", WireMethod: "eth_getStorageAt", Kind: "read", Status: rpc.Corroborated, Raw: f.Config.Routes["eth_getStorageAt"], Run: func(ctx context.Context, c *ethguard.Client) (ethguard.CallResult, error) {
			value, result, err := c.StorageAt(ctx, f.Address, key, nil)
			if err == nil && !(len(value) == 32 && value[31] == 1) {
				err = fmt.Errorf("StorageAt value witness failed")
			}
			return result, err
		}},
		{Name: "StorageAtHash", WireMethod: "eth_getStorageAt", Kind: "read", Status: rpc.Corroborated, Raw: f.Config.Routes["eth_getStorageAt"], Run: func(ctx context.Context, c *ethguard.Client) (ethguard.CallResult, error) {
			value, result, err := c.StorageAtHash(ctx, f.Address, key, f.BlockHash)
			if err == nil && !(len(value) == 32 && value[31] == 1) {
				err = fmt.Errorf("StorageAtHash value witness failed")
			}
			return result, err
		}},
		{Name: "PendingStorageAt", WireMethod: "eth_getStorageAt", Kind: "read", Status: rpc.Selected, Raw: f.Config.Routes["eth_getStorageAt"], Run: func(ctx context.Context, c *ethguard.Client) (ethguard.CallResult, error) {
			value, result, err := c.PendingStorageAt(ctx, f.Address, key)
			if err == nil && !(len(value) == 32 && value[31] == 1) {
				err = fmt.Errorf("PendingStorageAt value witness failed")
			}
			return result, err
		}},
		{Name: "CodeAt", WireMethod: "eth_getCode", Kind: "read", Status: rpc.Corroborated, Raw: f.Config.Routes["eth_getCode"], Run: func(ctx context.Context, c *ethguard.Client) (ethguard.CallResult, error) {
			value, result, err := c.CodeAt(ctx, f.Address, nil)
			if err == nil && !(len(value) == 2 && value[0] == 0x60 && value[1] == 0) {
				err = fmt.Errorf("CodeAt value witness failed")
			}
			return result, err
		}},
		{Name: "CodeAtHash", WireMethod: "eth_getCode", Kind: "read", Status: rpc.Corroborated, Raw: f.Config.Routes["eth_getCode"], Run: func(ctx context.Context, c *ethguard.Client) (ethguard.CallResult, error) {
			value, result, err := c.CodeAtHash(ctx, f.Address, f.BlockHash)
			if err == nil && !(len(value) == 2 && value[0] == 0x60 && value[1] == 0) {
				err = fmt.Errorf("CodeAtHash value witness failed")
			}
			return result, err
		}},
		{Name: "PendingCodeAt", WireMethod: "eth_getCode", Kind: "read", Status: rpc.Selected, Raw: f.Config.Routes["eth_getCode"], Run: func(ctx context.Context, c *ethguard.Client) (ethguard.CallResult, error) {
			value, result, err := c.PendingCodeAt(ctx, f.Address)
			if err == nil && !(len(value) == 2 && value[0] == 0x60 && value[1] == 0) {
				err = fmt.Errorf("PendingCodeAt value witness failed")
			}
			return result, err
		}},
		{Name: "PeerCount", WireMethod: "net_peerCount", Kind: "read", Status: rpc.Selected, Raw: f.Config.Routes["net_peerCount"], Run: func(ctx context.Context, c *ethguard.Client) (ethguard.CallResult, error) {
			value, result, err := c.PeerCount(ctx)
			if err == nil && !(value == 2) {
				err = fmt.Errorf("PeerCount value witness failed")
			}
			return result, err
		}},
		{Name: "SyncProgress", WireMethod: "eth_syncing", Kind: "read", Status: rpc.Selected, Raw: f.Config.Routes["eth_syncing"], Run: func(ctx context.Context, c *ethguard.Client) (ethguard.CallResult, error) {
			value, result, err := c.SyncProgress(ctx)
			if err == nil && !(value == nil) {
				err = fmt.Errorf("SyncProgress value witness failed")
			}
			return result, err
		}},
		{Name: "TransactionByHash", WireMethod: "eth_getTransactionByHash", Kind: "read", Status: rpc.Corroborated, Raw: f.Config.Routes["eth_getTransactionByHash"], Run: func(ctx context.Context, c *ethguard.Client) (ethguard.CallResult, error) {
			value, pending, result, err := c.TransactionByHash(ctx, f.TxHash)
			if err == nil && !(value != nil && !pending && value.SignedLegacyTransaction != nil && value.SignedLegacyTransaction.Hash == f.TxHash) {
				err = fmt.Errorf("TransactionByHash value witness failed")
			}
			return result, err
		}},
		{Name: "TransactionCount", WireMethod: "eth_getBlockTransactionCountByHash", Kind: "read", Status: rpc.Corroborated, Raw: f.Config.Routes["eth_getBlockTransactionCountByHash"], Run: func(ctx context.Context, c *ethguard.Client) (ethguard.CallResult, error) {
			value, result, err := c.TransactionCount(ctx, f.BlockHash)
			if err == nil && !(value == 1) {
				err = fmt.Errorf("TransactionCount value witness failed")
			}
			return result, err
		}},
		{Name: "TransactionInBlock", WireMethod: "eth_getTransactionByBlockHashAndIndex", Kind: "read", Status: rpc.Corroborated, Raw: f.Config.Routes["eth_getTransactionByBlockHashAndIndex"], Run: func(ctx context.Context, c *ethguard.Client) (ethguard.CallResult, error) {
			value, result, err := c.TransactionInBlock(ctx, f.BlockHash, 0)
			if err == nil && !(value != nil && value.SignedLegacyTransaction != nil && value.SignedLegacyTransaction.Hash == f.TxHash) {
				err = fmt.Errorf("TransactionInBlock value witness failed")
			}
			return result, err
		}},
		{Name: "TransactionSender", WireMethod: "eth_getTransactionByBlockHashAndIndex", Kind: "read", Status: rpc.Corroborated, Raw: f.Config.Routes["eth_getTransactionByBlockHashAndIndex"], Run: func(ctx context.Context, c *ethguard.Client) (ethguard.CallResult, error) {
			value, result, err := c.TransactionSender(ctx, f.TxNative, f.BlockHash, 0)
			if err == nil && !(value == f.Address) {
				err = fmt.Errorf("TransactionSender value witness failed")
			}
			return result, err
		}},
		{Name: "PendingTransactionCount", WireMethod: "eth_getBlockTransactionCountByNumber", Kind: "read", Status: rpc.Selected, Raw: f.Config.Routes["eth_getBlockTransactionCountByNumber"], Run: func(ctx context.Context, c *ethguard.Client) (ethguard.CallResult, error) {
			value, result, err := c.PendingTransactionCount(ctx)
			if err == nil && !(value == 1) {
				err = fmt.Errorf("PendingTransactionCount value witness failed")
			}
			return result, err
		}},
		{Name: "TransactionReceipt", WireMethod: "eth_getTransactionReceipt", Kind: "read", Status: rpc.Corroborated, Raw: f.Config.Routes["eth_getTransactionReceipt"], Run: func(ctx context.Context, c *ethguard.Client) (ethguard.CallResult, error) {
			value, result, err := c.TransactionReceipt(ctx, f.TxHash)
			if err == nil && !(value != nil && value.TransactionHash == f.TxHash && value.BlockHash == f.BlockHash && len(value.Logs) == 1) {
				err = fmt.Errorf("TransactionReceipt value witness failed")
			}
			return result, err
		}},
		{Name: "BlockReceipts", WireMethod: "eth_getBlockReceipts", Kind: "read", Status: rpc.Corroborated, Raw: f.Config.Routes["eth_getBlockReceipts"], Run: func(ctx context.Context, c *ethguard.Client) (ethguard.CallResult, error) {
			value, result, err := c.BlockReceipts(ctx, f.Reference)
			if err == nil && !(len(value) == 1 && value[0].TransactionHash == f.TxHash && value[0].BlockHash == f.BlockHash) {
				err = fmt.Errorf("BlockReceipts value witness failed")
			}
			return result, err
		}},
		{Name: "FilterLogs", WireMethod: "eth_getLogs", Kind: "read", Status: rpc.Corroborated, Raw: f.Config.Routes["eth_getLogs"], Run: func(ctx context.Context, c *ethguard.Client) (ethguard.CallResult, error) {
			value, result, err := c.FilterLogs(ctx, f.Filter)
			if err == nil && !(len(value) == 1 && value[0].TransactionHash == f.TxHash && value[0].BlockHash != nil && *value[0].BlockHash == f.BlockHash) {
				err = fmt.Errorf("FilterLogs value witness failed")
			}
			return result, err
		}},
		{Name: "CallContract", WireMethod: "eth_call", Kind: "read", Status: rpc.Corroborated, Raw: f.Config.Routes["eth_call"], Run: func(ctx context.Context, c *ethguard.Client) (ethguard.CallResult, error) {
			value, result, err := c.CallContract(ctx, f.Call, nil)
			if err == nil && !(len(value) == 2 && value[0] == 1 && value[1] == 2) {
				err = fmt.Errorf("CallContract value witness failed")
			}
			return result, err
		}},
		{Name: "CallContractAtHash", WireMethod: "eth_call", Kind: "read", Status: rpc.Corroborated, Raw: f.Config.Routes["eth_call"], Run: func(ctx context.Context, c *ethguard.Client) (ethguard.CallResult, error) {
			value, result, err := c.CallContractAtHash(ctx, f.Call, f.BlockHash)
			if err == nil && !(len(value) == 2 && value[0] == 1 && value[1] == 2) {
				err = fmt.Errorf("CallContractAtHash value witness failed")
			}
			return result, err
		}},
		{Name: "PendingCallContract", WireMethod: "eth_call", Kind: "read", Status: rpc.Selected, Raw: f.Config.Routes["eth_call"], Run: func(ctx context.Context, c *ethguard.Client) (ethguard.CallResult, error) {
			value, result, err := c.PendingCallContract(ctx, f.Call)
			if err == nil && !(len(value) == 2 && value[0] == 1 && value[1] == 2) {
				err = fmt.Errorf("PendingCallContract value witness failed")
			}
			return result, err
		}},
		{Name: "EstimateGas", WireMethod: "eth_estimateGas", Kind: "read", Status: rpc.Selected, Raw: f.Config.Routes["eth_estimateGas"], Run: func(ctx context.Context, c *ethguard.Client) (ethguard.CallResult, error) {
			value, result, err := c.EstimateGas(ctx, f.Call)
			if err == nil && !(value == 30000) {
				err = fmt.Errorf("EstimateGas value witness failed")
			}
			return result, err
		}},
		{Name: "EstimateGasAtBlock", WireMethod: "eth_estimateGas", Kind: "read", Status: rpc.Selected, Raw: f.Config.Routes["eth_estimateGas"], Run: func(ctx context.Context, c *ethguard.Client) (ethguard.CallResult, error) {
			value, result, err := c.EstimateGasAtBlock(ctx, f.Call, height)
			if err == nil && !(value == 30000) {
				err = fmt.Errorf("EstimateGasAtBlock value witness failed")
			}
			return result, err
		}},
		{Name: "EstimateGasAtBlockHash", WireMethod: "eth_estimateGas", Kind: "read", Status: rpc.Selected, Raw: f.Config.Routes["eth_estimateGas"], Run: func(ctx context.Context, c *ethguard.Client) (ethguard.CallResult, error) {
			value, result, err := c.EstimateGasAtBlockHash(ctx, f.Call, f.BlockHash)
			if err == nil && !(value == 30000) {
				err = fmt.Errorf("EstimateGasAtBlockHash value witness failed")
			}
			return result, err
		}},
		{Name: "SuggestGasTipCap", WireMethod: "eth_maxPriorityFeePerGas", Kind: "read", Status: rpc.Selected, Raw: f.Config.Routes["eth_maxPriorityFeePerGas"], Run: func(ctx context.Context, c *ethguard.Client) (ethguard.CallResult, error) {
			value, result, err := c.SuggestGasTipCap(ctx)
			if err == nil && !(value != nil && value.Int64() == 1) {
				err = fmt.Errorf("SuggestGasTipCap value witness failed")
			}
			return result, err
		}},
		{Name: "SuggestGasPrice", WireMethod: "eth_gasPrice", Kind: "read", Status: rpc.Selected, Raw: f.Config.Routes["eth_gasPrice"], Run: func(ctx context.Context, c *ethguard.Client) (ethguard.CallResult, error) {
			value, result, err := c.SuggestGasPrice(ctx)
			if err == nil && !(value != nil && value.Int64() == 2) {
				err = fmt.Errorf("SuggestGasPrice value witness failed")
			}
			return result, err
		}},
		{Name: "BlobBaseFee", WireMethod: "eth_blobBaseFee", Kind: "read", Status: rpc.Selected, Raw: f.Config.Routes["eth_blobBaseFee"], Run: func(ctx context.Context, c *ethguard.Client) (ethguard.CallResult, error) {
			value, result, err := c.BlobBaseFee(ctx)
			if err == nil && !(value != nil && value.Int64() == 1) {
				err = fmt.Errorf("BlobBaseFee value witness failed")
			}
			return result, err
		}},
		{Name: "FeeHistory", WireMethod: "eth_feeHistory", Kind: "read", Status: rpc.Corroborated, Raw: f.Config.Routes["eth_feeHistory"], Run: func(ctx context.Context, c *ethguard.Client) (ethguard.CallResult, error) {
			value, result, err := c.FeeHistory(ctx, 1, height, percentiles)
			if err == nil && !(value != nil && value.OldestBlock == "0x10" && len(value.BaseFeePerGas) == 2 && len(value.GasUsedRatio) == 1) {
				err = fmt.Errorf("FeeHistory value witness failed")
			}
			return result, err
		}},
		{Name: "CreateAccessList", WireMethod: "eth_createAccessList", Kind: "read", Status: rpc.Corroborated, Raw: f.Config.Routes["eth_createAccessList"], Run: func(ctx context.Context, c *ethguard.Client) (ethguard.CallResult, error) {
			value, result, err := c.CreateAccessList(ctx, f.Call, f.Reference)
			if err == nil && !(value != nil && value.GasUsed != nil && *value.GasUsed == "0x7530" && value.AccessList != nil && len(*value.AccessList) == 0) {
				err = fmt.Errorf("CreateAccessList value witness failed")
			}
			return result, err
		}},
		{Name: "SimulateV1", WireMethod: "eth_simulateV1", Kind: "read", Status: rpc.Corroborated, Raw: f.Config.Routes["eth_simulateV1"], Run: func(ctx context.Context, c *ethguard.Client) (ethguard.CallResult, error) {
			value, result, err := c.SimulateV1(ctx, f.Simulate, &f.SimulateBase)
			if err == nil && !(len(value) == 1 && value[0].Number == "0x3d" && len(value[0].Calls) == 2) {
				err = fmt.Errorf("SimulateV1 value witness failed")
			}
			return result, err
		}},
		{Name: "SendRawTransaction", WireMethod: "eth_sendRawTransaction", Kind: "write", Status: rpc.Corroborated, Raw: f.Config.Routes["eth_sendRawTransaction"], Run: func(ctx context.Context, c *ethguard.Client) (ethguard.CallResult, error) {
			result, err := c.SendRawTransaction(ctx, f.Binary)
			return result, err
		}},
		{Name: "SendTransaction", WireMethod: "eth_sendRawTransaction", Kind: "write", Status: rpc.Corroborated, Raw: f.Config.Routes["eth_sendRawTransaction"], Run: func(ctx context.Context, c *ethguard.Client) (ethguard.CallResult, error) {
			result, err := c.SendTransaction(ctx, f.TxBinary)
			return result, err
		}},
		{Name: "SendRawTransactionSync", WireMethod: "eth_sendRawTransaction", Kind: "sync", Status: rpc.Corroborated, Raw: f.Config.Routes["eth_sendRawTransaction"], Run: func(ctx context.Context, c *ethguard.Client) (ethguard.CallResult, error) {
			value, result, err := c.SendRawTransactionSync(ctx, f.Binary, &syncTimeout)
			if err == nil && !(value != nil && value.TransactionHash == f.TxHash && result.ReceiptWait != nil && result.ReceiptWait.LastObservation != nil && result.ReceiptWait.LastObservation.Sequence == 1) {
				err = fmt.Errorf("SendRawTransactionSync value witness failed")
			}
			return result, err
		}},
		{Name: "SendTransactionSync", WireMethod: "eth_sendRawTransaction", Kind: "sync", Status: rpc.Corroborated, Raw: f.Config.Routes["eth_sendRawTransaction"], Run: func(ctx context.Context, c *ethguard.Client) (ethguard.CallResult, error) {
			value, result, err := c.SendTransactionSync(ctx, f.TxBinary, &syncTimeout)
			if err == nil && !(value != nil && value.TransactionHash == f.TxHash && result.ReceiptWait != nil && result.ReceiptWait.LastObservation != nil && result.ReceiptWait.LastObservation.Sequence == 1) {
				err = fmt.Errorf("SendTransactionSync value witness failed")
			}
			return result, err
		}},
	}
	generic := []struct {
		method string
		params []any
		status rpc.Status
		raw    json.RawMessage
	}{
		{"eth_chainId", nil, rpc.Corroborated, f.Config.Routes["eth_chainId"]},
		{"eth_getBlockByHash", []any{string(f.BlockHash), true}, rpc.Corroborated, f.BlockRaw},
		{"eth_getBlockByNumber", []any{"0x10", true}, rpc.Corroborated, f.BlockRaw},
		{"eth_getBalance", []any{string(f.Address), genericReference}, rpc.Corroborated, f.Config.Routes["eth_getBalance"]},
		{"eth_getTransactionReceipt", []any{string(f.TxHash)}, rpc.Corroborated, f.Config.Routes["eth_getTransactionReceipt"]},
		{"eth_getTransactionByHash", []any{string(f.TxHash)}, rpc.Corroborated, f.Config.Routes["eth_getTransactionByHash"]},
		{"eth_getTransactionByBlockHashAndIndex", []any{string(f.BlockHash), "0x0"}, rpc.Corroborated, f.Config.Routes["eth_getTransactionByBlockHashAndIndex"]},
		{"eth_getBlockReceipts", []any{string(f.BlockHash)}, rpc.Corroborated, f.Config.Routes["eth_getBlockReceipts"]},
		{"eth_getTransactionCount", []any{string(f.Address), genericReference}, rpc.Corroborated, f.Config.Routes["eth_getTransactionCount"]},
		{"eth_getBlockTransactionCountByHash", []any{string(f.BlockHash)}, rpc.Corroborated, f.Config.Routes["eth_getBlockTransactionCountByHash"]},
		{"eth_getBlockTransactionCountByNumber", []any{"0x10"}, rpc.Corroborated, f.Config.Routes["eth_getBlockTransactionCountByNumber"]},
		{"eth_getStorageAt", []any{string(f.Address), string(key), genericReference}, rpc.Corroborated, f.Config.Routes["eth_getStorageAt"]},
		{"eth_getCode", []any{string(f.Address), genericReference}, rpc.Corroborated, f.Config.Routes["eth_getCode"]},
		{"eth_call", []any{f.Call, genericReference}, rpc.Corroborated, f.Config.Routes["eth_call"]},
		{"eth_simulateV1", []any{f.Simulate, genericSimulateBase}, rpc.Corroborated, f.Config.Routes["eth_simulateV1"]},
		{"eth_estimateGas", []any{f.Call, genericReference}, rpc.Selected, f.Config.Routes["eth_estimateGas"]},
		{"eth_getLogs", []any{genericFilter}, rpc.Corroborated, f.Config.Routes["eth_getLogs"]},
		{"eth_feeHistory", []any{"0x1", "0x10", percentiles}, rpc.Corroborated, f.Config.Routes["eth_feeHistory"]},
		{"eth_gasPrice", nil, rpc.Selected, f.Config.Routes["eth_gasPrice"]},
		{"eth_maxPriorityFeePerGas", nil, rpc.Selected, f.Config.Routes["eth_maxPriorityFeePerGas"]},
		{"eth_blobBaseFee", nil, rpc.Selected, f.Config.Routes["eth_blobBaseFee"]},
		{"eth_blockNumber", nil, rpc.Corroborated, f.Config.Routes["eth_blockNumber"]},
		{"eth_createAccessList", []any{f.Call, genericReference}, rpc.Corroborated, f.Config.Routes["eth_createAccessList"]},
		{"net_peerCount", nil, rpc.Selected, f.Config.Routes["net_peerCount"]},
		{"eth_syncing", nil, rpc.Selected, f.Config.Routes["eth_syncing"]},
		{"net_version", nil, rpc.Corroborated, f.Config.Routes["net_version"]},
		{"net_listening", nil, rpc.Selected, f.Config.Routes["net_listening"]},
	}
	for _, g := range generic {
		cases = append(cases, mcMethodCase{Name: "Call/" + g.method, WireMethod: g.method, Kind: "generic", Status: g.status, Raw: g.raw, Run: func(ctx context.Context, c *ethguard.Client) (ethguard.CallResult, error) {
			return c.Call(ctx, g.method, g.params...)
		}})
	}
	cases = append(cases, mcMethodCase{Name: "Sample", WireMethod: "eth_chainId", Kind: "sample", Raw: f.Config.Routes["eth_chainId"], Run: func(ctx context.Context, c *ethguard.Client) (ethguard.CallResult, error) {
		values, err := c.Sample(ctx, "eth_chainId")
		if err == nil {
			if len(values) != c.VotingMembers() {
				return ethguard.CallResult{}, fmt.Errorf("Sample source count %d", len(values))
			}
			for _, value := range values {
				if value.Response.Err() != nil || string(value.Response.Answer.Result) != `"0x1"` {
					return ethguard.CallResult{}, fmt.Errorf("Sample response witness failed")
				}
			}
		}
		return ethguard.CallResult{}, err
	}})
	return cases
}

func mcOpen(t testing.TB, s *mcServer) *ethguard.Client {
	t.Helper()
	cfg := ethguard.Config{ChainID: 1, Endpoints: s.Endpoints}
	c, err := ethguard.Open(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)
	// Identity handshakes and lazy HTTP connection creation are setup costs.
	if _, _, err := c.ChainID(context.Background()); err != nil {
		t.Fatal(err)
	}
	return c
}

func mcValidate(t testing.TB, tc mcMethodCase, f *mcFixtures, result ethguard.CallResult, err error, n int) {
	if err != nil || result.Err != nil {
		t.Fatalf("%s failed: returned=%v result=%v decision=%+v", tc.Name, err, result.Err, result.Decision)
	}
	switch tc.Kind {
	case "sample":
		return
	case "write", "sync":
		if !result.IsWriteAccepted() || result.WriteDecision.Hash != string(f.TxHash) {
			t.Fatalf("%s write witness: %+v", tc.Name, result.WriteDecision)
		}
	default:
		want := tc.Status
		if n == 1 && tc.Kind != "anchor" && tc.Status == rpc.Corroborated {
			want = rpc.Forwarded
		}
		if result.Decision == nil || result.Decision.Status != want {
			t.Fatalf("%s status=%+v want=%v", tc.Name, result.Decision, want)
		}
		if tc.Kind != "anchor" && len(result.Decision.Value) == 0 {
			t.Fatalf("%s has no result bytes", tc.Name)
		}
	}
}

// 48 typed/special RPC entry points + all 27 generic registered reads + Sample.
// Subscription setup/steady delivery is a separate lifecycle, not a unary op.
func BenchmarkMemoryMethods(b *testing.B) {
	f := mcMakeFixtures(b)
	const n = 3
	server := mcStartServer(b, f.Config, n)
	for _, tc := range mcCases(b, f) {
		if !mcSelected(b, "Native/"+tc.Name) {
			continue
		}
		b.Run(tc.Name, func(b *testing.B) {
			c := mcOpen(b, server)
			ctx := context.Background()
			result, err := tc.Run(ctx, c)
			mcValidate(b, tc, f, result, err, n)
			if tc.Kind == "generic" {
				want, e1 := c.Normalize(tc.WireMethod, tc.Raw)
				got, e2 := c.Normalize(tc.WireMethod, result.Decision.Value)
				if e1 != nil || e2 != nil || want != got {
					b.Fatalf("generic value witness %s: expected=%s/%v got=%s/%v", tc.Name, want, e1, got, e2)
				}
			}
			before := server.Counts()
			b.ReportAllocs()
			b.ResetTimer()
			for range b.N {
				result, err := tc.Run(ctx, c)
				mcValidate(b, tc, f, result, err, n)
			}
			b.StopTimer()
			counts := server.Counts()
			// BlockNumber is a derived public read over complete header evidence.
			witness := tc.WireMethod
			if witness == "eth_blockNumber" {
				witness = "eth_getBlockByNumber"
			}
			if tc.Name == "Call/eth_getBlockTransactionCountByNumber" {
				witness = "eth_getBlockTransactionCountByHash"
			}
			if counts[witness] < before[witness]+uint64(b.N) {
				b.Fatalf("%s measured %d business requests for %d operations: %v", tc.Name, counts[witness]-before[witness], b.N, counts)
			}
		})
	}
}
