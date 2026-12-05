package codec

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"strings"
)

// DecodeJSONString preserves json.Unmarshal's string semantics. A complete,
// unescaped ASCII string takes a copying fast path; all other input keeps the
// standard decoder's validation, Unicode replacement and error details.
func DecodeJSONString(raw json.RawMessage) (string, error) {
	plain := len(raw) >= 2 && raw[0] == '"' && raw[len(raw)-1] == '"'
	if plain {
		for _, c := range raw[1 : len(raw)-1] {
			if c < 0x20 || c >= 0x7f || c == '"' || c == '\\' {
				plain = false
				break
			}
		}
	}
	if plain {
		// This conversion owns its bytes; callers may reuse or modify raw.
		return string(raw[1 : len(raw)-1]), nil
	}
	var text string
	err := json.Unmarshal(raw, &text)
	return text, err
}

// MarshalNoEscape encodes one canonical object: compact JSON, HTML escaping
// off, and the trailing newline dropped. Every object encoder's marshal step
// is this function.
func MarshalNoEscape(value any) (json.RawMessage, error) {
	if text, ok := value.(string); ok && len(text) <= 128 {
		// Generated scalar marshalers arrive here as strings. Short plain
		// ASCII needs only quotes. Bound the probe so a long string needing
		// escaping near its end is not scanned twice. The standard encoder
		// remains authoritative for long strings, escaping and invalid UTF-8.
		plain := true
		for i := 0; i < len(text); i++ {
			c := text[i]
			if c < 0x20 || c >= 0x80 || c == '"' || c == '\\' {
				plain = false
				break
			}
		}
		if plain {
			out := make([]byte, len(text)+2)
			out[0], out[len(out)-1] = '"', '"'
			copy(out[1:], text)
			return out, nil
		}
	}
	var buf bytes.Buffer
	encoder := json.NewEncoder(&buf)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(value); err != nil {
		return nil, err
	}
	return bytes.TrimRight(buf.Bytes(), "\n"), nil
}

// IsJSONNull reports whether value is the protocol's null absence. Only JSON
// whitespace may surround the token; other whitespace is malformed JSON.
func IsJSONNull(value json.RawMessage) bool {
	return bytes.Equal(bytes.Trim(value, " \t\r\n"), []byte("null"))
}

// PresentNonNull reports whether value carries a non-null JSON value. Absent
// (empty or blank) and null both count as absent, so it is the negation of
// IsJSONNull over present values.
func PresentNonNull(value json.RawMessage) bool {
	trimmed := strings.TrimSpace(string(value))
	return len(trimmed) > 0 && trimmed != "null"
}

// JSONValuesEqual compares JSON values structurally. Object ordering is
// irrelevant and numbers compare exactly, including equivalent exponents.
// It is a value primitive for generated constraints, not a schema evaluator.
func JSONValuesEqual(left, right json.RawMessage) (bool, error) {
	decode := func(raw json.RawMessage) (any, error) {
		decoder := json.NewDecoder(bytes.NewReader(raw))
		decoder.UseNumber()
		var value any
		if err := decoder.Decode(&value); err != nil {
			return nil, err
		}
		if err := decoder.Decode(new(any)); err != io.EOF {
			return nil, fmt.Errorf("trailing JSON value")
		}
		return value, nil
	}
	a, err := decode(left)
	if err != nil {
		return false, err
	}
	b, err := decode(right)
	if err != nil {
		return false, err
	}
	return equalJSONValue(a, b), nil
}

func equalJSONValue(left, right any) bool {
	switch left := left.(type) {
	case nil:
		return right == nil
	case string:
		value, ok := right.(string)
		return ok && left == value
	case bool:
		value, ok := right.(bool)
		return ok && left == value
	case json.Number:
		value, ok := right.(json.Number)
		return ok && CompareNumbers(left, value) == 0
	case []any:
		values, ok := right.([]any)
		if !ok || len(left) != len(values) {
			return false
		}
		for i, value := range left {
			if !equalJSONValue(value, values[i]) {
				return false
			}
		}
		return true
	case map[string]any:
		values, ok := right.(map[string]any)
		if !ok || len(left) != len(values) {
			return false
		}
		for key, value := range left {
			other, exists := values[key]
			if !exists || !equalJSONValue(value, other) {
				return false
			}
		}
		return true
	}
	return false
}

func decodedScalarString(raw json.RawMessage, kind string) (string, error) {
	value, err := DecodeJSONString(raw)
	if err != nil {
		if kind != "" {
			kind += ": "
		}
		return "", fmt.Errorf("%sexpected string: %w", kind, err)
	}
	return value, nil
}
