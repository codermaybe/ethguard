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
	// Check response dimensions while they are borrowed spans, before a
	// provider can make a small request allocate an unrelated large matrix.
	fields, err := feeHistoryFields(value)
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
	if err := validateRewardWidth(value, rewardWidth); err != nil {
		return nil, err
	}
	// The selected alias is the data actually decoded. Exact-key binding alone
	// must not let a later alias substitute an unrelated larger matrix.
	if reward := fields["reward"]; !absentArray(reward) {
		if err := validateRewardRows(reward, rewardWidth); err != nil {
			return nil, err
		}
	}
	model, err := parseFeeHistory(value)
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

func validateRewardWidth(value json.RawMessage, width int) error {
	fields, err := jsonsafe.ObjectFields(value)
	if err != nil {
		return fmt.Errorf("%w: %v", rpc.ErrMalformedResponse, err)
	}
	raw, present := fields["reward"]
	if !present {
		if width > 0 {
			return fmt.Errorf("%w: reward absent but %d percentiles requested", rpc.ErrMalformedResponse, width)
		}
		return nil
	}
	rows, err := jsonsafe.Parse(raw)
	if err != nil {
		return fmt.Errorf("%w: reward: %v", rpc.ErrMalformedResponse, err)
	}
	if rows.Kind() == 'n' {
		if width > 0 {
			return fmt.Errorf("%w: reward null but %d percentiles requested", rpc.ErrMalformedResponse, width)
		}
		return nil
	}
	return validateRewardRows(rows, width)
}

func validateRewardRows(rows jsonsafe.Value, width int) error {
	return rows.Elements(func(i int, row jsonsafe.Value) error {
		n, err := optionalArrayLen(row)
		if err != nil {
			return fmt.Errorf("%w: reward row %d: %v", rpc.ErrMalformedResponse, i, err)
		}
		if n != width {
			return fmt.Errorf("%w: reward row %d width %d does not match the %d requested percentiles", rpc.ErrMalformedResponse, i, n, width)
		}
		return nil
	})
}
