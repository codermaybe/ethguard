package rpcwire

import (
	"bytes"
	"encoding/json"
)

// errorMembers keeps only the three exact-key fields the protocol consumes.
// Spans borrow raw only during interpretation; Error takes ownership of its
// retained data. Unknown keys and values never enter a decoded map or tree.
type errorMembers struct {
	code, message, data json.RawMessage
}

func decodeErrorMembers(raw json.RawMessage) (errorMembers, error) {
	var fields errorMembers
	// Validate the complete value first, as Unmarshal into the old map did.
	// A syntax error in an ignored member or trailing input must precede code
	// and message validation. Valid avoids Unmarshal's second traversal to
	// reach a custom target; only invalid input needs its original error.
	if !json.Valid(raw) {
		var ignored ignoredErrorJSON
		return fields, json.Unmarshal(raw, &ignored)
	}
	raw = bytes.TrimSpace(raw)
	if raw[0] != '{' {
		// Preserve null-as-empty and the old non-object type errors. No map
		// members are allocated on this path because raw is not an object.
		var object map[string]json.RawMessage
		return fields, json.Unmarshal(raw, &object)
	}
	// Only locate spans after encoding/json has validated the grammar. In
	// particular, no Decoder buffer duplicates a large ignored value. The
	// delimiters below are guaranteed by the completed syntax check.
	for keyStart := errorSpaceEnd(raw, 1); raw[keyStart] != '}'; {
		keyEnd := errorStringEnd(raw, keyStart)
		valueStart := errorSpaceEnd(raw, errorSpaceEnd(raw, keyEnd)+1) // colon
		valueEnd := errorValueEnd(raw, valueStart)
		value := raw[valueStart:valueEnd:valueEnd]
		switch errorMemberName(raw[keyStart:keyEnd]) {
		case "code":
			fields.code = value
		case "message":
			fields.message = value
		case "data":
			fields.data = value
		}
		next := errorSpaceEnd(raw, valueEnd)
		if raw[next] == '}' {
			break
		}
		keyStart = errorSpaceEnd(raw, next+1) // comma
	}
	return fields, nil
}

// The longest recognized key is the seven ASCII characters in "message".
// Even spelling each character as \uXXXX needs at most 6*7+2 wire bytes. A
// longer key cannot match, so unknown key size cannot grow decode workspace.
const maxErrorKeyBytes = 6*len("message") + 2

func errorMemberName(raw []byte) string {
	switch {
	case bytes.Equal(raw, []byte(`"code"`)):
		return "code"
	case bytes.Equal(raw, []byte(`"message"`)):
		return "message"
	case bytes.Equal(raw, []byte(`"data"`)):
		return "data"
	case len(raw) > maxErrorKeyBytes || bytes.IndexByte(raw, '\\') < 0:
		return ""
	}
	var name string
	_ = json.Unmarshal(raw, &name) // bounded, already validated JSON string
	return name
}

// These span helpers accept only the complete, validated JSON above. They do
// not implement a second JSON grammar: strings skip escapes, and nesting only
// locates the end of an already valid object or array.
func errorStringEnd(raw []byte, start int) int {
	for i := start + 1; i < len(raw); i++ {
		switch raw[i] {
		case '\\':
			i++
		case '"':
			return i + 1
		}
	}
	return len(raw)
}

func errorValueEnd(raw []byte, start int) int {
	depth := 0
	for i := start; i < len(raw); {
		switch raw[i] {
		case '"':
			i = errorStringEnd(raw, i)
		case '{', '[':
			depth++
			i++
		case '}', ']':
			if depth == 0 {
				return i
			}
			depth--
			i++
			if depth == 0 {
				return i
			}
		case ',', ' ', '\t', '\r', '\n':
			if depth == 0 {
				return i
			}
			i++
		default:
			i++
		}
	}
	return len(raw)
}

func errorSpaceEnd(raw []byte, start int) int {
	for start < len(raw) {
		switch raw[start] {
		case ' ', '\t', '\r', '\n':
			start++
		default:
			return start
		}
	}
	return start
}

// Unmarshal validates the complete JSON before invoking this target. No
// unknown value needs a decoded representation to participate in that check.
type ignoredErrorJSON struct{}

func (*ignoredErrorJSON) UnmarshalJSON([]byte) error {
	return nil
}
