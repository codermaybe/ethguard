package jsonsafe

import (
	"bytes"
	"cmp"
	"encoding/json"
	"io"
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
func writeCanonicalJSON(out io.Writer, value Value) error {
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
		if err := value.Elements(func(index int, child Value) error {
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
