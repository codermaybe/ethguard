package log

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"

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
	obj, err := jsonsafe.ObjectFields(value)
	if err != nil {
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
	topics, err := jsonsafe.Parse(obj["topics"])
	if err != nil || topics.Kind() != '[' {
		return fmt.Errorf("topics must be an array")
	}
	if err := topics.Elements(func(i int, topic jsonsafe.Value) error {
		if _, err := codec.ValidateWireFixedHex(topic.Raw(), 64, "hash"); err != nil {
			return fmt.Errorf("topics[%d]: %w", i, err)
		}
		return nil
	}); err != nil {
		return err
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
	rows, err := jsonsafe.Parse(value)
	if err != nil {
		return nil, fmt.Errorf("log JSON: %w", err)
	}
	if rows.Kind() != '[' {
		return nil, fmt.Errorf("logs: expected an array")
	}
	out := make([]ethapi.Log, 0)
	if err := rows.Elements(func(i int, row jsonsafe.Value) error {
		encoded, err := EncodeOneJSONChecked(row.Raw())
		if err != nil {
			return fmt.Errorf("logs[%d]: %w", i, err)
		}
		out = append(out, encoded)
		return nil
	}); err != nil {
		return nil, err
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
		Address, Topics, Data             json.RawMessage
		BlockNumber, TransactionHash      json.RawMessage
		TransactionIndex, BlockHash       json.RawMessage
		LogIndex, Removed, BlockTimestamp json.RawMessage
	}
	object, err := jsonsafe.Parse(value)
	if err != nil || object.Kind() != '{' {
		return ethapi.Log{}, fmt.Errorf("malformed response")
	}
	// Preserve encoding/json's case-insensitive, last-member-wins matching
	// while borrowing only the finite official fields. A malformed topics
	// alias remains an error even when a later alias overwrites its value.
	fields := [...]struct {
		name  string
		value *json.RawMessage
	}{
		{"address", &raw.Address}, {"topics", &raw.Topics}, {"data", &raw.Data},
		{"blockNumber", &raw.BlockNumber}, {"transactionHash", &raw.TransactionHash},
		{"transactionIndex", &raw.TransactionIndex}, {"blockHash", &raw.BlockHash},
		{"logIndex", &raw.LogIndex}, {"removed", &raw.Removed}, {"blockTimestamp", &raw.BlockTimestamp},
	}
	if err := object.Members(func(name string, child jsonsafe.Value) error {
		for _, field := range fields {
			if !strings.EqualFold(name, field.name) {
				continue
			}
			if field.name == "topics" && child.Kind() != '[' && child.Kind() != 'n' {
				return fmt.Errorf("malformed response")
			}
			*field.value = child.Raw()
			break
		}
		return nil
	}); err != nil {
		return ethapi.Log{}, err
	}
	address, err := codec.ValidateWireFixedHex(raw.Address, 40, "address")
	if err != nil {
		return ethapi.Log{}, fmt.Errorf("address: %w", err)
	}
	topics := make([]ethapi.Hash, 0)
	if codec.PresentNonNull(raw.Topics) {
		items, err := jsonsafe.Parse(raw.Topics)
		if err != nil {
			return ethapi.Log{}, fmt.Errorf("malformed response")
		}
		if err := items.Elements(func(i int, topic jsonsafe.Value) error {
			text, err := codec.ValidateWireFixedHex(topic.Raw(), 64, "hash")
			if err != nil {
				return fmt.Errorf("topics[%d]: %w", i, err)
			}
			topics = append(topics, ethapi.Hash(text))
			return nil
		}); err != nil {
			return ethapi.Log{}, err
		}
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
