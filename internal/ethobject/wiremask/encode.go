package wiremask

import (
	"encoding/json"
	"sort"
	"strings"

	"github.com/codermaybe/ethguard/internal/jsonsafe"
	"github.com/codermaybe/ethguard/internal/rpcschema/codec"
)

// encodePruned writes the same value as Prune followed by CanonicalizeHex and
// json.Marshal. The input has already passed jsonsafe validation; shallow
// member indexes borrow its bytes until the final comparison key is complete.
func encodePruned(value jsonsafe.Value, mask *MaskNode) (string, error) {
	var out strings.Builder
	if err := writePruned(&out, value, mask); err != nil {
		return "", err
	}
	return out.String(), nil
}

type maskedMember struct {
	name  string
	value jsonsafe.Value
	mask  *MaskNode
}

func writePruned(out *strings.Builder, value jsonsafe.Value, mask *MaskNode) error {
	if mask == nil {
		out.WriteString("null")
		return nil
	}
	switch value.Kind() {
	case '{':
		if !mask.Wildcard && mask.Properties == nil {
			out.WriteString("null")
			return nil
		}
		// Only retained members need a sorting index. A vendor field can contain
		// a large nested payload; dropping it never decodes or copies that payload.
		var members []maskedMember
		err := value.Members(func(name string, child jsonsafe.Value) error {
			childMask := mask
			if !mask.Wildcard {
				childMask = mask.Properties[name]
			}
			if childMask != nil {
				members = append(members, maskedMember{name, child, childMask})
			}
			return nil
		})
		if err != nil {
			return err
		}
		sort.Slice(members, func(i, j int) bool { return members[i].name < members[j].name })
		out.WriteByte('{')
		for i, member := range members {
			if i != 0 {
				out.WriteByte(',')
			}
			name, err := json.Marshal(member.name)
			if err != nil {
				return err
			}
			out.Write(name)
			out.WriteByte(':')
			if err := writePruned(out, member.value, member.mask); err != nil {
				return err
			}
		}
		out.WriteByte('}')
		return nil
	case '[':
		childMask := mask.Items
		if mask.Wildcard || childMask == nil {
			childMask = &MaskNode{Wildcard: true}
		}
		out.WriteByte('[')
		err := value.Elements(func(index int, child jsonsafe.Value) error {
			if index != 0 {
				out.WriteByte(',')
			}
			return writePruned(out, child, childMask)
		})
		if err != nil {
			return err
		}
		out.WriteByte(']')
		return nil
	case '"':
		return writeCanonicalString(out, value.Raw())
	default:
		// UseNumber preserved the original number token in the tree implementation.
		// Booleans and null have one spelling; none require decoded scalar storage.
		out.Write(value.Raw())
		return nil
	}
}

// Plain ASCII needs no JSON decode/re-encode. Preserve the historical case
// fold of every 0x-prefixed string, including invalid hex; admission owns value
// validity. Escapes, Unicode and HTML-sensitive characters use encoding/json
// so replacement characters and escaped spellings stay exactly compatible.
func writeCanonicalString(out *strings.Builder, raw []byte) error {
	plain := true
	for _, c := range raw[1 : len(raw)-1] {
		if c < 0x20 || c >= 0x80 || c == '\\' || c == '<' || c == '>' || c == '&' {
			plain = false
			break
		}
	}
	if plain {
		if len(raw) < 4 || raw[1] != '0' || (raw[2] != 'x' && raw[2] != 'X') {
			out.Write(raw)
			return nil
		}
		start := 0
		for i := 2; i < len(raw)-1; i++ {
			if raw[i] >= 'A' && raw[i] <= 'Z' {
				out.Write(raw[start:i])
				out.WriteByte(raw[i] + ('a' - 'A'))
				start = i + 1
			}
		}
		out.Write(raw[start:])
		return nil
	}
	var decoded string
	if err := json.Unmarshal(raw, &decoded); err != nil {
		return err
	}
	var value any = decoded
	codec.CanonicalizeHex(&value)
	encoded, err := json.Marshal(value)
	if err != nil {
		return err
	}
	out.Write(encoded)
	return nil
}
