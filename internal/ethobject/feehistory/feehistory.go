// Package feehistory contains the shared response validation rules for
// eth_feeHistory. Request parameter validation remains owned by methods.
package feehistory

import (
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"strconv"

	"github.com/codermaybe/ethguard/ethapi"
	"github.com/codermaybe/ethguard/internal/jsonsafe"
	"github.com/codermaybe/ethguard/internal/rpcschema/codec"
	"github.com/codermaybe/ethguard/internal/rpcschema/response"
	"github.com/codermaybe/ethguard/rpc"
)

// parseFeeHistory validates one response against the fee-history object
// rules shared by the comparison key and the protected value: oldestBlock is
// a wire quantity, baseFeePerGas tracks gasUsedRatio length plus one, the
// optional blob arrays keep their lengths, reward rows are uniform in width
// and track gasUsedRatio length, quantities are canonical wire quantities,
// and ratios pass the project ratio gate. Bare errors; callers add their own
// stage prefix.
func parseFeeHistory(value json.RawMessage) (*ethapi.FeeHistoryResult, error) {
	view, err := jsonsafe.Parse(value)
	if err != nil {
		return nil, fmt.Errorf("malformed response: %w", err)
	}
	fields, err := feeHistoryFields(view)
	if err != nil {
		return nil, err
	}
	return parseFeeHistoryChecked(view, fields)
}

func parseFeeHistoryChecked(view jsonsafe.Value, fields map[string]jsonsafe.Value) (*ethapi.FeeHistoryResult, error) {
	gasLength, err := optionalArrayLen(fields["gasUsedRatio"])
	if err != nil {
		return nil, fmt.Errorf("gasUsedRatio: %w", err)
	}
	for _, item := range []struct {
		name     string
		length   int
		optional bool
	}{
		{"baseFeePerGas", gasLength + 1, false},
		{"baseFeePerBlobGas", gasLength + 1, true},
		{"blobGasUsedRatio", gasLength, true},
	} {
		field := fields[item.name]
		if item.optional && absentArray(field) {
			continue
		}
		n, err := optionalArrayLen(field)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", item.name, err)
		}
		if n != item.length {
			suffix := ""
			if item.length == gasLength+1 {
				suffix = " plus one"
			}
			return nil, fmt.Errorf("%s must have gasUsedRatio length%s", item.name, suffix)
		}
	}
	if reward := fields["reward"]; !absentArray(reward) {
		n, err := reward.ArrayLen()
		if err != nil || n != gasLength {
			return nil, errors.New("reward must have gasUsedRatio length")
		}
		width := -1
		if err := reward.Elements(func(i int, row jsonsafe.Value) error {
			n, err := row.ArrayLen()
			if err != nil {
				return fmt.Errorf("reward[%d]: expected an array", i)
			}
			if width >= 0 && n != width {
				return errors.New("reward rows must have equal length")
			}
			width = n
			return nil
		}); err != nil {
			return nil, err
		}
	}
	projected, err := response.ProjectResult("eth_feeHistory", view)
	if err != nil {
		return nil, fmt.Errorf("feeHistory: %w", err)
	}
	model, err := ethapi.NewFeeHistoryResult(projected)
	if err != nil {
		return nil, fmt.Errorf("feeHistory: %w", err)
	}
	canonicalRatios := func(name string, values []ethapi.Number) error {
		for i, value := range values {
			number, err := codec.CanonicalRatio(json.RawMessage(value))
			if err != nil {
				return fmt.Errorf("%s[%d]: %w", name, i, err)
			}
			values[i] = ethapi.Number(number)
		}
		return nil
	}
	if err := canonicalRatios("gasUsedRatio", model.GasUsedRatio); err != nil {
		return nil, err
	}
	if model.BlobGasUsedRatio != nil {
		if err := canonicalRatios("blobGasUsedRatio", *model.BlobGasUsedRatio); err != nil {
			return nil, err
		}
	}
	return &model, nil
}

