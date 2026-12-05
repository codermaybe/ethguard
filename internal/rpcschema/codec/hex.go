package codec

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math/big"
	"strings"
)

// 标量规范编码。方法声明以规范字节比较的数量和成功 DATA，使用这里返回的
// 规范 JSON；接纳检查、比较与最终值交付保持同一编码。
//
// 规范 QUANTITY 是 JSON 字符串：0x 加小写十六进制，无前导零，零写作 0x0。
// 已经拒绝前导零的数量继续拒绝，不折成同一个键。NormalizeWireQuantity 仍返回
// 十进制。那不是规范字节，也不能拿来反推 Value。
//
// 规范 DATA 是 JSON 字符串：0x 加小写十六进制，长度与字节数一致。DATA 的
// 前导零是内容，保留。0x00 不是 0x，也不是 0x0。
//
// 这些字符串用 encoding/json 的紧凑编码。本文件不编码对象、feeHistory、
// revert 信封、code、message 或区块。

// These exact schema patterns are shared by generated constructors and
// runtime scalar consumers. Compatibility never runs inside these predicates.
const (
	QuantityPattern      = `^0x(0|[1-9a-f][0-9a-f]*)$`
	Quantity64Pattern    = `^0x(0|[1-9a-f][0-9a-f]{0,15})$`
	Quantity256Pattern   = `^0x(0|[1-9a-f][0-9a-f]{0,63})$`
	DataPattern          = `^0x([0-9a-f]{2})*$`
	AddressPattern       = `^0x[0-9a-fA-F]{40}$`
	HexBytePattern       = `^0x[0-9a-f]{1,2}$`
	StorageKeyPattern    = `^0x[0-9a-f]{0,64}$`
	DecimalStringPattern = `^(0|[1-9][0-9]*)$`
)

func IsCanonicalQuantity(text string) bool {
	if len(text) < 3 {
		return false
	}
	if text[2] == '0' && len(text) != 3 {
		return false
	}
	return IsLowerFixedHex(text, len(text)-2)
}

func IsCanonicalQuantity64(text string) bool {
	return len(text) <= 18 && IsCanonicalQuantity(text)
}

func IsCanonicalQuantity256(text string) bool {
	return len(text) <= 66 && IsCanonicalQuantity(text)
}

func IsWholeByteData(text string) bool {
	return len(text)%2 == 0 && IsLowerFixedHex(text, len(text)-2)
}

