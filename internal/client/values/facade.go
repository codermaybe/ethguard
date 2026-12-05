// The remaining per-method typed projections: every decoder here owns the
// wire-to-value shape for exactly one method's resolved value. There is no
// universal decoder by design — null, pending, NotFound and malformed
// semantics stay method-specific and visible at each entry point.
package values

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strconv"

	"github.com/codermaybe/ethguard/ethapi"
	logobject "github.com/codermaybe/ethguard/internal/ethobject/log"
	syncingobject "github.com/codermaybe/ethguard/internal/ethobject/syncing"
	"github.com/codermaybe/ethguard/internal/jsonsafe"
	"github.com/codermaybe/ethguard/internal/rpcschema/codec"
)

// jsonNull reports whether the raw value is JSON null (whitespace tolerated).
// A method answer that is null is a shape question, not a decode default:
// decoders that own a null rule must see through surrounding whitespace, or a
// padded null would slip past the check and take the zero-value path.
func jsonNull(raw json.RawMessage) bool {
	return string(bytes.TrimSpace(raw)) == "null"
}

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
	if jsonNull(raw) {
		return 0, wrapMalformed("decode gas estimate: JSON null", nil)
	}
	folded, err := codec.FoldWireHexCase(raw)
	if err != nil {
		return 0, wrapMalformed("decode gas estimate", err)
	}
	gas, err := ethapi.NewQuantity64(folded)
	if err != nil {
		return 0, wrapMalformed("decode gas estimate", err)
	}
	value, _ := strconv.ParseUint(string(gas)[2:], 16, 64)
	return value, nil
}

// DecodeLogs checks raw provider logs, including complete mined-log fields and
// the provider alias rules. Successful queries use DecodeLogsAdmitted instead.
func DecodeLogs(raw json.RawMessage) ([]ethapi.Log, error) {
	if jsonNull(raw) {
		return nil, wrapMalformed("log array is JSON null", nil)
	}
	logs, err := logobject.Decode(raw)
	if err != nil {
		return nil, wrapMalformed("decode logs", err)
	}
	return logs, nil
}

// DecodeLogsAdmitted projects only a successful query's canonical value. The
// object owner already checked mined completeness, aliases and timestamps.
// Encoding does not inherit the original response's JSON safety budget.
func DecodeLogsAdmitted(raw json.RawMessage) ([]ethapi.Log, error) {
	if jsonNull(raw) {
		return nil, wrapMalformed("log array is JSON null", nil)
	}
	if err := jsonsafe.Validate(raw); err != nil {
		return nil, wrapMalformed("decode logs", fmt.Errorf("log JSON: %w", err))
	}
	var rows []json.RawMessage
	if err := json.Unmarshal(raw, &rows); err != nil || rows == nil {
		return nil, wrapMalformed("decode logs: expected an array", err)
	}
	logs := make([]ethapi.Log, 0, len(rows))
	for i, row := range rows {
		value, err := ethapi.NewLog(row)
		if err != nil {
			return nil, wrapMalformed(fmt.Sprintf("decode logs[%d]", i), err)
		}
		logs = append(logs, value)
	}
	return logs, nil
}

// DecodeSyncProgress returns the official generated progress object. A false
// result means the source reports no ongoing sync. Provider-specific counters
// are delivered separately by the execution evidence channels.
func DecodeSyncProgress(raw json.RawMessage) (*ethapi.SyncProgress, error) {
	status, err := syncingobject.Decode(raw)
	if err != nil {
		return nil, wrapMalformed("decode sync progress", err)
	}
	if status.NotSyncing != nil && *status.NotSyncing {
		return nil, wrapMalformed("syncing boolean true is not a shape sources return", nil)
	}
	return status.SyncingProgress, nil
}
