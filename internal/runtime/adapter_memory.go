package runtime

import (
	"context"
	"fmt"
	"math"

	"github.com/codermaybe/ethguard/internal/rpccall/methods"
	"github.com/codermaybe/ethguard/internal/rpccall/read"
	"github.com/codermaybe/ethguard/rpc"
)

// AdapterOutput is a closed native consumer declaration, not an amount chosen
// by a caller. The client independently checks the actual native result type.
type AdapterOutput uint8

const (
	AdapterIdentity AdapterOutput = iota + 1
	AdapterHeader
	AdapterFullBlock
	AdapterTransaction
	AdapterReceipt
	AdapterBlockReceipts
	AdapterLogs
	AdapterFeeHistory
	AdapterSimulate
	AdapterSyncProgress
)

type AdapterInputLimits struct {
	MaxBytes        int64
	MaxItems        uint64
	MaxDepth        int
	MaxDependencies uint64
}

// BeginAdapterCallEntry selects the complete native/conversion/audit amount
// before the one entry is classified. No later phase can enlarge this lease.
func (r *Runtime) BeginAdapterCallEntry(ctx context.Context, entry CallEntry, method string, output AdapterOutput) (*CallReservation, rpc.Decision, error) {
	if !validAdapterOutput(entry, method, output) {
		return nil, r.callRejection(errCallMemoryUnsupported), errCallMemoryUnsupported
	}
	return r.beginCallEntry(ctx, entry, method, output)
}

func validAdapterOutput(entry CallEntry, method string, output AdapterOutput) bool {
	if entry == CallEntryBroadcast {
		return method == methods.MethodSendRawTransaction && output == AdapterIdentity
	}
	if entry == CallEntryTransactionSync {
		return method == methods.MethodSendRawTransaction && output == AdapterReceipt
	}
	if entry != CallEntryNativeRead {
		return false
	}
	switch output {
	case AdapterIdentity:
		switch method {
		case methods.MethodChainID, methods.MethodNetVersion, methods.MethodBlockNumber, methods.MethodPeerCount,
			methods.MethodGasPrice, methods.MethodMaxPriorityFeePerGas, methods.MethodBlobBaseFee,
			methods.MethodGetBalance, methods.MethodGetTransactionCount, methods.MethodGetStorageAt,
			methods.MethodGetCode, methods.MethodGetBlockTransactionCountByHash,
			methods.MethodGetBlockTransactionCountByNumber, methods.MethodGetTransactionByBlockHashAndIndex,
			methods.MethodCall, methods.MethodEstimateGas:
			return true
		}
	case AdapterHeader, AdapterFullBlock:
		return method == methods.MethodGetBlockByHash || method == methods.MethodGetBlockByNumber
	case AdapterTransaction:
		return method == methods.MethodGetTransactionByHash || method == methods.MethodGetTransactionByBlockHashAndIndex
	case AdapterReceipt:
		return method == methods.MethodGetTransactionReceipt
	case AdapterBlockReceipts:
		return method == methods.MethodGetBlockReceipts
	case AdapterLogs:
		return method == methods.MethodGetLogs
	case AdapterFeeHistory:
		return method == methods.MethodFeeHistory
	case AdapterSimulate:
		return method == methods.MethodSimulateV1
	case AdapterSyncProgress:
		return method == methods.MethodSyncing
	}
	return false
}

func adapterNoParams(method string) bool {
	switch method {
	case methods.MethodChainID, methods.MethodNetVersion, methods.MethodBlockNumber, methods.MethodPeerCount,
		methods.MethodGasPrice, methods.MethodMaxPriorityFeePerGas, methods.MethodBlobBaseFee, methods.MethodSyncing:
		return true
	}
	return false
}

func adapterAdd(values ...uint64) (uint64, error) {
	var amount uint64
	for _, value := range values {
		if value > math.MaxUint64-amount {
			return 0, adapterAmountError()
		}
		amount += value
	}
	return amount, nil
}

func adapterScale(value uint64) (uint64, error) {
	if value > math.MaxUint64/256 {
		return 0, adapterAmountError()
	}
	return value * 256, nil
}

func adapterAmountError() error {
	return fmt.Errorf("runtime: adapter workset overflows: %w", rpc.ErrMemoryBudget)
}

func adapterFromBytes(limits read.ReceiveLimits, method string) (uint64, error) {
	if adapterNoParams(method) {
		return 0, nil
	}
	if limits.Request.MaxBytes <= 0 {
		return 0, errCallMemoryUnsupported
	}
	input, err := adapterAdd(uint64(limits.Request.MaxBytes), limits.Request.MaxItems)
	if err != nil {
		return 0, err
	}
	return adapterScale(input)
}

func adapterToBytes(limits read.ReceiveLimits, output AdapterOutput) (uint64, error) {
	if output == AdapterIdentity || output == AdapterSyncProgress {
		return 0, nil
	}
	if limits.ResponseLimit <= 0 {
		return 0, errCallMemoryUnsupported
	}
	input := uint64(limits.ResponseLimit)
	switch output {
	case AdapterHeader, AdapterTransaction, AdapterReceipt, AdapterBlockReceipts, AdapterFeeHistory, AdapterSimulate:
	case AdapterLogs:
		if limits.MaxRetainedResponseBytes > limits.ResponseLimit {
			input = uint64(limits.MaxRetainedResponseBytes)
		}
	case AdapterFullBlock:
		var err error
		input, err = adapterAdd(input, 32771)
		if err != nil {
			return 0, err
		}
	default:
		return 0, errCallMemoryUnsupported
	}
	return adapterScale(input)
}

func adapterCallBytes(base uint64, limits read.ReceiveLimits, method string, output AdapterOutput) (uint64, error) {
	from, err := adapterFromBytes(limits, method)
	if err != nil {
		return 0, err
	}
	to, err := adapterToBytes(limits, output)
	if err != nil {
		return 0, err
	}
	return adapterAdd(base, base, from, to, 65536)
}

func adapterTransactionBytes(write, receipt uint64, writeLimits, receiptLimits read.ReceiveLimits) (uint64, uint64, error) {
	from, err := adapterFromBytes(writeLimits, methods.MethodSendRawTransaction)
	if err != nil {
		return 0, 0, err
	}
	to, err := adapterToBytes(receiptLimits, AdapterReceipt)
	if err != nil {
		return 0, 0, err
	}
	write, err = adapterAdd(write, from, 65536)
	if err != nil {
		return 0, 0, err
	}
	receipt, err = adapterAdd(receipt, to)
	return write, receipt, err
}

// AdapterLimits reveals only immutable scalar bounds after entry creation.
// Processing and network still require the original live reservation.
func (s *CallReservation) AdapterLimits() AdapterInputLimits {
	if s == nil || s.evidenceGenerations != 4 {
		return AdapterInputLimits{}
	}
	limits := s.limits.Request
	if s.session != nil {
		limits = s.session.writeLimits.Request
	}
	if adapterNoParams(s.method) {
		return AdapterInputLimits{}
	}
	return AdapterInputLimits{limits.MaxBytes, limits.MaxItems, limits.MaxDepth, limits.MaxDependencies}
}
