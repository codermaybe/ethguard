package rpc

import (
	"encoding/json"
	"fmt"
	"strconv"

	"github.com/codermaybe/ethguard/internal/jsonsafe"
)

// CanonicalJSON returns a generic JSON comparison key with sorted object
// members and encoding/json's float64 number, string replacement and escaping
// semantics. It is not a method-specific business value validator.
func CanonicalJSON(value json.RawMessage) (string, error) {
	canonical, err := EncodeCanonicalJSON(value)
	return string(canonical), err
}

// EncodeCanonicalJSON owns its returned bytes. It validates the complete input
// before canonical encoding; arrays are visited directly, and objects retain
// only a sorted index of borrowed members instead of a decoded object tree.
func EncodeCanonicalJSON(value json.RawMessage) (json.RawMessage, error) {
	view, err := jsonsafe.Parse(value)
	if err != nil {
		return nil, err
	}
	return jsonsafe.EncodeCanonicalJSON(view)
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
