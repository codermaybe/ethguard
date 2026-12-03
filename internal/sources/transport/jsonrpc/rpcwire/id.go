package rpcwire

import (
	"bytes"
	"encoding/json"
	"strconv"
)

// parseID accepts JSON numbers and strings only. Reject complex values before
// decoding: an invalid ID must not create an arbitrary object or array tree.
func parseID(raw json.RawMessage) (any, bool) {
	raw = bytes.Trim(raw, " \t\r\n")
	if len(raw) == 0 || (raw[0] != '"' && !isJSONNumberLiteral(raw)) {
		return nil, false
	}
	// Keep the existing first-value decoder behavior. EncodeRequest checks
	// complete JSON when assembling the envelope, after method/parameter
	// validation; changing that order would replay fewer caller callbacks.
	decoder := json.NewDecoder(bytes.NewReader(raw))
	if raw[0] == '"' {
		var value string
		if err := decoder.Decode(&value); err != nil {
			return nil, false
		}
		return value, true
	}
	var value json.Number
	if err := decoder.Decode(&value); err != nil {
		return nil, false
	}
	return value, true
}

// numberEqual preserves integer numeric comparison and literal comparison
// for decimal/exponent forms. Decimal integer spelling can be compared by
// sign and digits; constructing arbitrary-precision integers adds no evidence.
func numberEqual(a, b json.Number) bool {
	if a == b {
		return true
	}
	ad, an, aok := integerDigits(a.String())
	bd, bn, bok := integerDigits(b.String())
	return aok && bok && an == bn && ad == bd
}

// integerDigits borrows a normalized decimal spelling. It also accepts the
// optional plus and leading zeros supported by the old integer helper;
// parseID independently enforces JSON's stricter number grammar.
func integerDigits(value string) (digits string, negative, ok bool) {
	if value == "" {
		return "", false, false
	}
	start := 0
	if value[0] == '-' || value[0] == '+' {
		negative = value[0] == '-'
		start++
	}
	if start == len(value) {
		return "", false, false
	}
	first := len(value)
	for i := start; i < len(value); i++ {
		if value[i] < '0' || value[i] > '9' {
			return "", false, false
		}
		if first == len(value) && value[i] != '0' {
			first = i
		}
	}
	if first == len(value) {
		return "0", false, true
	}
	return value[first:], negative, true
}

// integralNumber bounds the conversion workspace to an int64 spelling. An
// oversized code is refused before strconv can retain its full text in an
// error; leading zeros do not change the accepted numeric value.
func integralNumber(number json.Number) (int64, bool) {
	digits, negative, ok := integerDigits(number.String())
	if !ok || len(digits) > 19 {
		return 0, false
	}
	if negative {
		digits = "-" + digits
	}
	value, err := strconv.ParseInt(digits, 10, 64)
	if err != nil {
		return 0, false
	}
	return value, true
}
