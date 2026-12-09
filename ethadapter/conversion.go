package ethadapter

import (
	"encoding/hex"
	"errors"
	"fmt"
	"math/big"
	"strconv"

	"github.com/codermaybe/ethguard/ethapi"
	"github.com/ethereum/go-ethereum/common"
	"github.com/holiman/uint256"
)

// ConversionError identifies a value the target cannot faithfully represent.
type ConversionError struct {
	Type, Field, Reason string
	Err                 error
}

func (e *ConversionError) Error() string {
	if e.Err != nil {
		return fmt.Sprintf("ethadapter: %s.%s: %s: %v", e.Type, e.Field, e.Reason, e.Err)
	}
	return fmt.Sprintf("ethadapter: %s.%s: %s", e.Type, e.Field, e.Reason)
}
func (e *ConversionError) Unwrap() error { return e.Err }
func conversionError(kind, field, reason string, err error) error {
	return &ConversionError{Type: kind, Field: field, Reason: reason, Err: err}
}

// ConversionOmission records a structural field or presence distinction that
// the destination does not carry. It never excuses malformed data.
type ConversionOmission struct{ Field, Reason string }

// ConversionReport is returned by pure conversions and delivered to observers.
// Without an observer, Client methods intentionally do not deliver this report.
type ConversionReport struct{ Omissions []ConversionOmission }

func (r *ConversionReport) add(field, reason string) {
	for _, existing := range r.Omissions {
		if existing.Field == field && existing.Reason == reason {
			return
		}
	}
	r.Omissions = append(r.Omissions, ConversionOmission{Field: field, Reason: reason})
}
func (r *ConversionReport) merge(other ConversionReport) {
	for _, omission := range other.Omissions {
		r.add(omission.Field, omission.Reason)
	}
}

type converter struct {
	kind   string
	err    error
	report ConversionReport
}

func (c *converter) fail(field, reason string, err error) {
	if c.err == nil {
		c.err = conversionError(c.kind, field, reason, err)
	}
}

var (
	errCanonicalQuantity = errors.New("invalid canonical unsigned quantity")
	errCanonicalData     = errors.New("invalid canonical hex data")
	errCanonicalHexSize  = errors.New("incorrect hex data size")
	errCanonicalHexByte  = errors.New("invalid canonical hex byte")
)

func canonicalHexDigit(c byte) (byte, bool) {
	switch {
	case c >= '0' && c <= '9':
		return c - '0', true
	case c >= 'a' && c <= 'f':
		return c - 'a' + 10, true
	default:
		return 0, false
	}
}

func canonicalQuantityDigits(value string) (string, error) {
	if len(value) < 3 || value[0] != '0' || value[1] != 'x' || len(value) > 3 && value[2] == '0' {
		return "", errCanonicalQuantity
	}
	return value[2:], nil
}

func validateCanonicalQuantity(value string) error {
	digits, err := canonicalQuantityDigits(value)
	if err != nil {
		return err
	}
	for i := range len(digits) {
		if _, ok := canonicalHexDigit(digits[i]); !ok {
			return errCanonicalQuantity
		}
	}
	return nil
}

func parseCanonicalQuantity(value string) (*big.Int, error) {
	if err := validateCanonicalQuantity(value); err != nil {
		return nil, err
	}
	n, _ := new(big.Int).SetString(value[2:], 16)
	return n, nil
}

func parseCanonicalUint64(value string) (uint64, error) {
	digits, err := canonicalQuantityDigits(value)
	if err != nil {
		return 0, err
	}
	if len(digits) > 16 {
		return 0, strconv.ErrRange
	}
	var n uint64
	for i := range len(digits) {
		digit, ok := canonicalHexDigit(digits[i])
		if !ok {
			return 0, errCanonicalQuantity
		}
		n = n<<4 | uint64(digit)
	}
	return n, nil
}

func parseCanonicalUint256(value string) (*uint256.Int, error) {
	digits, err := canonicalQuantityDigits(value)
	if err != nil {
		return nil, err
	}
	if len(digits) > 64 {
		return nil, strconv.ErrRange
	}
	for i := range len(digits) {
		if _, ok := canonicalHexDigit(digits[i]); !ok {
			return nil, errCanonicalQuantity
		}
	}
	return uint256.FromHex(value)
}

