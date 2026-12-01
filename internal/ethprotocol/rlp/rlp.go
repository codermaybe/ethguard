// Package rlp adapts the fixed geth RLP primitive to byte strings and lists.
// Protocol field order, integer widths and acceptance policy belong to callers.
// No geth model, reflection-based struct codec or JSON decoder is exposed.
package rlp

import (
	"bytes"
	"errors"
	"fmt"
	"math/big"

	gethrlp "github.com/ethereum/go-ethereum/rlp"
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
	out := gethrlp.NewEncoderBuffer(nil)
	out.WriteBytes(value)
	result := out.ToBytes()
	_ = out.Flush() // A nil destination only releases the encoder buffer.
	return result
}

// EncodeUint64 encodes a nonnegative integer in its shortest representation.
func EncodeUint64(value uint64) []byte { return gethrlp.AppendUint64(nil, value) }

// EncodeBig treats nil as zero. Negative values panic: callers validate
// untrusted integers before using the private protocol encoder.
func EncodeBig(value *big.Int) []byte {
	if value == nil {
		return EncodeUint64(0)
	}
	if value.Sign() < 0 {
		panic("rlp: cannot encode a negative integer")
	}
	out := gethrlp.NewEncoderBuffer(nil)
	out.WriteBigInt(value)
	result := out.ToBytes()
	_ = out.Flush()
	return result
}

// EncodeList wraps already encoded items, without re-encoding or validating
// them. Only the protocol codec chooses their order and representation.
func EncodeList(items ...[]byte) []byte {
	out := gethrlp.NewEncoderBuffer(nil)
	list := out.List()
	for _, item := range items {
		_, _ = out.Write(item)
	}
	out.ListEnd(list)
	result := out.ToBytes()
	_ = out.Flush()
	return result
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
	kind, content, rest, err := gethrlp.Split(input)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	if kind == gethrlp.List {
		if depth >= MaxDepth {
			return nil, fmt.Errorf("%w: nesting exceeds %d", ErrLimit, MaxDepth)
		}
		for len(content) != 0 {
			content, err = validate(content, depth+1)
			if err != nil {
				return nil, err
			}
		}
	}
	return rest, nil
}

// List returns direct children, preserving their validated encoding.
func (v Value) List() ([]Value, error) {
	content, _, err := gethrlp.SplitList(v.raw)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	count, err := gethrlp.CountValues(content)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	result := make([]Value, 0, count)
	for len(content) != 0 {
		_, _, rest, err := gethrlp.Split(content)
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrInvalid, err)
		}
		end := len(content) - len(rest)
		result = append(result, Value{raw: content[:end:end]})
		content = rest
	}
	return result, nil
}

func (v Value) Bytes() ([]byte, error) {
	content, _, err := gethrlp.SplitString(v.raw)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	return bytes.Clone(content), nil
}

func (v Value) Uint64() (uint64, error) {
	value, _, err := gethrlp.SplitUint64(v.raw)
	if err != nil {
		return 0, fmt.Errorf("%w: %v", ErrInvalid, err)
	}
	return value, nil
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
	b, _, err := gethrlp.SplitString(v.raw)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalid, err)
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
