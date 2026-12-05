package codec

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math/big"
	"strconv"
	"strings"
)

// Shared numeric representation rules. CanonicalRatio serves protected fee
// history encoding.

// CanonicalNumber validates one complete JSON number and preserves its exact
// decimal value, without a floating-point conversion or schema-specific bounds.
// Insignificant zeros and negative zero are removed. Scientific exponents from
// -6 through 20 use fixed notation; all other exponents use scientific notation.
// This formatting policy bounds zero padding, not the accepted numeric domain.
func CanonicalNumber(raw json.RawMessage) (json.Number, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || (trimmed[0] != '-' && (trimmed[0] < '0' || trimmed[0] > '9')) {
		return "", fmt.Errorf("expected a JSON number")
	}
	var number json.Number
	if err := json.Unmarshal(raw, &number); err != nil {
		return "", fmt.Errorf("expected a JSON number: %w", err)
	}
	var parsed exactNumber
	parseExactNumber(number.String(), &parsed)
	if parsed.significand == "" {
		return "0", nil
	}

	var result strings.Builder
	fixed := parsed.order.IsInt64() && parsed.order.Int64() >= -6 && parsed.order.Int64() <= 20
	if fixed {
		result.Grow(parsed.digitCount + 24)
		if parsed.negative {
			result.WriteByte('-')
		}
		point := int(parsed.order.Int64()) + 1
		if point <= 0 {
			result.WriteString("0.")
			for range -point {
				result.WriteByte('0')
			}
			writeExactSignificand(&result, parsed.significand, -1)
		} else {
			writeExactSignificand(&result, parsed.significand, point)
			for i := parsed.digitCount; i < point; i++ {
				result.WriteByte('0')
			}
		}
	} else {
		exponent := parsed.order.String()
		result.Grow(parsed.digitCount + len(exponent) + 3)
		if parsed.negative {
			result.WriteByte('-')
		}
		writeExactSignificand(&result, parsed.significand, 1)
		result.WriteByte('e')
		result.WriteString(exponent)
	}
	return json.Number(result.String()), nil
}

// CompareNumbers compares the exact decimal values of two validated JSON
// numbers. It returns -1, 0, or 1, like strings.Compare. Neither operand needs
// to be canonical. Exponents are compared without expanding powers of ten.
func CompareNumbers(a, b json.Number) int {
	var left, right exactNumber
	parseExactNumber(a.String(), &left)
	parseExactNumber(b.String(), &right)
	if left.significand == "" {
		if right.significand == "" {
			return 0
		}
		if right.negative {
			return 1
		}
		return -1
	}
	if right.significand == "" {
		if left.negative {
			return -1
		}
		return 1
	}
	if left.negative != right.negative {
		if left.negative {
			return -1
		}
		return 1
	}
	comparison := left.order.Cmp(&right.order)
	if comparison == 0 {
		comparison = compareExactSignificands(left.significand, right.significand)
	}
	if left.negative {
		return -comparison
	}
	return comparison
}

// exactNumber stores the nonzero significand as a view of the input, possibly
// still containing its decimal point. order is the scientific exponent, not a
// power of ten: its storage grows with the input exponent's digit count, never
// with the exponent's numeric value. An empty significand represents zero.
// Values are filled in place and their big.Int fields are not shallow-copied.
type exactNumber struct {
	negative    bool
	significand string
	digitCount  int
	order       big.Int
}

// parseExactNumber requires validated JSON syntax and a fresh result.
func parseExactNumber(number string, result *exactNumber) {
	if number[0] == '-' {
		result.negative = true
		number = number[1:]
	}
	coefficient := number
	exponent := ""
	if index := strings.IndexAny(number, "eE"); index >= 0 {
		coefficient = number[:index]
		exponent = number[index+1:]
	}
	var scale int
	result.significand, scale = decimalParts(coefficient)
	if result.significand == "" {
		result.negative = false
		return
	}
	result.digitCount = len(result.significand)
	if strings.IndexByte(result.significand, '.') >= 0 {
		result.digitCount--
	}
	if exponent != "" {
		result.order.SetString(exponent, 10)
	}
	var adjustment big.Int
	adjustment.SetInt64(int64(result.digitCount) - 1 - int64(scale))
	result.order.Add(&result.order, &adjustment)
}

// writeExactSignificand omits the source decimal point and, when needed,
// inserts the output decimal point after the requested number of digits.
func writeExactSignificand(result *strings.Builder, significand string, point int) {
	written := 0
	for i := range significand {
		if significand[i] == '.' {
			continue
		}
		if written == point {
			result.WriteByte('.')
		}
		result.WriteByte(significand[i])
		written++
	}
}

