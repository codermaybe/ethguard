package memorybench_test

// Default adapter timing includes geth conversion, with no result capture,
// raw evidence capture, logger or audit callback installed.
import (
	"context"
	"fmt"
	"math/big"
	"testing"
	"time"

	"github.com/codermaybe/ethguard/ethadapter"
	ethereum "github.com/ethereum/go-ethereum"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/ethclient"
	gethrpc "github.com/ethereum/go-ethereum/rpc"
)

type mcAdapterCase struct {
	Name, WireMethod, Kind string
	Run                    func(context.Context, *ethadapter.Client) error
}

func mcAdapterCases(t testing.TB, f *mcFixtures) []mcAdapterCase {
	t.Helper()
	blockHash := common.HexToHash(string(f.BlockHash))
	txHash := common.HexToHash(string(f.TxHash))
	address := common.HexToAddress(string(f.Address))
	key := common.HexToHash("0x1")
	height := big.NewInt(16)
	percentiles := []float64{50}
	syncTimeout := 2 * time.Second
	to := common.HexToAddress("0xbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb")
	call := ethereum.CallMsg{From: address, To: &to, Data: []byte{1, 2}}
	filter := ethereum.FilterQuery{BlockHash: &blockHash}
	reference := gethrpc.BlockNumberOrHashWithHash(blockHash, false)
	simulateBase := gethrpc.BlockNumberOrHashWithHash(common.HexToHash(string(*f.SimulateBase.BlockHash)), false)
	a0 := common.HexToAddress("0xc000000000000000000000000000000000000000")
	a1 := common.HexToAddress("0xc100000000000000000000000000000000000000")
	a2 := common.HexToAddress("0xc200000000000000000000000000000000000000")
	simulate := ethclient.SimulateOptions{BlockStateCalls: []ethclient.SimulateBlock{{
		StateOverrides: map[common.Address]ethereum.OverrideAccount{a0: {Balance: big.NewInt(1000)}},
		Calls:          []ethereum.CallMsg{{From: a0, To: &a1, Value: big.NewInt(1000)}, {From: a1, To: &a2, Value: big.NewInt(1000)}},
	}}}
	return []mcAdapterCase{
		{Name: "BlockByHash", WireMethod: "eth_getBlockByHash", Kind: "read", Run: func(ctx context.Context, c *ethadapter.Client) error {
			value, err := c.BlockByHash(ctx, blockHash)
			if err == nil && !(value != nil && value.Hash() == blockHash && len(value.Transactions()) == 1 && value.Transactions()[0].Hash() == txHash) {
				err = fmt.Errorf("BlockByHash adapter value witness failed")
			}
			return err
		}},
		{Name: "BlockByNumber", WireMethod: "eth_getBlockByHash", Kind: "read", Run: func(ctx context.Context, c *ethadapter.Client) error {
			value, err := c.BlockByNumber(ctx, nil)
			if err == nil && !(value != nil && value.Hash() == blockHash && len(value.Transactions()) == 1 && value.Transactions()[0].Hash() == txHash) {
				err = fmt.Errorf("BlockByNumber adapter value witness failed")
			}
			return err
		}},
		{Name: "HeaderByHash", WireMethod: "eth_getBlockByHash", Kind: "read", Run: func(ctx context.Context, c *ethadapter.Client) error {
			value, err := c.HeaderByHash(ctx, blockHash)
			if err == nil && !(value != nil && value.Hash() == blockHash && value.Number != nil && value.Number.Uint64() == 16) {
				err = fmt.Errorf("HeaderByHash adapter value witness failed")
			}
			return err
		}},
		{Name: "HeaderByNumber", WireMethod: "eth_getBlockByHash", Kind: "read", Run: func(ctx context.Context, c *ethadapter.Client) error {
			value, err := c.HeaderByNumber(ctx, nil)
			if err == nil && !(value != nil && value.Hash() == blockHash && value.Number != nil && value.Number.Uint64() == 16) {
				err = fmt.Errorf("HeaderByNumber adapter value witness failed")
			}
			return err
		}},
		{Name: "BlockNumber", WireMethod: "eth_getBlockByNumber", Kind: "read", Run: func(ctx context.Context, c *ethadapter.Client) error {
			value, err := c.BlockNumber(ctx)
			if err == nil && !(value == 16) {
				err = fmt.Errorf("BlockNumber adapter value witness failed")
			}
			return err
		}},
		{Name: "ChainID", WireMethod: "eth_chainId", Kind: "read", Run: func(ctx context.Context, c *ethadapter.Client) error {
			value, err := c.ChainID(ctx)
			if err == nil && !(value != nil && value.Int64() == 1) {
				err = fmt.Errorf("ChainID adapter value witness failed")
			}
			return err
		}},
		{Name: "NetworkID", WireMethod: "net_version", Kind: "read", Run: func(ctx context.Context, c *ethadapter.Client) error {
			value, err := c.NetworkID(ctx)
			if err == nil && !(value != nil && value.Int64() == 1) {
				err = fmt.Errorf("NetworkID adapter value witness failed")
			}
			return err
		}},
		{Name: "BalanceAt", WireMethod: "eth_getBalance", Kind: "read", Run: func(ctx context.Context, c *ethadapter.Client) error {
			value, err := c.BalanceAt(ctx, address, nil)
			if err == nil && !(value != nil && value.Int64() == 100) {
				err = fmt.Errorf("BalanceAt adapter value witness failed")
			}
			return err
		}},
		{Name: "BalanceAtHash", WireMethod: "eth_getBalance", Kind: "read", Run: func(ctx context.Context, c *ethadapter.Client) error {
			value, err := c.BalanceAtHash(ctx, address, blockHash)
			if err == nil && !(value != nil && value.Int64() == 100) {
				err = fmt.Errorf("BalanceAtHash adapter value witness failed")
			}
			return err
		}},
		{Name: "PendingBalanceAt", WireMethod: "eth_getBalance", Kind: "read", Run: func(ctx context.Context, c *ethadapter.Client) error {
			value, err := c.PendingBalanceAt(ctx, address)
			if err == nil && !(value != nil && value.Int64() == 100) {
				err = fmt.Errorf("PendingBalanceAt adapter value witness failed")
			}
			return err
		}},
		{Name: "NonceAt", WireMethod: "eth_getTransactionCount", Kind: "read", Run: func(ctx context.Context, c *ethadapter.Client) error {
			value, err := c.NonceAt(ctx, address, nil)
			if err == nil && !(value == 7) {
				err = fmt.Errorf("NonceAt adapter value witness failed")
			}
			return err
		}},
		{Name: "NonceAtHash", WireMethod: "eth_getTransactionCount", Kind: "read", Run: func(ctx context.Context, c *ethadapter.Client) error {
			value, err := c.NonceAtHash(ctx, address, blockHash)
			if err == nil && !(value == 7) {
				err = fmt.Errorf("NonceAtHash adapter value witness failed")
			}
			return err
		}},
		{Name: "PendingNonceAt", WireMethod: "eth_getTransactionCount", Kind: "read", Run: func(ctx context.Context, c *ethadapter.Client) error {
			value, err := c.PendingNonceAt(ctx, address)
			if err == nil && !(value == 7) {
				err = fmt.Errorf("PendingNonceAt adapter value witness failed")
			}
			return err
		}},
		{Name: "StorageAt", WireMethod: "eth_getStorageAt", Kind: "read", Run: func(ctx context.Context, c *ethadapter.Client) error {
			value, err := c.StorageAt(ctx, address, key, nil)
			if err == nil && !(len(value) == 32 && value[31] == 1) {
				err = fmt.Errorf("StorageAt adapter value witness failed")
			}
			return err
		}},
		{Name: "StorageAtHash", WireMethod: "eth_getStorageAt", Kind: "read", Run: func(ctx context.Context, c *ethadapter.Client) error {
			value, err := c.StorageAtHash(ctx, address, key, blockHash)
			if err == nil && !(len(value) == 32 && value[31] == 1) {
				err = fmt.Errorf("StorageAtHash adapter value witness failed")
			}
			return err
		}},
		{Name: "PendingStorageAt", WireMethod: "eth_getStorageAt", Kind: "read", Run: func(ctx context.Context, c *ethadapter.Client) error {
			value, err := c.PendingStorageAt(ctx, address, key)
			if err == nil && !(len(value) == 32 && value[31] == 1) {
				err = fmt.Errorf("PendingStorageAt adapter value witness failed")
			}
			return err
		}},
		{Name: "CodeAt", WireMethod: "eth_getCode", Kind: "read", Run: func(ctx context.Context, c *ethadapter.Client) error {
			value, err := c.CodeAt(ctx, address, nil)
			if err == nil && !(len(value) == 2 && value[0] == 0x60 && value[1] == 0) {
				err = fmt.Errorf("CodeAt adapter value witness failed")
			}
			return err
		}},
		{Name: "CodeAtHash", WireMethod: "eth_getCode", Kind: "read", Run: func(ctx context.Context, c *ethadapter.Client) error {
			value, err := c.CodeAtHash(ctx, address, blockHash)
			if err == nil && !(len(value) == 2 && value[0] == 0x60 && value[1] == 0) {
				err = fmt.Errorf("CodeAtHash adapter value witness failed")
			}
			return err
		}},
		{Name: "PendingCodeAt", WireMethod: "eth_getCode", Kind: "read", Run: func(ctx context.Context, c *ethadapter.Client) error {
			value, err := c.PendingCodeAt(ctx, address)
			if err == nil && !(len(value) == 2 && value[0] == 0x60 && value[1] == 0) {
				err = fmt.Errorf("PendingCodeAt adapter value witness failed")
			}
			return err
		}},
		{Name: "PeerCount", WireMethod: "net_peerCount", Kind: "read", Run: func(ctx context.Context, c *ethadapter.Client) error {
			value, err := c.PeerCount(ctx)
			if err == nil && !(value == 2) {
				err = fmt.Errorf("PeerCount adapter value witness failed")
			}
			return err
		}},
		{Name: "SyncProgress", WireMethod: "eth_syncing", Kind: "read", Run: func(ctx context.Context, c *ethadapter.Client) error {
			value, err := c.SyncProgress(ctx)
			if err == nil && !(value == nil) {
				err = fmt.Errorf("SyncProgress adapter value witness failed")
			}
			return err
		}},
		{Name: "TransactionByHash", WireMethod: "eth_getTransactionByHash", Kind: "read", Run: func(ctx context.Context, c *ethadapter.Client) error {
			value, pending, err := c.TransactionByHash(ctx, txHash)
			if err == nil && !(value != nil && !pending && value.Hash() == txHash) {
				err = fmt.Errorf("TransactionByHash adapter value witness failed")
			}
			return err
		}},
		{Name: "TransactionCount", WireMethod: "eth_getBlockTransactionCountByHash", Kind: "read", Run: func(ctx context.Context, c *ethadapter.Client) error {
			value, err := c.TransactionCount(ctx, blockHash)
			if err == nil && !(value == 1) {
				err = fmt.Errorf("TransactionCount adapter value witness failed")
			}
			return err
		}},
		{Name: "TransactionInBlock", WireMethod: "eth_getTransactionByBlockHashAndIndex", Kind: "read", Run: func(ctx context.Context, c *ethadapter.Client) error {
			value, err := c.TransactionInBlock(ctx, blockHash, 0)
			if err == nil && !(value != nil && value.Hash() == txHash) {
				err = fmt.Errorf("TransactionInBlock adapter value witness failed")
			}
			return err
		}},
		{Name: "TransactionSender", WireMethod: "eth_getTransactionByBlockHashAndIndex", Kind: "read", Run: func(ctx context.Context, c *ethadapter.Client) error {
			value, err := c.TransactionSender(ctx, f.TxBinary, blockHash, 0)
			if err == nil && !(value == address) {
				err = fmt.Errorf("TransactionSender adapter value witness failed")
			}
			return err
		}},
		{Name: "PendingTransactionCount", WireMethod: "eth_getBlockTransactionCountByNumber", Kind: "read", Run: func(ctx context.Context, c *ethadapter.Client) error {
			value, err := c.PendingTransactionCount(ctx)
			if err == nil && !(value == 1) {
				err = fmt.Errorf("PendingTransactionCount adapter value witness failed")
			}
			return err
		}},
		{Name: "TransactionReceipt", WireMethod: "eth_getTransactionReceipt", Kind: "read", Run: func(ctx context.Context, c *ethadapter.Client) error {
			value, err := c.TransactionReceipt(ctx, txHash)
			if err == nil && !(value != nil && value.TxHash == txHash && value.BlockHash == blockHash && len(value.Logs) == 1) {
				err = fmt.Errorf("TransactionReceipt adapter value witness failed")
			}
			return err
		}},
		{Name: "BlockReceipts", WireMethod: "eth_getBlockReceipts", Kind: "read", Run: func(ctx context.Context, c *ethadapter.Client) error {
			value, err := c.BlockReceipts(ctx, reference)
			if err == nil && !(len(value) == 1 && value[0] != nil && value[0].TxHash == txHash && value[0].BlockHash == blockHash) {
				err = fmt.Errorf("BlockReceipts adapter value witness failed")
			}
			return err
		}},
		{Name: "FilterLogs", WireMethod: "eth_getLogs", Kind: "read", Run: func(ctx context.Context, c *ethadapter.Client) error {
			value, err := c.FilterLogs(ctx, filter)
			if err == nil && !(len(value) == 1 && value[0].TxHash == txHash && value[0].BlockHash == blockHash) {
				err = fmt.Errorf("FilterLogs adapter value witness failed")
			}
			return err
		}},
		{Name: "CallContract", WireMethod: "eth_call", Kind: "read", Run: func(ctx context.Context, c *ethadapter.Client) error {
			value, err := c.CallContract(ctx, call, nil)
			if err == nil && !(len(value) == 2 && value[0] == 1 && value[1] == 2) {
				err = fmt.Errorf("CallContract adapter value witness failed")
			}
			return err
		}},
		{Name: "CallContractAtHash", WireMethod: "eth_call", Kind: "read", Run: func(ctx context.Context, c *ethadapter.Client) error {
			value, err := c.CallContractAtHash(ctx, call, blockHash)
			if err == nil && !(len(value) == 2 && value[0] == 1 && value[1] == 2) {
				err = fmt.Errorf("CallContractAtHash adapter value witness failed")
			}
			return err
		}},
		{Name: "PendingCallContract", WireMethod: "eth_call", Kind: "read", Run: func(ctx context.Context, c *ethadapter.Client) error {
			value, err := c.PendingCallContract(ctx, call)
			if err == nil && !(len(value) == 2 && value[0] == 1 && value[1] == 2) {
				err = fmt.Errorf("PendingCallContract adapter value witness failed")
			}
			return err
		}},
		{Name: "EstimateGas", WireMethod: "eth_estimateGas", Kind: "read", Run: func(ctx context.Context, c *ethadapter.Client) error {
			value, err := c.EstimateGas(ctx, call)
			if err == nil && !(value == 30000) {
				err = fmt.Errorf("EstimateGas adapter value witness failed")
			}
			return err
		}},
		{Name: "EstimateGasAtBlock", WireMethod: "eth_estimateGas", Kind: "read", Run: func(ctx context.Context, c *ethadapter.Client) error {
			value, err := c.EstimateGasAtBlock(ctx, call, height)
			if err == nil && !(value == 30000) {
				err = fmt.Errorf("EstimateGasAtBlock adapter value witness failed")
			}
			return err
		}},
		{Name: "EstimateGasAtBlockHash", WireMethod: "eth_estimateGas", Kind: "read", Run: func(ctx context.Context, c *ethadapter.Client) error {
			value, err := c.EstimateGasAtBlockHash(ctx, call, blockHash)
			if err == nil && !(value == 30000) {
				err = fmt.Errorf("EstimateGasAtBlockHash adapter value witness failed")
			}
			return err
		}},
		{Name: "SuggestGasTipCap", WireMethod: "eth_maxPriorityFeePerGas", Kind: "read", Run: func(ctx context.Context, c *ethadapter.Client) error {
			value, err := c.SuggestGasTipCap(ctx)
			if err == nil && !(value != nil && value.Int64() == 1) {
				err = fmt.Errorf("SuggestGasTipCap adapter value witness failed")
			}
			return err
		}},
		{Name: "SuggestGasPrice", WireMethod: "eth_gasPrice", Kind: "read", Run: func(ctx context.Context, c *ethadapter.Client) error {
			value, err := c.SuggestGasPrice(ctx)
			if err == nil && !(value != nil && value.Int64() == 2) {
				err = fmt.Errorf("SuggestGasPrice adapter value witness failed")
			}
			return err
		}},
		{Name: "BlobBaseFee", WireMethod: "eth_blobBaseFee", Kind: "read", Run: func(ctx context.Context, c *ethadapter.Client) error {
			value, err := c.BlobBaseFee(ctx)
			if err == nil && !(value != nil && value.Int64() == 1) {
				err = fmt.Errorf("BlobBaseFee adapter value witness failed")
			}
			return err
		}},
		{Name: "FeeHistory", WireMethod: "eth_feeHistory", Kind: "read", Run: func(ctx context.Context, c *ethadapter.Client) error {
			value, err := c.FeeHistory(ctx, 1, height, percentiles)
			if err == nil && !(value != nil && value.OldestBlock != nil && value.OldestBlock.Int64() == 16 && len(value.BaseFee) == 2 && len(value.GasUsedRatio) == 1) {
				err = fmt.Errorf("FeeHistory adapter value witness failed")
			}
			return err
		}},
		{Name: "SimulateV1", WireMethod: "eth_simulateV1", Kind: "read", Run: func(ctx context.Context, c *ethadapter.Client) error {
			value, err := c.SimulateV1(ctx, simulate, &simulateBase)
			if err == nil && !(len(value) == 1 && value[0].Number != nil && value[0].Number.Int64() == 61 && len(value[0].Calls) == 2 && value[0].Calls[0].Status == 1 && value[0].Calls[1].Status == 1) {
				err = fmt.Errorf("SimulateV1 adapter value witness failed")
			}
			return err
		}},
		{Name: "SendTransaction", WireMethod: "eth_sendRawTransaction", Kind: "write", Run: func(ctx context.Context, c *ethadapter.Client) error {
			err := c.SendTransaction(ctx, f.TxBinary)
			return err
		}},
		{Name: "SendRawTransactionSync", WireMethod: "eth_sendRawTransaction", Kind: "sync", Run: func(ctx context.Context, c *ethadapter.Client) error {
			value, err := c.SendRawTransactionSync(ctx, f.Binary, &syncTimeout)
			if err == nil && !(value != nil && value.TxHash == txHash && value.BlockHash == blockHash && len(value.Logs) == 1) {
				err = fmt.Errorf("SendRawTransactionSync adapter value witness failed")
			}
			return err
		}},
		{Name: "SendTransactionSync", WireMethod: "eth_sendRawTransaction", Kind: "sync", Run: func(ctx context.Context, c *ethadapter.Client) error {
			value, err := c.SendTransactionSync(ctx, f.TxBinary, &syncTimeout)
			if err == nil && !(value != nil && value.TxHash == txHash && value.BlockHash == blockHash && len(value.Logs) == 1) {
				err = fmt.Errorf("SendTransactionSync adapter value witness failed")
			}
			return err
		}},
	}
}

