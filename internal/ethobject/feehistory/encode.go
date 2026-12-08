package feehistory

import (
	"encoding/json"
	"fmt"

	"github.com/codermaybe/ethguard/internal/jsonsafe"
	"github.com/codermaybe/ethguard/internal/rpcschema/response"
	"github.com/codermaybe/ethguard/rpc"
)

// Encode returns the checked standard value directly. Decimal quantity
// rendering is confined to Normalize's historical comparison key.
func Encode(value json.RawMessage) (json.RawMessage, error) {
	view, err := jsonsafe.Parse(value)
	if err != nil {
		return nil, fmt.Errorf("feeHistory: malformed response: %w", err)
	}
	fields, err := feeHistoryFields(view)
	if err != nil {
		return nil, fmt.Errorf("feeHistory: %w", err)
	}
	return encodeChecked(view, fields)
}

func encodeChecked(view jsonsafe.Value, fields map[string]jsonsafe.Value) (json.RawMessage, error) {
	if err := validateDimensions(fields); err != nil {
		return nil, fmt.Errorf("feeHistory: %w", err)
	}
	canonical, err := response.CanonicalFeeHistoryResult(view)
	if err != nil {
		return nil, fmt.Errorf("feeHistory: feeHistory: %w", err)
	}
	return canonical, nil
}

// PrepareResponse borrows one validated view through request binding and
// canonical encoding. Exact reward-key binding runs after count binding,
// before complete schema validation and encoding.
func PrepareResponse(req rpc.Request, value json.RawMessage, rewardWidth int) (json.RawMessage, error) {
	view, err := jsonsafe.Parse(value)
	if err != nil {
		return nil, fmt.Errorf("feeHistory JSON: %w", err)
	}
	return PrepareResponseChecked(req, view, rewardWidth)
}

// PrepareResponseChecked shares one response view through dimension checks,
// request binding and canonical encoding. No raw subtree is validated again.
func PrepareResponseChecked(req rpc.Request, view jsonsafe.Value, rewardWidth int) (json.RawMessage, error) {
	// Bind dimensions before the canonical output is allocated.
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
	return encodeChecked(view, fields)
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
