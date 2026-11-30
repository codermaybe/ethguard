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

	"github.com/codermaybe/ethguard/ethapi"
	"github.com/codermaybe/ethguard/internal/ethcodec"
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
	trimmed := bytes.TrimSpace(value)
	if len(trimmed) == 0 || trimmed[0] != '{' || bytes.Equal(trimmed, []byte("null")) {
		return nil, errors.New("expected an object")
	}
	var raw struct {
		Oldest       json.RawMessage     `json:"oldestBlock"`
		Base         []json.RawMessage   `json:"baseFeePerGas"`
		Gas          []json.RawMessage   `json:"gasUsedRatio"`
		Reward       [][]json.RawMessage `json:"reward"`
		BaseBlob     []json.RawMessage   `json:"baseFeePerBlobGas"`
		BlobGasRatio []json.RawMessage   `json:"blobGasUsedRatio"`
	}
	if err := json.Unmarshal(value, &raw); err != nil || len(raw.Oldest) == 0 {
		return nil, errors.New("malformed response")
	}
	_, err := ethcodec.CanonicalQuantity(raw.Oldest)
	if err != nil {
		return nil, fmt.Errorf("oldestBlock: %w", err)
	}
	if len(raw.Base) != len(raw.Gas)+1 {
		return nil, errors.New("baseFeePerGas must have gasUsedRatio length plus one")
	}
	if raw.BaseBlob != nil && len(raw.BaseBlob) != len(raw.Gas)+1 {
		return nil, errors.New("baseFeePerBlobGas must have gasUsedRatio length plus one")
	}
	if raw.BlobGasRatio != nil && len(raw.BlobGasRatio) != len(raw.Gas) {
		return nil, errors.New("blobGasUsedRatio must have gasUsedRatio length")
	}
	for i, item := range raw.Base {
		if _, err = ethcodec.CanonicalQuantity(item); err != nil {
			return nil, fmt.Errorf("baseFeePerGas[%d]: %w", i, err)
		}
	}
	for i, item := range raw.BaseBlob {
		if _, err = ethcodec.CanonicalQuantity(item); err != nil {
			return nil, fmt.Errorf("baseFeePerBlobGas[%d]: %w", i, err)
		}
	}
	for i, item := range raw.Gas {
		number, err := ethcodec.CanonicalRatio(item)
		if err != nil {
			return nil, fmt.Errorf("gasUsedRatio[%d]: %w", i, err)
		}
		raw.Gas[i] = json.RawMessage(number)
	}
	for i, item := range raw.BlobGasRatio {
		number, err := ethcodec.CanonicalRatio(item)
		if err != nil {
			return nil, fmt.Errorf("blobGasUsedRatio[%d]: %w", i, err)
		}
		raw.BlobGasRatio[i] = json.RawMessage(number)
	}
	if raw.Reward != nil {
		if len(raw.Reward) != len(raw.Gas) {
			return nil, errors.New("reward must have gasUsedRatio length")
		}
		width := -1
		for i, row := range raw.Reward {
			if width < 0 {
				width = len(row)
			} else if len(row) != width {
				return nil, errors.New("reward rows must have equal length")
			}
			for j, item := range row {
				if _, err = ethcodec.CanonicalQuantity(item); err != nil {
					return nil, fmt.Errorf("reward[%d][%d]: %w", i, j, err)
				}
			}
		}
	}
	// Compatibility is limited to legacy struct member spelling, unknown
	// result-member projection, hex case, and optional null-as-absence. Missing
	// or null required arrays remain invalid; never synthesize empty arrays.
	candidate := map[string]any{"oldestBlock": ethcodec.FoldHexSpelling(raw.Oldest), "baseFeePerGas": foldQuantityRows(raw.Base), "gasUsedRatio": raw.Gas}
	if raw.Reward != nil {
		rows := make([][]json.RawMessage, len(raw.Reward))
		for i, row := range raw.Reward {
			rows[i] = foldQuantityRows(row)
		}
		candidate["reward"] = rows
	}
	if raw.BaseBlob != nil {
		candidate["baseFeePerBlobGas"] = foldQuantityRows(raw.BaseBlob)
	}
	if raw.BlobGasRatio != nil {
		candidate["blobGasUsedRatio"] = raw.BlobGasRatio
	}
	prepared, err := ethcodec.MarshalNoEscape(candidate)
	if err != nil {
		return nil, err
	}
	model, err := ethapi.NewFeeHistoryResult(prepared)
	if err != nil {
		return nil, fmt.Errorf("standard feeHistory result: %w", err)
	}
	// The standard number owner may choose exponent notation. The narrower
	// project gate above fixes fee-history ratios to their historical spelling.
	for i, number := range raw.Gas {
		model.GasUsedRatio[i] = ethapi.Number(number)
	}
	if model.BlobGasUsedRatio != nil {
		for i, number := range raw.BlobGasRatio {
			(*model.BlobGasUsedRatio)[i] = ethapi.Number(number)
		}
	}
	return &model, nil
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
	decimal, _ := ethcodec.QuantityDecimal(string(value))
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

func foldQuantityRows(values []json.RawMessage) []json.RawMessage {
	if values == nil {
		return nil
	}
	out := make([]json.RawMessage, len(values))
	for i, value := range values {
		out[i] = ethcodec.FoldHexSpelling(value)
	}
	return out
}
