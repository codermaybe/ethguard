package codec

import "encoding/json"

// MatchUnescapedJSONString proves the exact supported schema pattern directly
// on a JSON token, without allocating a decoded string. False is inconclusive:
// callers must use their normal decoder and constraints, including for legal
// JSON escapes and patterns not listed here. The string and byte paths below
// instantiate the same predicates, not parallel validation rules.
func MatchUnescapedJSONString(raw json.RawMessage, pattern string) bool {
	if len(raw) < 2 || raw[0] != '"' || raw[len(raw)-1] != '"' {
		return false
	}
	text := raw[1 : len(raw)-1]
	switch pattern {
	case QuantityPattern:
		return isCanonicalQuantity(text)
	case Quantity64Pattern:
		return len(text) <= 18 && isCanonicalQuantity(text)
	case Quantity256Pattern:
		return len(text) <= 66 && isCanonicalQuantity(text)
	case DataPattern:
		return isWholeByteData(text)
	case AddressPattern:
		return isAddress(text)
	case HexBytePattern:
		return isHexByte(text)
	case StorageKeyPattern:
		return isStorageKey(text)
	case DecimalStringPattern:
		return isCanonicalDecimal(text)
	case `^0x[0-9a-f]{64}$`:
		return isLowerFixedHex(text, 64)
	case `^0x[0-9a-f]{512}$`:
		return isLowerFixedHex(text, 512)
	case `^0x[0-9a-f]{16}$`:
		return isLowerFixedHex(text, 16)
	default:
		return false
	}
}

// IsPlainJSONString reports whether raw is a complete unescaped ASCII JSON
// string whose token already equals MarshalNoEscape's encoding. In particular
// non-ASCII, invalid UTF-8, control bytes and embedded quotes take the decoder
// path. HTML-sensitive ASCII is deliberately allowed.
func IsPlainJSONString(raw json.RawMessage) bool {
	if len(raw) < 2 || raw[0] != '"' || raw[len(raw)-1] != '"' {
		return false
	}
	for _, c := range raw[1 : len(raw)-1] {
		if c < 0x20 || c >= 0x7f || c == '"' || c == '\\' {
			return false
		}
	}
	return true
}

func isCanonicalQuantity[T ~string | ~[]byte](text T) bool {
	if len(text) < 3 || text[2] == '0' && len(text) != 3 {
		return false
	}
	return isLowerFixedHex(text, len(text)-2)
}

func isWholeByteData[T ~string | ~[]byte](text T) bool {
	return len(text)%2 == 0 && isLowerFixedHex(text, len(text)-2)
}

func isAddress[T ~string | ~[]byte](text T) bool {
	if len(text) != 42 || text[0] != '0' || text[1] != 'x' {
		return false
	}
	for i := 2; i < len(text); i++ {
		c := text[i]
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F') {
			return false
		}
	}
	return true
}

func isHexByte[T ~string | ~[]byte](text T) bool {
	return (len(text) == 3 || len(text) == 4) && isLowerFixedHex(text, len(text)-2)
}

func isStorageKey[T ~string | ~[]byte](text T) bool {
	return len(text) <= 66 && isLowerFixedHex(text, len(text)-2)
}

func isLowerFixedHex[T ~string | ~[]byte](text T, digits int) bool {
	if digits < 0 || len(text) < 2 || len(text)-2 != digits || text[0] != '0' || text[1] != 'x' {
		return false
	}
	for i := 2; i < len(text); i++ {
		c := text[i]
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	return true
}

func isCanonicalDecimal[T ~string | ~[]byte](text T) bool {
	if len(text) == 1 && text[0] == '0' {
		return true
	}
	if len(text) == 0 || text[0] < '1' || text[0] > '9' {
		return false
	}
	for i := 1; i < len(text); i++ {
		if text[i] < '0' || text[i] > '9' {
			return false
		}
	}
	return true
}
