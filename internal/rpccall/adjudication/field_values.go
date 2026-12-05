package adjudication

import (
	"encoding/json"
	"fmt"
	"math"
	"unicode/utf8"

	"github.com/codermaybe/ethguard/internal/jsonsafe"
)

// fieldValueMinimumBytes bounds a validated leaf's encoding without decoding
// it. A JSON string escape occupies at most six input bytes per decoded byte;
// this division avoids overflow and bounds the wire string to six times the
// remaining value allowance. Invalid UTF-8 replacement can expand decoded text
// to a loose eighteen-times allowance; these are not heap bounds. Exact charges
// still follow decoding.
func fieldValueMinimumBytes(value jsonsafe.Value) uint64 {
	switch value.Kind() {
	case '"':
		return 2 + (uint64(len(value.Raw())-2)+5)/6
	case '{', '[':
		return 2 // only empty containers reach leaf encoding
	default:
		return uint64(len(value.Raw()))
	}
}

// decodeFieldLeaf preserves encoding/json's string replacement behavior and
// the original JSON number spelling. Nonempty containers are walked by the
// caller and never decoded into an intermediate tree.
func decodeFieldLeaf(value jsonsafe.Value) any {
	switch value.Kind() {
	case '"':
		var text string
		if err := json.Unmarshal(value.Raw(), &text); err != nil {
			panic(fmt.Sprintf("rpc: decode validated JSON string: %v", err))
		}
		return text
	case '{':
		return map[string]any{}
	case '[':
		return []any{}
	case 't':
		return true
	case 'f':
		return false
	case 'n':
		return nil
	default:
		return json.Number(string(value.Raw()))
	}
}

// fieldValueBytes matches json.Marshal's encoding of decoded JSON leaves,
// including HTML escaping and invalid UTF-8 replacement, before any encoding.
// Borrowed traversal sends only scalars and empty containers here.
func fieldValueBytes(value any) (uint64, bool) {
	switch value := value.(type) {
	case string:
		n := uint64(2)
		for i := 0; i < len(value); {
			width, size := 1, uint64(1)
			c := value[i]
			switch {
			case c == '"' || c == '\\' || c == '\b' || c == '\f' || c == '\n' || c == '\r' || c == '\t':
				size = 2
			case c < 0x20 || c == '<' || c == '>' || c == '&':
				size = 6
			case c >= utf8.RuneSelf:
				r, w := utf8.DecodeRuneInString(value[i:])
				width, size = w, uint64(w)
				if r == utf8.RuneError && w == 1 || r == '\u2028' || r == '\u2029' {
					size = 6
				}
			}
			if size > math.MaxUint64-n {
				return 0, false
			}
			n += size
			i += width
		}
		return n, true
	case json.Number:
		return uint64(len(value)), true
	case bool:
		if value {
			return 4, true
		}
		return 5, true
	case nil:
		return 4, true
	case map[string]any:
		if len(value) == 0 {
			return 2, true
		}
	case []any:
		if len(value) == 0 {
			return 2, true
		}
	}
	panic("rpc: full field aggregation expected a decoded JSON leaf")
}

func mustMarshal(value any) json.RawMessage {
	raw, err := json.Marshal(value)
	if err != nil {
		panic(fmt.Sprintf("rpc: marshal validated JSON value: %v", err))
	}
	return raw
}