// feeHistoryFields borrows only exact official members for early dimension
// checks. No provider alias can change the array that those checks examine.
func feeHistoryFields(value jsonsafe.Value) (map[string]jsonsafe.Value, error) {
	fields := make(map[string]jsonsafe.Value, 6)
	err := value.Members(func(name string, field jsonsafe.Value) error {
		for _, known := range []string{"oldestBlock", "baseFeePerGas", "gasUsedRatio", "reward", "baseFeePerBlobGas", "blobGasUsedRatio"} {
			if name == known {
				if known != "oldestBlock" && field.Kind() != '[' {
					return errors.New("malformed response")
				}
				if known == "reward" && field.Kind() == '[' {
					if err := field.Elements(func(_ int, row jsonsafe.Value) error {
						if row.Kind() != '[' {
							return errors.New("malformed response")
						}
						return nil
					}); err != nil {
						return err
					}
				}
				fields[known] = field
				break
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if fields["oldestBlock"].Kind() == 0 {
		return nil, errors.New("malformed response")
	}
	return fields, nil
}

func absentArray(value jsonsafe.Value) bool { return value.Kind() == 0 }

func optionalArrayLen(value jsonsafe.Value) (int, error) {
	if absentArray(value) {
		return 0, nil
	}
	return value.ArrayLen()
}

// Normalize reduces one fee-history response to its comparison key. Quantities
// compare as decimals so any wire spelling the grammar accepts yields the same
// key; ratios stay the canonical decimal text admitted by the ratio gate.
func Normalize(value json.RawMessage) (string, error) {
	model, err := parseFeeHistory(value)
	if err != nil {
		return "", fmt.Errorf("feeHistory: %w", err)
	}
	key := struct {
		Oldest       string           `json:"oldestBlock"`
		Base         []string         `json:"baseFeePerGas"`
		Gas          []ethapi.Number  `json:"gasUsedRatio"`
		Reward       [][]string       `json:"reward,omitempty"`
		BaseBlob     []string         `json:"baseFeePerBlobGas,omitempty"`
		BlobGasRatio *[]ethapi.Number `json:"blobGasUsedRatio,omitempty"`
	}{
		Oldest: quantityDecimal(model.OldestBlock),
		Base:   quantityDecimals(model.BaseFeePerGas),
		Gas:    model.GasUsedRatio,
	}
	if model.Reward != nil {
		key.Reward = make([][]string, len(*model.Reward))
		for i, row := range *model.Reward {
			key.Reward[i] = quantityDecimals(row)
		}
	}
	if model.BaseFeePerBlobGas != nil {
		key.BaseBlob = quantityDecimals(*model.BaseFeePerBlobGas)
	}
	if model.BlobGasUsedRatio != nil && len(*model.BlobGasUsedRatio) != 0 {
		key.BlobGasRatio = model.BlobGasUsedRatio
	}
	encoded, err := json.Marshal(key)
	return string(encoded), err
}

// Decimal rendering belongs only to the standalone historical comparison key.
func quantityDecimal(value ethapi.Quantity) string {
	decimal, _ := codec.QuantityDecimal(string(value))
	return decimal
}

func quantityDecimals(values []ethapi.Quantity) []string {
	out := make([]string, len(values))
	for i, value := range values {
		out[i] = quantityDecimal(value)
	}
	return out
}

// ValidateForRequest checks the complete response before binding its validated
// gasUsedRatio length to the requested count. It shares Normalize's object
// validation without rendering an unused comparison key. Exact reward-key
// binding remains the method's responsibility.
func ValidateForRequest(req rpc.Request, value json.RawMessage) error {
	model, err := parseFeeHistory(value)
	if err != nil {
		return fmt.Errorf("feeHistory: %w", err)
	}
	return validateBlockCount(req.Params, len(model.GasUsedRatio))
}

func validateBlockCount(params []any, gasLength int) error {
	count, err := requestCount(params)
	if err != nil || count == 0 {
		return fmt.Errorf("invalid block count")
	}
	return compareBlockCount(gasLength, count)
}

func compareBlockCount(gasLength int, count uint64) error {
	if uint64(gasLength) != count {
		return fmt.Errorf("gasUsedRatio length %d does not match requested block count %d", gasLength, count)
	}
	return nil
}

func requestCount(params []any) (uint64, error) {
	if len(params) == 0 {
		return 0, fmt.Errorf("missing block count")
	}
	return requestQuantity(params[0])
}

func requestQuantity(value any) (uint64, error) {
	// The methods package owns the richer typed request grammar. Range
	// validation only needs the already-normalized JSON quantity in practice.
	if s, ok := value.(string); ok && len(s) >= 3 && s[:2] == "0x" {
		return strconv.ParseUint(s[2:], 16, 64)
	}
	switch n := value.(type) {
	case uint64:
		return n, nil
	case uint:
		return uint64(n), nil
	case uint32:
		return uint64(n), nil
	case uint16:
		return uint64(n), nil
	case uint8:
		return uint64(n), nil
	case int:
		if n < 0 {
			return 0, fmt.Errorf("invalid block count")
		}
		return uint64(n), nil
	case int64:
		if n < 0 {
			return 0, fmt.Errorf("invalid block count")
		}
		return uint64(n), nil
	case *big.Int:
		if n == nil || n.Sign() < 0 || !n.IsUint64() {
			return 0, fmt.Errorf("invalid block count")
		}
		return n.Uint64(), nil
	case json.Number:
		parsed, err := strconv.ParseUint(string(n), 10, 64)
		if err == nil {
			return parsed, nil
		}
	}
	return 0, fmt.Errorf("invalid block count")
}
