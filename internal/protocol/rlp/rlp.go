// Package rlp encodes and validates canonical RLP byte strings and lists.
// Protocol field order, integer widths and acceptance policy belong to callers.
// The byte format follows the pinned ethereum-rlp reference in internal/protocol/spec.
package rlp

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"math/big"
	"math/bits"
	"slices"
)

// MaxDepth bounds parser stack use. It is local resource policy, not an
// RLP canonicality rule. No list element-count or byte-size limit is imposed.
const MaxDepth = 64

var (
	ErrInvalid = errors.New("invalid RLP")
	ErrLimit   = errors.New("RLP resource limit")
)

// EncodeBytes returns a fresh canonical byte-string encoding.
func EncodeBytes(value []byte) []byte {
	if len(value) == 1 && value[0] < 0x80 {
		return []byte{value[0]}
	}
	out, start := encodingBuffer(len(value), 0x80)
	copy(out[start:], value)
	return out
}

// AppendBytes appends a canonical byte string and may reuse dst's storage.
// value may overlap dst's backing array. As with append, callers must use the
// returned slice; EncodeBytes always returns fresh storage.
func AppendBytes(dst, value []byte) []byte {
	if len(value) == 1 && value[0] < 0x80 {
		return append(dst, value[0])
	}
	prefix, size := encodingSize(len(value))
	start := len(dst)
	if size > math.MaxInt-start {
		panic("rlp: encoded value is too large")
	}
	dst = slices.Grow(dst, size)[:start+size]
	// Copy before writing the prefix: value may start where that prefix goes.
	copy(dst[start+prefix:], value)
	writePrefix(dst[start:start+prefix], len(value), 0x80)
	return dst
}

// AppendListPrefix appends the canonical prefix for a list whose already
// encoded payload has length bytes. It does not append or validate that payload.
func AppendListPrefix(dst []byte, length int) []byte {
	prefix, _ := encodingSize(length)
	start := len(dst)
	if prefix > math.MaxInt-start {
		panic("rlp: encoded value is too large")
	}
	dst = slices.Grow(dst, prefix)[:start+prefix]
	writePrefix(dst[start:], length, 0xc0)
	return dst
}

// EncodeUint64 encodes a nonnegative integer in its shortest representation.
func EncodeUint64(value uint64) []byte {
	var buf [8]byte
	binary.BigEndian.PutUint64(buf[:], value)
	return EncodeBytes(buf[len(buf)-uintWidth(value):])
}

// uintWidth is the shortest big-endian width, including zero bytes for zero.
func uintWidth(value uint64) int {
	return (bits.Len64(value) + 7) / 8
}

// EncodeBig treats nil as zero. Negative values panic: callers validate
// untrusted integers before using the private protocol encoder.
func EncodeBig(value *big.Int) []byte {
	if value == nil {
		return EncodeUint64(0)
	}
	if value.Sign() < 0 {
		panic("rlp: cannot encode a negative integer")
	}
	bitLen := value.BitLen()
	if bitLen <= 64 {
		return EncodeUint64(value.Uint64())
	}
	out, start := encodingBuffer((bitLen-1)/8+1, 0x80)
	value.FillBytes(out[start:])
	return out
}

// EncodeList wraps already encoded items, without re-encoding or validating
// them. Only the protocol codec chooses their order and representation.
func EncodeList(items ...[]byte) []byte {
	length := 0
	for _, item := range items {
		if len(item) > math.MaxInt-length {
			panic("rlp: encoded list is too large")
		}
		length += len(item)
	}
	out, start := encodingBuffer(length, 0xc0)
	for _, item := range items {
		start += copy(out[start:], item)
	}
	return out
}

// encodingBuffer allocates the final output and writes its string/list prefix.
// length comes from actual bytes or an already validated integer, never from
// an untrusted length prefix. Check the addition before allocating.
func encodingBuffer(length int, base byte) ([]byte, int) {
	prefix, size := encodingSize(length)
	out := make([]byte, size)
	writePrefix(out[:prefix], length, base)
	return out, prefix
}

func encodingSize(length int) (int, int) {
	if length < 0 {
		panic("rlp: negative payload length")
	}
	prefix := 1
	if length >= 56 {
		prefix += uintWidth(uint64(length))
	}
	if length > math.MaxInt-prefix {
		panic("rlp: encoded value is too large")
	}
	return prefix, prefix + length
}

func writePrefix(out []byte, length int, base byte) {
	width := len(out) - 1
	if width == 0 {
		out[0] = base + byte(length)
		return
	}
	out[0] = base + 55 + byte(width)
	var buf [8]byte
	binary.BigEndian.PutUint64(buf[:], uint64(length))
	copy(out[1:], buf[len(buf)-width:])
}

// Value owns an immutable canonical encoding. A zero Value is invalid.
// Accessors return copies where bytes would otherwise expose its backing data.
type Value struct{ raw []byte }

// Parse validates one complete canonical item, including all descendants, and
// copies it. Integer minimality is checked by Uint64/BigInt at the typed seam.
func Parse(input []byte) (Value, error) {
	rest, err := validate(input, 0)
	if err != nil {
		return Value{}, err
	}
	if len(rest) != 0 {
		return Value{}, fmt.Errorf("%w: trailing bytes", ErrInvalid)
	}
	return Value{raw: bytes.Clone(input)}, nil
}

