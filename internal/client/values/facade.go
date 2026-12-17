// The remaining per-method typed projections: every decoder here owns the
// wire-to-value shape for exactly one method's resolved value. There is no
// universal decoder by design — null, pending, NotFound and malformed
// semantics stay method-specific and visible at each entry point.
package values

import (
	"encoding/json"
	"strconv"

	"github.com/codermaybe/ethguard/ethapi"
)

// DecodeAccessListResult returns the official generated object with optional
// field presence intact, rather than a second handwritten business structure.
func DecodeAccessListResult(raw json.RawMessage) (*ethapi.AccessListResult, error) {
	value, err := ethapi.NewAccessListResult(raw)
	if err != nil {
		return nil, wrapMalformed("decode access list result", err)
	}
	return &value, nil
}

// DecodeFeeHistory preserves the complete official generated fee-history value,
// including exact numeric ratios and optional blob-fee fields.
func DecodeFeeHistory(raw json.RawMessage) (*ethapi.FeeHistoryResult, error) {
	value, err := ethapi.NewFeeHistoryResult(raw)
	if err != nil {
		return nil, wrapMalformed("decode fee history", err)
	}
	return &value, nil
}

// DecodeGasEstimate shapes the selected eth_estimateGas quantity. It does not
// establish a cross-source agreement guarantee.
func DecodeGasEstimate(raw json.RawMessage) (uint64, error) {
	gas, err := ethapi.NewEstimateGasResult(raw)
	if err != nil {
		return 0, wrapMalformed("decode gas estimate", err)
	}
	value, err := strconv.ParseUint(string(gas)[2:], 16, 64)
	if err != nil {
		return 0, wrapMalformed("decode gas estimate", err)
	}
	return value, nil
}

// DecodeLogsAdmitted projects only a successful query's canonical value. The
// object owner already checked mined completeness and timestamps.
// Encoding does not inherit the original response's JSON safety budget.
func DecodeLogsAdmitted(raw json.RawMessage) ([]ethapi.Log, error) {
	value, err := ethapi.NewGetLogsResult(raw)
	if err != nil {
		return nil, wrapMalformed("decode logs", err)
	}
	if value.NewLogs != nil {
		return *value.NewLogs, nil
	}
	if value.NewBlockOrTransactionHashes != nil && len(*value.NewBlockOrTransactionHashes) == 0 {
		return []ethapi.Log{}, nil
	}
	return nil, wrapMalformed("decode logs: expected log objects", nil)
}

// DecodeSyncProgressAdmitted projects a successful query's canonical value. A false
// result means the source reports no ongoing sync. Provider-specific counters
// are delivered separately by the execution evidence channels.
func DecodeSyncProgressAdmitted(raw json.RawMessage) (*ethapi.SyncProgress, error) {
	status, err := ethapi.NewSyncingResult(raw)
	if err != nil {
		return nil, wrapMalformed("decode sync progress", err)
	}
	if status.NotSyncing != nil && *status.NotSyncing {
		return nil, wrapMalformed("syncing boolean true is not a shape sources return", nil)
	}
	return status.SyncingProgress, nil
}
