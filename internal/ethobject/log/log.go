package log

import (
	"bytes"
	"encoding/json"
	"fmt"

	"github.com/codermaybe/ethguard/ethapi"
	"github.com/codermaybe/ethguard/internal/jsonsafe"
	"github.com/codermaybe/ethguard/internal/rpcschema/codec"
)

// Validate checks the required fields and wire shapes of one log object.
func Validate(value json.RawMessage) error {
	if err := jsonsafe.Validate(value); err != nil {
		return fmt.Errorf("log JSON: %w", err)
	}
	return validateJSONChecked(value)
}

func validateJSONChecked(value json.RawMessage) error {
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(value, &obj); err != nil || obj == nil {
		return fmt.Errorf("expected an object")
	}
	return validateFields(obj)
}

func validateFields(obj map[string]json.RawMessage) error {
	for _, field := range []string{"address", "topics", "data", "blockNumber", "transactionHash", "transactionIndex", "blockHash", "logIndex", "removed"} {
		if raw, ok := obj[field]; !ok || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
			return fmt.Errorf("missing %s", field)
		}
	}
	if _, err := codec.ValidateWireFixedHex(obj["address"], 40, "address"); err != nil {
		return fmt.Errorf("address: %w", err)
	}
	var topics []json.RawMessage
	if err := json.Unmarshal(obj["topics"], &topics); err != nil || topics == nil {
		return fmt.Errorf("topics must be an array")
	}
	for i, topic := range topics {
		if _, err := codec.ValidateWireFixedHex(topic, 64, "hash"); err != nil {
			return fmt.Errorf("topics[%d]: %w", i, err)
		}
	}
	if _, err := codec.NormalizeWireData(obj["data"]); err != nil {
		return fmt.Errorf("data: %w", err)
	}
	for _, field := range []string{"blockNumber", "transactionIndex", "logIndex"} {
		if _, err := codec.NormalizeWireQuantity(obj[field]); err != nil {
			return fmt.Errorf("%s: %w", field, err)
		}
	}
	for _, field := range []string{"transactionHash", "blockHash"} {
		if _, err := codec.ValidateWireFixedHex(obj[field], 64, "hash"); err != nil {
			return fmt.Errorf("%s: %w", field, err)
		}
	}
	var removed bool
	if err := json.Unmarshal(obj["removed"], &removed); err != nil {
		return fmt.Errorf("removed must be boolean")
	}
	return nil
}

// Encode checks one eth_getLogs result and returns the canonical JSON of the
// protected fields. The result is an array. Each log keeps only the fields the
// comparison mask retains: address, topics, data, blockNumber, transactionHash,
// transactionIndex, blockHash, logIndex, removed, and blockTimestamp when it
// is present. A field the mask drops does not enter the value. Address and
// hashes are lowercase. Quantities are canonical QUANTITY. data keeps leading
// zeros. removed is a boolean. An empty array is []. JSON is compact, HTML
// escaping is off, and field order is the encoder struct order. Log order is
// unchanged.
//
// Admission is section 4.2 step 1 of return-value-design.md: a field is in the
// protected domain because it is in the comparison key. log.Validate still
// rejects a missing required field. blockTimestamp is omitted when absent and
// is not filled with null.
func Encode(value json.RawMessage) (json.RawMessage, error) {
	logs, err := Decode(value)
	if err != nil {
		return nil, err
	}
	return codec.MarshalNoEscape(logs)
}

// Decode checks raw provider logs and retains their validated standard values.
func Decode(value json.RawMessage) ([]ethapi.Log, error) {
	if err := jsonsafe.Validate(value); err != nil {
		return nil, fmt.Errorf("log JSON: %w", err)
	}
	trimmed := bytes.TrimSpace(value)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil, fmt.Errorf("logs: expected an array")
	}
	var rows []json.RawMessage
	if err := json.Unmarshal(trimmed, &rows); err != nil || rows == nil {
		return nil, fmt.Errorf("logs: expected an array")
	}
	out := make([]ethapi.Log, len(rows))
	for i, row := range rows {
		encoded, err := EncodeOneJSONChecked(row)
		if err != nil {
			return nil, fmt.Errorf("logs[%d]: %w", i, err)
		}
		out[i] = encoded
	}
	return out, nil
}

// EncodeOne checks and canonicalizes one log object. It is the shared per-log
// encoder for eth_getLogs and for the log embedded in a transaction receipt:
// requiredness and wire shapes come from Validate, so both callers accept and
// reject the same payloads with the same messages. The returned canonical
// field order is the generated Log struct order.
func EncodeOne(value json.RawMessage) (ethapi.Log, error) {
	if err := jsonsafe.Validate(value); err != nil {
		return ethapi.Log{}, fmt.Errorf("log JSON: %w", err)
	}
	return EncodeOneJSONChecked(value)
}

