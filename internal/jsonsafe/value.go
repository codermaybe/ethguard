package jsonsafe

import (
	"bytes"
	"encoding/json"
	"fmt"
	"unicode/utf8"
)

// Value is a read-only view of one validated JSON value. It borrows its input;
// callers must keep that input immutable and copy any bytes they retain beyond
// the operation. Child views do not allocate a decoded object or array tree.
// The zero Value is invalid.
type Value struct{ raw []byte }

// Parse validates the whole input, including duplicate keys and resource
// limits, before returning a borrowed view. Traversal cannot turn an invalid
// suffix into a partially accepted response.
func Parse(raw []byte) (Value, error) {
	if err := Validate(raw); err != nil {
		return Value{}, err
	}
	return valueView(bytes.TrimSpace(raw)), nil
}

func valueView(raw []byte) Value { return Value{raw: raw[:len(raw):len(raw)]} }

// Kind returns the first JSON byte, or zero for an invalid view. Numbers start
// with '-' or a decimal digit; objects, arrays and strings start with '{', '['
// and '"'. This is syntax, not a method-specific interpretation.
func (v Value) Kind() byte {
	if len(v.raw) == 0 {
		return 0
	}
	return v.raw[0]
}

// Raw returns the borrowed JSON spelling with capacity limited to its length.
// It must not be mutated. Retaining a child also retains the original input.
func (v Value) Raw() []byte { return v.raw }

// ObjectFields returns a shallow index of borrowed member spellings. Unlike
// unmarshaling into map[string]json.RawMessage, this does not copy each payload.
// Parse bounds the key count before the index is allocated. The index may be
// changed by its owner; its byte values retain Raw's immutable borrowing rule.
func ObjectFields(raw []byte) (map[string]json.RawMessage, error) {
	value, err := Parse(raw)
	if err != nil {
		return nil, err
	}
	fields := make(map[string]json.RawMessage)
	err = value.Members(func(name string, child Value) error {
		fields[name] = child.Raw()
		return nil
	})
	if err != nil {
		return nil, err
	}
	return fields, nil
}

// ArrayLen counts elements without retaining them. A typed decoder can then
// allocate its final result once, without a second []RawMessage representation.
func (v Value) ArrayLen() (int, error) {
	n := 0
	err := v.Elements(func(_ int, _ Value) error { n++; return nil })
	return n, err
}

// Members visits object members in wire order. Names have encoding/json's
// decoded string semantics, including replacement of invalid UTF-8. Returning
// an error stops traversal immediately; no remaining values are materialized.
func (v Value) Members(visit func(name string, value Value) error) error {
	if v.Kind() != '{' {
		return fmt.Errorf("jsonsafe: object view required")
	}
	for i := skipSpace(v.raw, 1); v.raw[i] != '}'; {
		end := stringEnd(v.raw, i)
		name := decodedName(v.raw[i:end])
		i = skipSpace(v.raw, end) + 1 // colon
		i = skipSpace(v.raw, i)
		end = valueEnd(v.raw, i)
		if err := visit(name, valueView(v.raw[i:end])); err != nil {
			return err
		}
		i = skipSpace(v.raw, end)
		if v.raw[i] == ',' {
			i = skipSpace(v.raw, i+1)
		}
	}
	return nil
}

// Elements visits array elements without allocating an element slice.
func (v Value) Elements(visit func(index int, value Value) error) error {
	if v.Kind() != '[' {
		return fmt.Errorf("jsonsafe: array view required")
	}
	index := 0
	for i := skipSpace(v.raw, 1); v.raw[i] != ']'; index++ {
		end := valueEnd(v.raw, i)
		if err := visit(index, valueView(v.raw[i:end])); err != nil {
			return err
		}
		i = skipSpace(v.raw, end)
		if v.raw[i] == ',' {
			i = skipSpace(v.raw, i+1)
		}
	}
	return nil
}

// The span helpers below only consume syntax already accepted by json.Valid.
// They locate borrowed values; they are not an alternative JSON validator.
func skipSpace(raw []byte, i int) int {
	for i < len(raw) {
		switch raw[i] {
		case ' ', '\t', '\r', '\n':
			i++
		default:
			return i
		}
	}
	return i
}

func stringEnd(raw []byte, i int) int {
	// Syntax is already checked, so a closing quote exists. Skip long string
	// contents with byte search on each borrowed traversal.
	i += 1 + bytes.IndexByte(raw[i+1:], '"')
	if raw[i-1] != '\\' {
		return i + 1
	}
	return escapedStringEnd(raw, i)
}

// escapedStringEnd handles a candidate quote immediately after a backslash.
func escapedStringEnd(raw []byte, i int) int {
	escaped := false
	for j := i - 1; raw[j] == '\\'; j -= 2 {
		if raw[j-1] != '\\' {
			escaped = true
			break
		}
	}
	if !escaped {
		return i + 1
	}
	// Escape-dense strings retain the linear scalar path rather than paying
	// for a separate byte search at every escaped quote.
	for i++; ; i++ {
		switch raw[i] {
		case '\\':
			i++
		case '"':
			return i + 1
		}
	}
}

func valueEnd(raw []byte, i int) int {
	switch raw[i] {
	case '"':
		return stringEnd(raw, i)
	case '{', '[':
		depth := 1
		for i++; ; i++ {
			switch raw[i] {
			case '"':
				i = stringEnd(raw, i) - 1
			case '{', '[':
				depth++
			case '}', ']':
				depth--
				if depth == 0 {
					return i + 1
				}
			}
		}
	default:
		for i < len(raw) {
			switch raw[i] {
			case ' ', '\t', '\r', '\n', ',', '}', ']':
				return i
			default:
				i++
			}
		}
		return i
	}
}

func decodedName(raw []byte) string {
	text := raw[1 : len(raw)-1]
	if bytes.IndexByte(text, '\\') < 0 && utf8.Valid(text) {
		return string(text)
	}
	var name string
	_ = json.Unmarshal(raw, &name) // syntax was validated before traversal
	return name
}

// validateValueLimits visits only object keys and container boundaries. Scalar
// contents never become Go strings, numbers, interface values or array slots.
func validateValueLimits(v Value, depth int, remaining *int) error {
	if *remaining == 0 {
		return ErrTooManyValues
	}
	*remaining--
	switch v.Kind() {
	case '{':
		if depth >= MaxNestingDepth {
			return ErrTooDeep
		}
		seen := make(map[string]struct{})
		return v.Members(func(name string, child Value) error {
			if _, exists := seen[name]; exists {
				return fmt.Errorf("%w: %q", ErrDuplicateKey, name)
			}
			seen[name] = struct{}{}
			if len(seen) > MaxObjectKeys {
				return ErrTooManyKeys
			}
			return validateValueLimits(child, depth+1, remaining)
		})
	case '[':
		if depth >= MaxNestingDepth {
			return ErrTooDeep
		}
		return v.Elements(func(_ int, child Value) error {
			return validateValueLimits(child, depth+1, remaining)
		})
	default:
		return nil
	}
}