func validate(input []byte, depth int) ([]byte, error) {
	list, content, rest, err := split(input)
	if err != nil {
		return nil, err
	}
	if !list {
		return rest, nil
	}
	if depth >= MaxDepth {
		return nil, fmt.Errorf("%w: nesting exceeds %d", ErrLimit, MaxDepth)
	}
	for len(content) != 0 {
		content, err = validate(content, depth+1)
		if err != nil {
			return nil, err
		}
	}
	return rest, nil
}

// split returns the first item's payload and the remaining input. It checks
// canonical prefixes and bounds before slicing; validate checks descendants.
func split(input []byte) (list bool, content, rest []byte, err error) {
	if len(input) == 0 {
		return false, nil, nil, fmt.Errorf("%w: empty input", ErrInvalid)
	}
	tag := input[0]
	if tag < 0x80 {
		return false, input[:1], input[1:], nil
	}
	list = tag >= 0xc0
	base := byte(0x80)
	if list {
		base = 0xc0
	}
	width := int(tag - base)
	start, length := 1, uint64(width)
	if width > 55 {
		width -= 55 // RLP length-of-length is at most eight bytes.
		if width > len(input)-1 {
			return false, nil, nil, fmt.Errorf("%w: truncated length", ErrInvalid)
		}
		if input[1] == 0 {
			return false, nil, nil, fmt.Errorf("%w: length has leading zero", ErrInvalid)
		}
		start += width
		length = readUint64(input[1:start])
		if length < 56 {
			return false, nil, nil, fmt.Errorf("%w: unnecessary long prefix", ErrInvalid)
		}
	}
	// Compare without adding or converting the untrusted uint64 length. A
	// successful comparison proves that both int(length) and start+length fit,
	// on 32-bit platforms as well as 64-bit ones.
	if length > uint64(len(input)-start) {
		return false, nil, nil, fmt.Errorf("%w: truncated payload", ErrInvalid)
	}
	end := start + int(length)
	if !list && length == 1 && input[start] < 0x80 {
		return false, nil, nil, fmt.Errorf("%w: unnecessary string prefix", ErrInvalid)
	}
	return list, input[start:end], input[end:], nil
}

// List returns direct children, preserving their validated encoding.
func (v Value) List() ([]Value, error) {
	list, content, _, err := split(v.raw)
	if err != nil {
		return nil, err
	}
	if !list {
		return nil, fmt.Errorf("%w: expected list", ErrInvalid)
	}
	// Count before allocating: even a very wide list needs only its final slice.
	count := 0
	for rest := content; len(rest) != 0; count++ {
		_, _, rest, err = split(rest)
		if err != nil {
			return nil, err
		}
	}
	result := make([]Value, count)
	for i := range result {
		_, _, rest, err := split(content)
		if err != nil {
			return nil, err
		}
		end := len(content) - len(rest)
		result[i] = Value{raw: content[:end:end]}
		content = rest
	}
	return result, nil
}

func (v Value) Bytes() ([]byte, error) {
	content, err := v.stringBytes()
	if err != nil {
		return nil, err
	}
	return bytes.Clone(content), nil
}

func (v Value) Uint64() (uint64, error) {
	content, err := v.integer(64)
	if err != nil {
		return 0, err
	}
	return readUint64(content), nil
}

// Both the long-prefix tag and integer(64) bound their input to eight bytes.
func readUint64(content []byte) uint64 {
	var value uint64
	for _, b := range content {
		value = value<<8 | uint64(b)
	}
	return value
}

func (v Value) stringBytes() ([]byte, error) {
	list, content, _, err := split(v.raw)
	if err != nil {
		return nil, err
	}
	if list {
		return nil, fmt.Errorf("%w: expected byte string", ErrInvalid)
	}
	return content, nil
}

// BigInt checks minimal unsigned representation and optional bit width.
// maxBits==0 is unbounded; negative widths are invalid caller arguments.
func (v Value) BigInt(maxBits int) (*big.Int, error) {
	b, err := v.integer(maxBits)
	if err != nil {
		return nil, err
	}
	return new(big.Int).SetBytes(b), nil
}

func (v Value) integer(maxBits int) ([]byte, error) {
	if maxBits < 0 {
		return nil, fmt.Errorf("%w: negative integer width", ErrInvalid)
	}
	b, err := v.stringBytes()
	if err != nil {
		return nil, err
	}
	if len(b) > 0 && b[0] == 0 {
		return nil, fmt.Errorf("%w: integer has leading zero", ErrInvalid)
	}
	if maxBits > 0 && len(b) > 0 {
		// Compare full byte counts first to avoid overflowing a computed bit length.
		whole, rem := maxBits/8, maxBits%8
		if len(b) > whole && (rem == 0 || len(b)-whole > 1 || b[0]>>uint(rem) != 0) {
			return nil, fmt.Errorf("%w: integer exceeds %d bits", ErrInvalid, maxBits)
		}
	}
	return b, nil
}
