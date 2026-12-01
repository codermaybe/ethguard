// Scalar formatting and conversion for the generated native protocol types.
// Fixed JSON widths are protocol representation constraints; permissive hex
// constructors are internal conversion helpers for already admitted values.
package ethprotocol

import (
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
)

const (
	HashLength    = 32
	AddressLength = 20
)

func (h Hash) Hex() string                  { return "0x" + hex.EncodeToString(h[:]) }
func (h Hash) String() string               { return h.Hex() }
func (h Hash) Bytes() []byte                { return append([]byte(nil), h[:]...) }
func (h Hash) MarshalJSON() ([]byte, error) { return json.Marshal(h.Hex()) }
func (h *Hash) UnmarshalJSON(data []byte) error {
	var next Hash
	if err := decodeFixedJSON(data, next[:]); err != nil {
		return err
	}
	*h = next
	return nil
}

// Hex returns the EIP-55 mixed-case checksum form. JSON remains lowercase DATA.
// Source: EIP-55; checksum input is the lowercase hexadecimal address without 0x.
func (a Address) Hex() string {
	text := []byte(hex.EncodeToString(a[:]))
	digest := Keccak(text)
	for i, c := range text {
		nibble := digest[i/2]
		if i%2 == 0 {
			nibble >>= 4
		} else {
			nibble &= 15
		}
		if c >= 'a' && c <= 'f' && nibble >= 8 {
			text[i] -= 'a' - 'A'
		}
	}
	return "0x" + string(text)
}
func (a Address) String() string               { return a.Hex() }
func (a Address) Bytes() []byte                { return append([]byte(nil), a[:]...) }
func (a Address) MarshalJSON() ([]byte, error) { return json.Marshal("0x" + hex.EncodeToString(a[:])) }
func (a *Address) UnmarshalJSON(data []byte) error {
	var next Address
	if err := decodeFixedJSON(data, next[:]); err != nil {
		return err
	}
	*a = next
	return nil
}

// HexToHash and HexToAddress accept an optional 0x/0X, pad an odd nibble and
// left-pad short values with zeros. Excess high-order bytes are discarded.
// They are not validators: malformed hexadecimal returns zero.
func HexToHash(text string) Hash       { var h Hash; rightAlign(h[:], looseHex(text)); return h }
func HexToAddress(text string) Address { var a Address; rightAlign(a[:], looseHex(text)); return a }
func IsHexHash(text string) bool {
	text = stripHexPrefix(text)
	if len(text) != HashLength*2 {
		return false
	}
	_, err := hex.DecodeString(text)
	return err == nil
}

// BytesToBloom zero-pads an already admitted bloom. Like the previous
// private helper it panics for oversized input rather than truncating a bloom.
func BytesToBloom(value []byte) Bloom {
	if len(value) > 256 {
		panic("protocol: bloom exceeds 256 bytes")
	}
	var b Bloom
	rightAlign(b[:], value)
	return b
}

func rightAlign(dst, src []byte) {
	if len(src) > len(dst) {
		src = src[len(src)-len(dst):]
	}
	copy(dst[len(dst)-len(src):], src)
}
func stripHexPrefix(text string) string {
	if strings.HasPrefix(text, "0x") || strings.HasPrefix(text, "0X") {
		return text[2:]
	}
	return text
}
func looseHex(text string) []byte {
	text = stripHexPrefix(text)
	if len(text)%2 != 0 {
		text = "0" + text
	}
	b, err := hex.DecodeString(text)
	if err != nil {
		return nil
	}
	return b
}
func decodeFixedJSON(data, dst []byte) error {
	var text string
	// null is not a fixed-width byte string, even though json.Unmarshal permits it.
	if len(data) == 0 || data[0] != '"' {
		return fmt.Errorf("protocol: expected a quoted hexadecimal string")
	}
	if err := json.Unmarshal(data, &text); err != nil {
		return err
	}
	if !(strings.HasPrefix(text, "0x") || strings.HasPrefix(text, "0X")) {
		return fmt.Errorf("protocol: missing hexadecimal prefix")
	}
	if len(text) != 2+2*len(dst) {
		return fmt.Errorf("protocol: expected %d bytes", len(dst))
	}
	if _, err := hex.Decode(dst, []byte(text[2:])); err != nil {
		return fmt.Errorf("protocol: invalid hexadecimal: %w", err)
	}
	return nil
}
