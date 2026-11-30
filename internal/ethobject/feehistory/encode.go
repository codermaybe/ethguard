package feehistory

import (
	"encoding/json"
	"fmt"
)

// Encode returns the checked standard value directly. Decimal quantity
// rendering is confined to Normalize's historical comparison key.
func Encode(value json.RawMessage) (json.RawMessage, error) {
	model, err := parseFeeHistory(value)
	if err != nil {
		return nil, fmt.Errorf("feeHistory: %w", err)
	}
	// Preserve the established omission of empty optional arrays.
	if model.Reward != nil && len(*model.Reward) == 0 {
		model.Reward = nil
	}
	if model.BlobGasUsedRatio != nil && len(*model.BlobGasUsedRatio) == 0 {
		model.BlobGasUsedRatio = nil
	}
	return model.MarshalJSON()
}
