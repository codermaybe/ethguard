// Package feehistory contains the shared response validation rules for
// eth_feeHistory. Request parameter validation remains owned by methods.
package feehistory

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"strconv"
	"strings"

	"github.com/codermaybe/ethguard/ethapi"
	"github.com/codermaybe/ethguard/internal/jsonsafe"
	"github.com/codermaybe/ethguard/internal/rpcschema/codec"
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
	fields, err := feeHistoryFields(value)
	if err != nil {
		return nil, err
	}
	oldest, err := codec.CanonicalQuantity(fields["oldestBlock"].Raw())
	if err != nil {
		return nil, fmt.Errorf("oldestBlock: %w", err)
	}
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
	// The candidate contains at most six encoded fields. Arrays are traversed
	// and checked one scalar at a time; no []RawMessage or any tree is built.
	oldestRaw, _ := json.Marshal(oldest)
	candidate := map[string]json.RawMessage{"oldestBlock": oldestRaw}
	for _, name := range []string{"baseFeePerGas", "baseFeePerBlobGas", "gasUsedRatio", "blobGasUsedRatio"} {
		field := fields[name]
		if absentArray(field) {
			if name == "baseFeePerGas" || name == "gasUsedRatio" {
				candidate[name] = json.RawMessage("null")
			}
			continue
		}
		encoded, err := encodeFeeArray(field, name, name == "gasUsedRatio" || name == "blobGasUsedRatio")
		if err != nil {
			return nil, err
		}
		candidate[name] = encoded
	}
	if reward := fields["reward"]; !absentArray(reward) {
		n, err := reward.ArrayLen()
		if err != nil || n != gasLength {
			return nil, errors.New("reward must have gasUsedRatio length")
		}
		var out bytes.Buffer
		out.WriteByte('[')
		width := -1
		err = reward.Elements(func(i int, row jsonsafe.Value) error {
			n, err := row.ArrayLen()
			if err != nil {
				return fmt.Errorf("reward[%d]: expected an array", i)
			}
			if width < 0 {
				width = n
			} else if n != width {
				return errors.New("reward rows must have equal length")
			}
			encoded, err := encodeFeeArray(row, fmt.Sprintf("reward[%d]", i), false)
			if err != nil {
				return err
			}
			if i > 0 {
				out.WriteByte(',')
			}
			out.Write(encoded)
			return nil
		})
		if err != nil {
			return nil, err
		}
		out.WriteByte(']')
		candidate["reward"] = out.Bytes()
	}
	prepared, err := codec.MarshalNoEscape(candidate)
	if err != nil {
		return nil, err
	}
	model, err := ethapi.NewFeeHistoryResult(prepared)
	if err != nil {
		return nil, fmt.Errorf("standard feeHistory result: %w", err)
	}
	// Preserve the project ratio spelling after the standard schema check.
	_ = fields["gasUsedRatio"].Elements(func(i int, item jsonsafe.Value) error {
		number, _ := codec.CanonicalRatio(item.Raw())
		model.GasUsedRatio[i] = ethapi.Number(number)
		return nil
	})
	if model.BlobGasUsedRatio != nil {
		_ = fields["blobGasUsedRatio"].Elements(func(i int, item jsonsafe.Value) error {
			number, _ := codec.CanonicalRatio(item.Raw())
			(*model.BlobGasUsedRatio)[i] = ethapi.Number(number)
			return nil
		})
	}
	return &model, nil
}

// feeHistoryFields preserves the legacy struct's case-insensitive wire-order
// member selection while borrowing only the six known fields. Unknown payloads
// are validated by Parse, then skipped without decoding or copying them.
func feeHistoryFields(raw json.RawMessage) (map[string]jsonsafe.Value, error) {
	value, err := jsonsafe.Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("malformed response: %w", err)
	}
	fields := make(map[string]jsonsafe.Value, 6)
	err = value.Members(func(name string, field jsonsafe.Value) error {
		for _, known := range []string{"oldestBlock", "baseFeePerGas", "gasUsedRatio", "reward", "baseFeePerBlobGas", "blobGasUsedRatio"} {
			if strings.EqualFold(name, known) {
				if known != "oldestBlock" && field.Kind() != '[' && field.Kind() != 'n' {
					return errors.New("malformed response")
				}
				if known == "reward" && field.Kind() == '[' {
					if err := field.Elements(func(_ int, row jsonsafe.Value) error {
						if row.Kind() != '[' && row.Kind() != 'n' {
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

func absentArray(value jsonsafe.Value) bool { return value.Kind() == 0 || value.Kind() == 'n' }

func optionalArrayLen(value jsonsafe.Value) (int, error) {
	if absentArray(value) {
		return 0, nil
	}
	return value.ArrayLen()
}

func encodeFeeArray(value jsonsafe.Value, name string, ratio bool) (json.RawMessage, error) {
	var out bytes.Buffer
	out.WriteByte('[')
	err := value.Elements(func(i int, item jsonsafe.Value) error {
		var encoded []byte
		if ratio {
			number, err := codec.CanonicalRatio(item.Raw())
			if err != nil {
				return fmt.Errorf("%s[%d]: %w", name, i, err)
			}
			encoded = []byte(number)
		} else {
			quantity, err := codec.CanonicalQuantity(item.Raw())
			if err != nil {
				return fmt.Errorf("%s[%d]: %w", name, i, err)
			}
			encoded, _ = json.Marshal(quantity)
		}
		if i > 0 {
			out.WriteByte(',')
		}
		out.Write(encoded)
		return nil
	})
	if err != nil {
		return nil, err
	}
	out.WriteByte(']')
	return out.Bytes(), nil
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
