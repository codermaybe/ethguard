package ethadapter

import (
	"github.com/codermaybe/ethguard/internal/client/adapterbridge"
	"github.com/codermaybe/ethguard/rpc"
)

// This table selects a declared native operation, never a transport route.
// The owner independently checks the method and the native result's type.
func adapterDeclaration(method string) (adapterbridge.Declaration, error) {
	d := adapterbridge.Declaration{Kind: adapterbridge.NativeRead, Output: adapterbridge.Identity}
	switch method {
	case "ChainID":
		d.Method = "eth_chainId"
	case "NetworkID":
		d.Method = "net_version"
	case "BlockNumber":
		d.Method = "eth_blockNumber"
	case "PeerCount":
		d.Method = "net_peerCount"
	case "PendingTransactionCount":
		d.Method = "eth_getBlockTransactionCountByNumber"
	case "SuggestGasPrice":
		d.Method = "eth_gasPrice"
	case "SuggestGasTipCap":
		d.Method = "eth_maxPriorityFeePerGas"
	case "BlobBaseFee":
		d.Method = "eth_blobBaseFee"
	case "BalanceAt", "BalanceAtHash", "PendingBalanceAt":
		d.Method = "eth_getBalance"
	case "NonceAt", "NonceAtHash", "PendingNonceAt":
		d.Method = "eth_getTransactionCount"
	case "StorageAt", "StorageAtHash", "PendingStorageAt":
		d.Method = "eth_getStorageAt"
	case "CodeAt", "CodeAtHash", "PendingCodeAt":
		d.Method = "eth_getCode"
	case "TransactionCount":
		d.Method = "eth_getBlockTransactionCountByHash"
	case "HeaderByHash":
		d.Method = "eth_getBlockByHash"
		d.Output = adapterbridge.Header
	case "HeaderByNumber":
		d.Method = "eth_getBlockByNumber"
		d.Output = adapterbridge.Header
	case "BlockByHash":
		d.Method = "eth_getBlockByHash"
		d.Output = adapterbridge.FullBlock
	case "BlockByNumber":
		d.Method = "eth_getBlockByNumber"
		d.Output = adapterbridge.FullBlock
	case "TransactionByHash":
		d.Method = "eth_getTransactionByHash"
		d.Output = adapterbridge.Transaction
	case "TransactionInBlock":
		d.Method = "eth_getTransactionByBlockHashAndIndex"
		d.Output = adapterbridge.Transaction
	case "TransactionSender":
		d.Method = "eth_getTransactionByBlockHashAndIndex"
	case "TransactionReceipt":
		d.Method = "eth_getTransactionReceipt"
		d.Output = adapterbridge.Receipt
	case "CallContract", "CallContractAtHash", "PendingCallContract":
		d.Method = "eth_call"
	case "EstimateGas", "EstimateGasAtBlock", "EstimateGasAtBlockHash":
		d.Method = "eth_estimateGas"
	case "FilterLogs":
		d.Method = "eth_getLogs"
		d.Output = adapterbridge.Logs
	case "BlockReceipts":
		d.Method = "eth_getBlockReceipts"
		d.Output = adapterbridge.BlockReceipts
	case "SyncProgress":
		d.Method = "eth_syncing"
		d.Output = adapterbridge.SyncProgress
	case "FeeHistory":
		d.Method = "eth_feeHistory"
		d.Output = adapterbridge.FeeHistory
	case "SimulateV1":
		d.Method = "eth_simulateV1"
		d.Output = adapterbridge.Simulate
	case "SendTransaction":
		d.Method = "eth_sendRawTransaction"
		d.Kind = adapterbridge.Broadcast
		d.LibraryBinary = true
	case "SendTransactionSync", "SendRawTransactionSync":
		d.Method = "eth_sendRawTransaction"
		d.Kind = adapterbridge.TransactionSync
		d.Output = adapterbridge.Receipt
		d.LibraryBinary = method == "SendTransactionSync"
	default:
		return d, rpc.ErrInvalidRequest
	}
	return d, nil
}

type ordinaryAdapterScope struct{}

func (ordinaryAdapterScope) Prepare(_ func(adapterbridge.InputLimits) error, convert func() error) error {
	return convert()
}
func (ordinaryAdapterScope) Finish(convert func() error) error { return convert() }
func (ordinaryAdapterScope) LibraryBinary(fn func() ([]byte, error)) (adapterbridge.BinaryTransaction, error) {
	return ordinaryBinary(fn), nil
}

type ordinaryBinary func() ([]byte, error)

func (fn ordinaryBinary) MarshalBinary() ([]byte, error) { return fn() }

func unchangedInput(adapterbridge.Scope) (ConversionReport, error) { return ConversionReport{}, nil }
func memoryInput(values ...any) func(adapterbridge.InputLimits) error {
	return func(l adapterbridge.InputLimits) error { return checkMemoryInput(l, values...) }
}
