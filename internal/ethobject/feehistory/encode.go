package feehistory

import (
	"encoding/json"
	"fmt"

	"github.com/codermaybe/ethguard/ethapi"
	"github.com/codermaybe/ethguard/internal/jsonsafe"
	"github.com/codermaybe/ethguard/rpc"
)

// Encode returns the checked standard value directly. Decimal quantity
// rendering is confined to Normalize's historical comparison key.
func Encode(value json.RawMessage) (json.RawMessage, error) {
	model, err := parseFeeHistory(value)
	if err != nil {
		return nil, fmt.Errorf("feeHistory: %w", err)
	}
	return encodeModel(model)
}

func encodeModel(model *ethapi.FeeHistoryResult) (json.RawMessage, error) {
	// Preserve the established omission of empty optional arrays.
	if model.Reward != nil && len(*model.Reward) == 0 {
		model.Reward = nil
	}
	if model.BlobGasUsedRatio != nil && len(*model.BlobGasUsedRatio) == 0 {
		model.BlobGasUsedRatio = nil
	}
	return model.MarshalJSON()
}

// PrepareResponse retains one validated model through request binding and
// canonical encoding. Exact reward-key binding remains distinct from the
// alias-aware object grammar and runs after count binding, before encoding.
func PrepareResponse(req rpc.Request, value json.RawMessage, rewardWidth int) (json.RawMessage, error) {
	if err := jsonsafe.Validate(value); err != nil {
		return nil, fmt.Errorf("feeHistory JSON: %w", err)
	}
	model, err := parseFeeHistory(value)
	if err != nil {
		return nil, fmt.Errorf("feeHistory: %w", err)
	}
	if err := validateBlockCount(req.Params, len(model.GasUsedRatio)); err != nil {
		return nil, err
	}
	if err := validateRewardWidth(value, rewardWidth); err != nil {
		return nil, err
	}
	canonical, err := encodeModel(model)
	if err != nil {
		return nil, err
	}
	if err := jsonsafe.Validate(canonical); err != nil {
		return nil, fmt.Errorf("canonical feeHistory JSON: %w", err)
	}
	return canonical, nil
}

func validateRewardWidth(value json.RawMessage, width int) error {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(value, &fields); err != nil {
		return fmt.Errorf("%w: %v", rpc.ErrMalformedResponse, err)
	}
	raw, present := fields["reward"]
	if !present {
		if width > 0 {
			return fmt.Errorf("%w: reward absent but %d percentiles requested", rpc.ErrMalformedResponse, width)
		}
		return nil
	}
	var rows *[]json.RawMessage
	if err := json.Unmarshal(raw, &rows); err != nil {
		return fmt.Errorf("%w: reward: %v", rpc.ErrMalformedResponse, err)
	}
	if rows == nil {
		if width > 0 {
			return fmt.Errorf("%w: reward null but %d percentiles requested", rpc.ErrMalformedResponse, width)
		}
		return nil
	}
	for i, row := range *rows {
		var samples []json.RawMessage
		if err := json.Unmarshal(row, &samples); err != nil {
			return fmt.Errorf("%w: reward row %d: %v", rpc.ErrMalformedResponse, i, err)
		}
		if len(samples) != width {
			return fmt.Errorf("%w: reward row %d width %d does not match the %d requested percentiles", rpc.ErrMalformedResponse, i, len(samples), width)
		}
	}
	return nil
}
