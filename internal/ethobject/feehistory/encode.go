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
// canonical encoding. Exact reward-key binding runs after count binding,
// before typed construction and encoding.
func PrepareResponse(req rpc.Request, value json.RawMessage, rewardWidth int) (json.RawMessage, error) {
	view, err := jsonsafe.Parse(value)
	if err != nil {
		return nil, fmt.Errorf("feeHistory JSON: %w", err)
	}
	return PrepareResponseChecked(req, view, rewardWidth)
}

// PrepareResponseChecked shares one response view through dimension checks,
// request binding and typed construction. No raw subtree is validated again.
func PrepareResponseChecked(req rpc.Request, view jsonsafe.Value, rewardWidth int) (json.RawMessage, error) {
	// Bound dimensions before typed construction can allocate the matrix.
	fields, err := feeHistoryFields(view)
	if err != nil {
		return nil, fmt.Errorf("feeHistory: %w", err)
	}
	count, err := optionalArrayLen(fields["gasUsedRatio"])
	if err != nil {
		return nil, fmt.Errorf("gasUsedRatio: %w", err)
	}
	if err := validateBlockCount(req.Params, count); err != nil {
		return nil, err
	}
	reward := fields["reward"]
	if absentArray(reward) {
		if rewardWidth > 0 {
			return nil, fmt.Errorf("%w: reward absent but %d percentiles requested", rpc.ErrMalformedResponse, rewardWidth)
		}
	} else if err := validateRewardRows(reward, rewardWidth); err != nil {
		return nil, err
	}
	model, err := parseFeeHistoryChecked(view, fields)
	if err != nil {
		return nil, fmt.Errorf("feeHistory: %w", err)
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

func validateRewardRows(rows jsonsafe.Value, width int) error {
	return rows.Elements(func(i int, row jsonsafe.Value) error {
		n, err := optionalArrayLen(row)
		if err != nil {
			return fmt.Errorf("%w: reward row %d: %w", rpc.ErrMalformedResponse, i, err)
		}
		if n != width {
			return fmt.Errorf("%w: reward row %d width %d does not match the %d requested percentiles", rpc.ErrMalformedResponse, i, n, width)
		}
		return nil
	})
}
