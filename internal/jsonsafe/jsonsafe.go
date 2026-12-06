// Package jsonsafe validates JSON inputs before they reach method-specific
// admission or typed projection. It deliberately has no knowledge of RPC
// methods or Ethereum types.
package jsonsafe

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
)

const (
	// MaxBodyBytes bounds both wire reads and in-memory response validation.
	MaxBodyBytes    int64 = 32 << 20
	MaxNestingDepth       = 32
	MaxObjectKeys         = 4096
	// MaxValues bounds containers and scalars across the complete document,
	// including opaque unknown fields. Member names are not separate values.
	MaxValues = 1 << 20
)

var (
	ErrTooLarge      = errors.New("jsonsafe: body too large")
	ErrTooDeep       = errors.New("jsonsafe: nesting depth exceeded")
	ErrDuplicateKey  = errors.New("jsonsafe: duplicate object key")
	ErrTooManyKeys   = errors.New("jsonsafe: object key limit exceeded")
	ErrTooManyValues = errors.New("jsonsafe: document value limit exceeded")
	ErrTrailingData  = errors.New("jsonsafe: trailing data")
)

// Validate checks one complete JSON value against the resource and syntax
// limits. It does not retain a decoded representation.
func Validate(raw []byte) error {
	if err := validateSyntax(raw); err != nil {
		return err
	}
	remaining := MaxValues
	return validateValueLimits(valueView(bytes.TrimSpace(raw)), 0, &remaining)
}

// ValidateParams checks a complete request parameter metadata array. The array
// itself is not an application value or nesting level; its elements share one
// value budget and each starts at application depth zero. This exception is
// only for request metadata, never for response arrays or nested request arrays.
func ValidateParams(raw []byte) error {
	if err := validateSyntax(raw); err != nil {
		return err
	}
	remaining := MaxValues
	return valueView(bytes.TrimSpace(raw)).Elements(func(_ int, value Value) error {
		return validateValueLimits(value, 0, &remaining)
	})
}

func validateSyntax(raw []byte) error {
	if int64(len(raw)) > MaxBodyBytes {
		return ErrTooLarge
	}
	// The standard library owns syntax. Valid input only needs borrowed spans
	// and per-object key sets, never a decoded application value tree.
	if json.Valid(raw) {
		return nil
	}
	if len(bytes.Trim(raw, " \t\r\n")) == 0 {
		return io.EOF
	}
	// Unmarshal checks the complete syntax before invoking the receiver. Unlike
	// Decoder.Token, it never grows a read buffer or decodes a large string just
	// to discover an invalid suffix. Syntax errors deliberately precede key and
	// depth checks on malformed documents; those constraints apply to valid JSON.
	var discarded discardedJSON
	err := json.Unmarshal(raw, &discarded)
	var syntax *json.SyntaxError
	if errors.As(err, &syntax) && syntax.Offset > 0 && syntax.Offset <= int64(len(raw)) &&
		strings.HasSuffix(syntax.Error(), "after top-level value") && json.Valid(raw[:syntax.Offset-1]) {
		// The scanner's context distinguishes trailing input from an unfinished
		// number such as 1e: that error's prefix can also be a complete JSON value.
		return fmt.Errorf("%w: %w", ErrTrailingData, err)
	}
	return err
}

// discardedJSON provides a syntax-only standard-library destination. It owns
// no decoded content and cannot retain the input even if handed valid JSON.
type discardedJSON struct{}

func (*discardedJSON) UnmarshalJSON([]byte) error { return nil }

// Decode validates raw and then decodes it into dst. The second decode is
// intentional: the standard library's type handling remains authoritative,
// while this package owns only input limits and duplicate-key detection.
func Decode(raw []byte, dst any) error {
	if err := Validate(raw); err != nil {
		return err
	}
	return json.Unmarshal(raw, dst)
}
