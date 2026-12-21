package jsonsafe

import (
	"bytes"
	"cmp"
	"encoding/json"
	"reflect"
	"slices"
	"strconv"
)

// EncodeCanonicalJSON returns owned generic comparison bytes from a checked
// view, preserving encoding/json's float64 and string replacement semantics.
func EncodeCanonicalJSON(value Value) (json.RawMessage, error) {
	var out bytes.Buffer
	if err := writeCanonicalJSON(&out, value); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

type canonicalMember struct {
	name  string
	value Value
}

// writeCanonicalJSON consumes only validated borrowed views. Each scalar is
// decoded and encoded with standard-library scalar semantics, preserving JSON
// comparison semantics without retaining a whole decoded response. Object
// scalar failures follow sorted member order, and report the scalar's offset.
func writeCanonicalJSON(out *bytes.Buffer, value Value) error {
	switch value.Kind() {
	case '{':
		var members []canonicalMember
		if err := value.Members(func(name string, child Value) error {
			members = append(members, canonicalMember{name: name, value: child})
			return nil
		}); err != nil {
			return err
		}
		slices.SortFunc(members, func(a, b canonicalMember) int {
			return cmp.Compare(a.name, b.name)
		})
		out.WriteByte('{')
		for i, member := range members {
			if i > 0 {
				out.WriteByte(',')
			}
			name, err := json.Marshal(member.name)
			if err != nil {
				return err
			}
			out.Write(name)
			out.WriteByte(':')
			if err := writeCanonicalJSON(out, member.value); err != nil {
				return err
			}
		}
		out.WriteByte('}')
	case '[':
		out.WriteByte('[')
		if err := value.Elements(func(index int, child Value) error {
			if index > 0 {
				out.WriteByte(',')
			}
			return writeCanonicalJSON(out, child)
		}); err != nil {
			return err
		}
		out.WriteByte(']')
	case 'n', 't', 'f':
		out.Write(value.Raw())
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
		out.Write(encoded)
	}
	return nil
}