func BenchmarkMemoryAdapter(b *testing.B) {
	f := mcMakeFixtures(b)
	const n = 3
	server := mcStartServer(b, f.Config, n)
	for _, tc := range mcAdapterCases(b, f) {
		if !mcSelected(b, "Adapter/"+tc.Name) {
			continue
		}
		b.Run(tc.Name, func(b *testing.B) {
			core := mcOpen(b, server)
			c := ethadapter.New(core)
			ctx := context.Background()
			if err := tc.Run(ctx, c); err != nil {
				b.Fatal(err)
			}
			before := server.Counts()
			b.ReportAllocs()
			b.ResetTimer()
			for range b.N {
				if err := tc.Run(ctx, c); err != nil {
					b.Fatal(err)
				}
			}
			b.StopTimer()
			counts := server.Counts()
			if tc.Kind == "sync" && counts["eth_getTransactionReceipt"] < before["eth_getTransactionReceipt"]+uint64(b.N) {
				b.Fatal("sync write did not query its receipt for each operation")
			}
			if counts[tc.WireMethod] < before[tc.WireMethod]+uint64(b.N) {
				b.Fatalf("%s measured %d business requests for %d operations: %v", tc.Name, counts[tc.WireMethod]-before[tc.WireMethod], b.N, counts)
			}
		})
	}
}