// decodeCanonicalHex writes directly into the destination. Only addresses
// allow mixed-case digits; DATA and fixed hashes retain their lowercase domain.
func decodeCanonicalHex(dst []byte, value string, address bool) error {
	if len(value) < 2 || value[0] != '0' || value[1] != 'x' || len(value)%2 != 0 {
		return errCanonicalData
	}
	if (len(value)-2)/2 != len(dst) {
		return errCanonicalHexSize
	}
	for i := range dst {
		hi, lo := value[2+i*2], value[3+i*2]
		if address {
			if hi >= 'A' && hi <= 'F' {
				hi += 'a' - 'A'
			}
			if lo >= 'A' && lo <= 'F' {
				lo += 'a' - 'A'
			}
		}
		h, highOK := canonicalHexDigit(hi)
		l, lowOK := canonicalHexDigit(lo)
		if !highOK || !lowOK {
			return errCanonicalData
		}
		dst[i] = h<<4 | l
	}
	return nil
}

func parseCanonicalHexBytes(value string, exactSize int) ([]byte, error) {
	if len(value) < 2 || value[0] != '0' || value[1] != 'x' || len(value)%2 != 0 {
		return nil, errCanonicalData
	}
	size := (len(value) - 2) / 2
	if exactSize >= 0 && size != exactSize {
		return nil, errCanonicalHexSize
	}
	out := make([]byte, size)
	if err := decodeCanonicalHex(out, value, false); err != nil {
		return nil, err
	}
	return out, nil
}

func parseCanonicalHexByte(value string) (byte, error) {
	if (len(value) != 3 && len(value) != 4) || value[0] != '0' || value[1] != 'x' {
		return 0, errCanonicalHexByte
	}
	var n byte
	for i := 2; i < len(value); i++ {
		digit, ok := canonicalHexDigit(value[i])
		if !ok {
			return 0, errCanonicalHexByte
		}
		n = n<<4 | digit
	}
	return n, nil
}

func (c *converter) big(field, value string) *big.Int {
	n, err := parseCanonicalQuantity(value)
	if err != nil {
		c.fail(field, "invalid unsigned quantity", err)
		return new(big.Int)
	}
	return n
}
func (c *converter) u64(field, value string) uint64 {
	n, err := parseCanonicalUint64(value)
	if err != nil {
		reason := "invalid unsigned quantity"
		if errors.Is(err, strconv.ErrRange) {
			reason = "overflows uint64"
		}
		c.fail(field, reason, err)
	}
	return n
}
func (c *converter) uint(field, value string) uint {
	n := c.u64(field, value)
	if strconv.IntSize == 32 && n > 1<<32-1 {
		c.fail(field, "overflows uint", nil)
		return 0
	}
	return uint(n)
}
func (c *converter) bytes(field, value string, size int) []byte {
	b, err := parseCanonicalHexBytes(value, size)
	if err != nil {
		reason := "invalid hex data"
		if errors.Is(err, errCanonicalHexSize) {
			reason = fmt.Sprintf("expected %d bytes", size)
		}
		c.fail(field, reason, err)
	}
	return b
}
func (c *converter) hash(field, value string) common.Hash {
	var h common.Hash
	if err := decodeCanonicalHex(h[:], value, false); err != nil {
		c.fail(field, "invalid hash", err)
	}
	return h
}
func (c *converter) address(field, value string) common.Address {
	var a common.Address
	if err := decodeCanonicalHex(a[:], value, true); err != nil {
		c.fail(field, "invalid address", err)
	}
	return a
}
func (c *converter) optionalBig(field string, value *ethapi.Quantity) *big.Int {
	if value == nil {
		return nil
	}
	return c.big(field, string(*value))
}
func (c *converter) optionalU64(field string, value *ethapi.Quantity) *uint64 {
	if value == nil {
		return nil
	}
	n := c.u64(field, string(*value))
	return &n
}
func (c *converter) optionalHash(field string, value *ethapi.Hash) *common.Hash {
	if value == nil {
		return nil
	}
	h := c.hash(field, string(*value))
	return &h
}

func address(a common.Address) ethapi.Address { return ethapi.Address(a.Hex()) }
func hash(h common.Hash) ethapi.Hash          { return ethapi.Hash(h.Hex()) }
func quantity(n uint64) ethapi.Quantity       { return ethapi.Quantity(fmt.Sprintf("0x%x", n)) }
func data(b []byte) ethapi.Data               { return ethapi.Data("0x" + hex.EncodeToString(b)) }

func (c *converter) hexByte(field, value string) byte {
	n, err := parseCanonicalHexByte(value)
	if err != nil {
		c.fail(field, "invalid hex byte", err)
	}
	return n
}
