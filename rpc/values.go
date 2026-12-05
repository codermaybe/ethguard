package rpc

import (
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"io"
	"reflect"
	"slices"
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
	var out bytes.Buffer
	if err := writeCanonicalJSON(&out, view); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

type canonicalMember struct {
	name  string
	value jsonsafe.Value
}

// writeCanonicalJSON consumes only validated borrowed views. Each scalar is
// decoded and encoded with standard-library scalar semantics, preserving JSON
// comparison semantics without retaining a whole decoded response. Object
// scalar failures follow sorted member order, and report the scalar's offset.
func writeCanonicalJSON(out io.Writer, value jsonsafe.Value) error {
	switch value.Kind() {
	case '{':
		var members []canonicalMember
		if err := value.Members(func(name string, child jsonsafe.Value) error {
			members = append(members, canonicalMember{name: name, value: child})
			return nil
		}); err != nil {
			return err
		}
		slices.SortFunc(members, func(a, b canonicalMember) int {
			return cmp.Compare(a.name, b.name)
		})
		if _, err := io.WriteString(out, "{"); err != nil {
			return err
		}
		for i, member := range members {
			if i > 0 {
				if _, err := io.WriteString(out, ","); err != nil {
					return err
				}
			}
			name, err := json.Marshal(member.name)
			if err != nil {
				return err
			}
			if _, err := out.Write(name); err != nil {
				return err
			}
			if _, err := io.WriteString(out, ":"); err != nil {
				return err
			}
			if err := writeCanonicalJSON(out, member.value); err != nil {
				return err
			}
		}
		_, err := io.WriteString(out, "}")
		return err
	case '[':
		if _, err := io.WriteString(out, "["); err != nil {
			return err
		}
		if err := value.Elements(func(index int, child jsonsafe.Value) error {
			if index > 0 {
				if _, err := io.WriteString(out, ","); err != nil {
					return err
				}
			}
			return writeCanonicalJSON(out, child)
		}); err != nil {
			return err
		}
		_, err := io.WriteString(out, "]")
		return err
	case 'n', 't', 'f':
		_, err := out.Write(value.Raw())
		return err
	default:
		var decoded any
		if value.Kind() == '"' {
			if err := json.Unmarshal(value.Raw(), &decoded); err != nil {
				return err
			}
		} else {
			// Syntax is already checked. encoding/json uses ParseFloat for
			// numbers decoded into any; avoid a new decoder state per element.
			number, err := strconv.ParseFloat(string(value.Raw()), 64)
			if err != nil {
				return &json.UnmarshalTypeError{Value: "number " + string(value.Raw()), Type: reflect.TypeFor[float64](), Offset: int64(len(value.Raw()) + 1)}
			}
			decoded = number
		}
		encoded, err := json.Marshal(decoded)
		if err != nil {
			return err
		}
		_, err = out.Write(encoded)
		return err
	}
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