func compareExactSignificands(a, b string) int {
	for i, j := 0, 0; i < len(a) || j < len(b); {
		if i < len(a) && a[i] == '.' {
			i++
		}
		if j < len(b) && b[j] == '.' {
			j++
		}
		left, right := byte('0'), byte('0')
		if i < len(a) {
			left = a[i]
			i++
		}
		if j < len(b) {
			right = b[j]
			j++
		}
		if left < right {
			return -1
		}
		if left > right {
			return 1
		}
	}
	return 0
}

// CanonicalRatio reads one complete JSON number, requires its value to stay
// inside [0,1], and returns the shortest round-trip decimal. 0.50 compares
// equal to 0.5 and will be emitted as 0.5; a decimal whose shortest form would
// change its exact value is rejected. Negative zero is emitted as 0.
func CanonicalRatio(value json.RawMessage) (json.Number, error) {
	trimmed := bytes.TrimSpace(value)
	if len(trimmed) == 0 || (trimmed[0] != '-' && (trimmed[0] < '0' || trimmed[0] > '9')) {
		return "", fmt.Errorf("expected a decimal")
	}
	var number json.Number
	if err := json.Unmarshal(value, &number); err != nil {
		return "", fmt.Errorf("expected a decimal")
	}
	f, err := number.Float64()
	if err != nil || f < 0 || f > 1 {
		return "", fmt.Errorf("out of range")
	}
	if f == 0 {
		f = 0 // Drop the sign bit before formatting negative zero.
	}
	shortest := strconv.FormatFloat(f, 'f', -1, 64)
	if !sameDecimalValue(number.String(), shortest) {
		return "", fmt.Errorf("decimal %s is not the shortest form %s", number, shortest)
	}
	return json.Number(shortest), nil
}

// sameDecimalValue compares validated decimal spellings without expanding an
// exponent into a big integer. Even enormous exponents therefore cannot cause
// an allocation proportional to the exponent's value.
func sameDecimalValue(original, canonical string) bool {
	negative := strings.HasPrefix(original, "-")
	original = strings.TrimPrefix(original, "-")
	exponent := "0"
	if index := strings.IndexAny(original, "eE"); index >= 0 {
		exponent = original[index+1:]
		original = original[:index]
	}
	originalDigits, originalScale := decimalParts(original)
	canonicalDigits, canonicalScale := decimalParts(canonical)
	if originalDigits == "" || canonicalDigits == "" {
		return originalDigits == canonicalDigits
	}
	if negative || !sameSignificand(originalDigits, canonicalDigits) {
		return false
	}
	parsedExponent, err := strconv.Atoi(exponent)
	return err == nil && parsedExponent == originalScale-canonicalScale
}

// decimalParts trims insignificant zeros without copying the coefficient.
// The returned significand may still contain its decimal point.
func decimalParts(coefficient string) (string, int) {
	scale := 0
	if point := strings.IndexByte(coefficient, '.'); point >= 0 {
		scale = len(coefficient) - point - 1
	}
	start := 0
	for start < len(coefficient) && (coefficient[start] == '0' || coefficient[start] == '.') {
		start++
	}
	end := len(coefficient)
	for end > start {
		switch coefficient[end-1] {
		case '.':
			end--
		case '0':
			end--
			scale--
		default:
			return coefficient[start:end], scale
		}
	}
	return coefficient[start:end], scale
}

func sameSignificand(a, b string) bool {
	for i, j := 0, 0; ; {
		if i < len(a) && a[i] == '.' {
			i++
		}
		if j < len(b) && b[j] == '.' {
			j++
		}
		if i == len(a) || j == len(b) {
			return i == len(a) && j == len(b)
		}
		if a[i] != b[j] {
			return false
		}
		i++
		j++
	}
}

func IsCanonicalDecimal(text string) bool {
	if text == "0" {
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

// FoldLegacyDecimal preserves +, redundant zeroes and negative zero. Negative
// nonzero values remain negative and are rejected by the strict decimal gate.
func FoldLegacyDecimal(raw json.RawMessage) (json.RawMessage, error) {
	value, err := decodedScalarString(raw, "decimal string")
	if err != nil {
		return nil, err
	}
	value, err = foldLegacyDecimalText(value)
	if err != nil {
		return nil, err
	}
	return json.Marshal(value)
}

func foldLegacyDecimalText(value string) (string, error) {
	number, ok := new(big.Int).SetString(value, 10)
	if !ok {
		return "", fmt.Errorf("decimal string: invalid number %q", value)
	}
	return number.String(), nil
}