// EncodeOneJSONChecked is the per-log entry for a checked enclosing response.
// The caller must have passed these same, unmodified bytes (or their enclosing
// JSON value) through jsonsafe.Validate. RawMessage extraction preserves that
// proof; re-encoding does not. Required exact keys are still checked before
// the separate alias-aware encoding pass, including its timestamp checks.
func EncodeOneJSONChecked(value json.RawMessage) (ethapi.Log, error) {
	if err := validateJSONChecked(value); err != nil {
		return ethapi.Log{}, err
	}
	return encodeAdmittedJSONChecked(value)
}

// encodeAdmittedJSONChecked requires exact-key admission and JSON safety for
// these unchanged bytes. It preserves the separate, ordered alias matching
// and optional timestamp checks without repeating admission.
func encodeAdmittedJSONChecked(value json.RawMessage) (ethapi.Log, error) {
	var raw struct {
		Address          json.RawMessage   `json:"address"`
		Topics           []json.RawMessage `json:"topics"`
		Data             json.RawMessage   `json:"data"`
		BlockNumber      json.RawMessage   `json:"blockNumber"`
		TransactionHash  json.RawMessage   `json:"transactionHash"`
		TransactionIndex json.RawMessage   `json:"transactionIndex"`
		BlockHash        json.RawMessage   `json:"blockHash"`
		LogIndex         json.RawMessage   `json:"logIndex"`
		Removed          json.RawMessage   `json:"removed"`
		BlockTimestamp   json.RawMessage   `json:"blockTimestamp"`
	}
	if err := json.Unmarshal(value, &raw); err != nil {
		return ethapi.Log{}, fmt.Errorf("malformed response")
	}
	address, err := codec.ValidateWireFixedHex(raw.Address, 40, "address")
	if err != nil {
		return ethapi.Log{}, fmt.Errorf("address: %w", err)
	}
	topics := make([]ethapi.Hash, len(raw.Topics))
	for i, topic := range raw.Topics {
		text, err := codec.ValidateWireFixedHex(topic, 64, "hash")
		if err != nil {
			return ethapi.Log{}, fmt.Errorf("topics[%d]: %w", i, err)
		}
		topics[i] = ethapi.Hash(text)
	}
	data, err := codec.NormalizeWireData(raw.Data)
	if err != nil {
		return ethapi.Log{}, fmt.Errorf("data: %w", err)
	}
	blockNumber, err := codec.CanonicalQuantity(raw.BlockNumber)
	if err != nil {
		return ethapi.Log{}, fmt.Errorf("blockNumber: %w", err)
	}
	transactionHash, err := codec.ValidateWireFixedHex(raw.TransactionHash, 64, "hash")
	if err != nil {
		return ethapi.Log{}, fmt.Errorf("transactionHash: %w", err)
	}
	transactionIndex, err := codec.CanonicalQuantity(raw.TransactionIndex)
	if err != nil {
		return ethapi.Log{}, fmt.Errorf("transactionIndex: %w", err)
	}
	blockHash, err := codec.ValidateWireFixedHex(raw.BlockHash, 64, "hash")
	if err != nil {
		return ethapi.Log{}, fmt.Errorf("blockHash: %w", err)
	}
	logIndex, err := codec.CanonicalQuantity(raw.LogIndex)
	if err != nil {
		return ethapi.Log{}, fmt.Errorf("logIndex: %w", err)
	}
	var removed bool
	if err := json.Unmarshal(raw.Removed, &removed); err != nil {
		return ethapi.Log{}, fmt.Errorf("removed must be boolean")
	}
	var timestamp *ethapi.Quantity
	if codec.PresentNonNull(raw.BlockTimestamp) {
		text, err := codec.CanonicalQuantity(raw.BlockTimestamp)
		if err != nil {
			return ethapi.Log{}, fmt.Errorf("blockTimestamp: %w", err)
		}
		quantity := ethapi.Quantity(text)
		timestamp = &quantity
	}
	// Prepare the finite compatibility result for the strict standard owner.
	// A struct avoids the map's interface values and key sorting, but leaves
	// generated presence, nullability and scalar constraints authoritative.
	candidate := struct {
		Address          string           `json:"address"`
		Topics           []ethapi.Hash    `json:"topics"`
		Data             string           `json:"data"`
		BlockNumber      string           `json:"blockNumber"`
		TransactionHash  string           `json:"transactionHash"`
		TransactionIndex string           `json:"transactionIndex"`
		BlockHash        string           `json:"blockHash"`
		LogIndex         string           `json:"logIndex"`
		Removed          bool             `json:"removed"`
		BlockTimestamp   *ethapi.Quantity `json:"blockTimestamp,omitempty"`
	}{
		Address: address, Topics: topics, Data: data,
		BlockNumber: blockNumber, TransactionHash: transactionHash,
		TransactionIndex: transactionIndex, BlockHash: blockHash,
		LogIndex: logIndex, Removed: removed, BlockTimestamp: timestamp,
	}
	prepared, err := codec.MarshalNoEscape(candidate)
	if err != nil {
		return ethapi.Log{}, err
	}
	out, err := ethapi.NewLog(prepared)
	if err != nil {
		return ethapi.Log{}, fmt.Errorf("log standard result: %w", err)
	}
	return out, nil
}