func IsAddress(text string) bool {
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

func IsHexByte(text string) bool {
	return (len(text) == 3 || len(text) == 4) && IsLowerFixedHex(text, len(text)-2)
}

func IsStorageKey(text string) bool {
	return len(text) <= 66 && IsLowerFixedHex(text, len(text)-2)
}

// IsLowerFixedHex reports whether text is exactly a lowercase "0x" prefix
// followed by hexDigits ASCII digits from 0-9 or a-f. It checks an already
// decoded string and does not parse JSON or normalize its spelling.
func IsLowerFixedHex(text string, hexDigits int) bool {
	if hexDigits < 0 || len(text) < 2 || len(text)-2 != hexDigits || text[0] != '0' || text[1] != 'x' {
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

// Compatibility identifiers describe finite transformations, not a second
// schema validator. Their result must enter the strict constructor afterwards.
const (
	CompatWireHexCase        = "wire-hex-case-v1"
	CompatLowerPrefixHexCase = "lower-prefix-hex-case-v1"
	CompatPeerQuantityZeros  = "peer-quantity-leading-zeros-v1"
	CompatLegacyDecimal      = "legacy-decimal-nonnegative-v1"
)

// FoldWireHexCase preserves the legacy allowance for 0X and uppercase digits.
func FoldWireHexCase(raw json.RawMessage) (json.RawMessage, error) {
	value, err := decodedScalarString(raw, "")
	if err != nil {
		return nil, err
	}
	return json.Marshal(foldWireHexText(value))
}

func foldWireHexText(value string) string {
	if len(value) >= 2 && strings.EqualFold(value[:2], "0x") {
		return strings.ToLower(value)
	}
	return value
}

// FoldLowerPrefixHexCase preserves the literal lowercase prefix requirement
// of code, successful call data and storage results.
func FoldLowerPrefixHexCase(raw json.RawMessage) (json.RawMessage, error) {
	value, err := decodedScalarString(raw, "")
	if err != nil {
		return nil, err
	}
	value, err = foldLowerPrefixHexText(value)
	if err != nil {
		return nil, err
	}
	return json.Marshal(value)
}

func foldLowerPrefixHexText(value string) (string, error) {
	if len(value) < 2 || value[:2] != "0x" {
		return "", fmt.Errorf("expected lowercase 0x prefix")
	}
	return strings.ToLower(value), nil
}

// FoldPeerQuantity also folds redundant leading zeroes. It does not permit 0X.
func FoldPeerQuantity(raw json.RawMessage) (json.RawMessage, error) {
	value, err := decodedScalarString(raw, "")
	if err != nil {
		return nil, err
	}
	value, err = foldPeerQuantityText(value)
	if err != nil {
		return nil, err
	}
	return json.Marshal(value)
}

func foldPeerQuantityText(value string) (string, error) {
	value, err := foldLowerPrefixHexText(value)
	if err != nil {
		return "", err
	}
	if len(value) == 2 {
		return value, nil
	}
	digits := strings.TrimLeft(value[2:], "0")
	if digits == "" {
		digits = "0"
	}
	return "0x" + digits, nil
}

// QuantityDecimal changes representation only after a strict quantity check.
func QuantityDecimal(text string) (string, error) {
	if !IsCanonicalQuantity(text) {
		return "", fmt.Errorf("hex quantity: invalid canonical quantity %q", text)
	}
	number, _ := new(big.Int).SetString(text[2:], 16)
	return number.String(), nil
}

// NormalizeWireQuantity applies named case compatibility, then the same
// strict scalar primitive used by generated QUANTITY constructors.
func NormalizeWireQuantity(value json.RawMessage) (string, error) {
	text, err := decodedScalarString(value, "hex quantity")
	if err != nil {
		return "", err
	}
	return QuantityDecimal(foldWireHexText(text))
}

func NormalizeWireData(value json.RawMessage) (string, error) {
	text, err := decodedScalarString(value, "hex data")
	if err != nil {
		return "", err
	}
	text = foldWireHexText(text)
	if !IsWholeByteData(text) {
		return "", fmt.Errorf("hex data: invalid data %q", text)
	}
	return text, nil
}

func ValidateWireFixedHex(value json.RawMessage, digits int, kind string) (string, error) {
	text, err := decodedScalarString(value, kind)
	if err != nil {
		return "", err
	}
	text = foldWireHexText(text)
	if !IsLowerFixedHex(text, digits) {
		return "", fmt.Errorf("%s: expected 0x-prefixed value with %d hex digits", kind, digits)
	}
	return text, nil
}

// NormalizeHexQuantity retains peer-count numeric compatibility before the
// strict quantity gate; no other method gains this leading-zero allowance.
func NormalizeHexQuantity(value json.RawMessage) (string, error) {
	text, err := decodedScalarString(value, "hex quantity")
	if err != nil {
		return "", err
	}
	text, err = foldPeerQuantityText(text)
	if err != nil {
		return "", fmt.Errorf("hex quantity: %w", err)
	}
	return QuantityDecimal(text)
}

func NormalizeHexData(value json.RawMessage) (string, error) {
	text, err := decodedScalarString(value, "hex data")
	if err != nil {
		return "", err
	}
	text, err = foldLowerPrefixHexText(text)
	if err != nil {
		return "", fmt.Errorf("hex data: %w", err)
	}
	if !IsWholeByteData(text) {
		return "", fmt.Errorf("hex data: invalid data %q", text)
	}
	return text, nil
}

// canonicalizeHex lowercases hexadecimal casing in decoded JSON so key order
// and casing differences do not cause false conflicts. It is the shared
// primitive behind the pruning engine's comparison keys (PruneMethod).
func CanonicalizeHex(value *any) {
	switch item := (*value).(type) {
	case map[string]any:
		for key, child := range item {
			CanonicalizeHex(&child)
			item[key] = child
		}
	case []any:
		for i := range item {
			CanonicalizeHex(&item[i])
		}
	case string:
		if len(item) >= 2 && strings.EqualFold(item[:2], "0x") {
			*value = "0x" + strings.ToLower(item[2:])
		}
	}
}

// CanonicalQuantity checks a wire QUANTITY and returns its canonical string
// spelling: 0x plus lowercase hex, no leading zeros, zero as 0x0. Object
// encoders embed these strings straight into their canonical structs. It is
// the string form of EncodeQuantity's JSON bytes.
func CanonicalQuantity(value json.RawMessage) (string, error) {
	text, err := decodedScalarString(value, "hex quantity")
	if err != nil {
		return "", err
	}
	text = foldWireHexText(text)
	if !IsCanonicalQuantity(text) {
		return "", fmt.Errorf("hex quantity: invalid canonical quantity %q", text)
	}
	return text, nil
}

// EncodeQuantity checks a wire QUANTITY and returns its canonical JSON string.
// Leading zeros are rejected, matching NormalizeWireQuantity. Methods that
// declare canonical-byte comparison use these bytes as their comparison key.
func EncodeQuantity(value json.RawMessage) (json.RawMessage, error) {
	text, err := CanonicalQuantity(value)
	if err != nil {
		return nil, err
	}
	return json.Marshal(text)
}

// EncodeData checks DATA and returns its canonical JSON string. Leading zeros
// are kept. Odd lengths and non-hex text fail.
func EncodeData(value json.RawMessage) (json.RawMessage, error) {
	text, err := NormalizeHexData(value)
	if err != nil {
		return nil, err
	}
	return json.Marshal(text)
}

// FoldHexSpelling folds only the prefix and hex digit case of one JSON
// string selected by its owner as a hexadecimal field. It preserves width
// and leading zeros. Plain lowercase inputs reuse their original bytes.
// Non-strings, malformed JSON and non-hex strings pass through unchanged so
// the following schema validator, not this compatibility step, rejects them.
// Callers must not apply this to free text, objects or unknown fields.
func FoldHexSpelling(raw json.RawMessage) json.RawMessage {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) < 2 || trimmed[0] != '"' || !bytes.ContainsAny(trimmed, "XABCDEF\\") {
		return raw
	}
	var value string
	if err := json.Unmarshal(raw, &value); err != nil || len(value) < 2 || !strings.EqualFold(value[:2], "0x") {
		return raw
	}
	for _, digit := range value[2:] {
		if !((digit >= '0' && digit <= '9') || (digit >= 'a' && digit <= 'f') || (digit >= 'A' && digit <= 'F')) {
			return raw
		}
	}
	canonical := strings.ToLower(value)
	if canonical == value {
		return raw
	}
	// The checked alphabet needs no JSON escaping.
	return json.RawMessage(`"` + canonical + `"`)
}
