package rpc

import (
	"encoding/json"
	"fmt"
	"strconv"

	"github.com/codermaybe/ethguard/internal/jsonsafe"
)

// CanonicalJSON reduces any JSON value to a comparable canonical form by
// decoding and re-encoding it, erasing key order and formatting differences.
func CanonicalJSON(value json.RawMessage) (string, error) {
	canonical, err := EncodeCanonicalJSON(value)
	return string(canonical), err
}

// EncodeCanonicalJSON adapts the generic canonical JSON normalizer to the
// encoder seam used by selected local results.
func EncodeCanonicalJSON(value json.RawMessage) (json.RawMessage, error) {
	var decoded any
	if err := jsonsafe.Decode(value, &decoded); err != nil {
		return nil, err
	}
	return json.Marshal(decoded)
}

// ParseHexQuantity parses one 0x-prefixed hexadecimal quantity string into uint64.
// The prefix is mandatory: a bare decimal string is malformed. Digits are
// case-insensitive, signs and whitespace are rejected, and values beyond uint64
// range are rejected rather than truncated.
func ParseHexQuantity(value string) (uint64, error) {
	if len(value) < 3 || (value[:2] != "0x" && value[:2] != "0X") {
		return 0, fmt.Errorf("hex quantity: invalid quantity %q", value)
	}
	parsed, err := strconv.ParseUint(value[2:], 16, 64)
	if err != nil {
		return 0, fmt.Errorf("hex quantity: invalid quantity %q", value)
	}
	return parsed, nil
}

func cloneRaw(raw json.RawMessage) json.RawMessage {
	if raw == nil {
		return nil
	}
	return append(json.RawMessage(nil), raw...)
}
