package rpcwire

import (
	"encoding/json"
	"fmt"
)

// diagnosticValueBytes limits the input copied into one malformed-field
// summary. Valid provider message and data are not diagnostics and never pass
// through this limit. Slice before formatting so truncation itself cannot
// allocate another copy of the complete untrusted value.
const diagnosticValueBytes = 256

func diagnosticValue(raw []byte) string {
	if len(raw) <= diagnosticValueBytes {
		return string(raw)
	}
	return fmt.Sprintf("%s... (%d bytes)", raw[:diagnosticValueBytes], len(raw))
}

func diagnosticJSONError(err error) error {
	// UnmarshalTypeError.Value can contain an entire numeric literal. Its
	// Error method would copy that literal again before a post-format cap.
	// The codec's target types and field paths are fixed; only Value needs
	// bounding. SyntaxError messages identify syntax, not full input values.
	if typed, ok := err.(*json.UnmarshalTypeError); ok && len(typed.Value) > diagnosticValueBytes { //nolint:errorlint // The local JSON decoder returns this direct error; do not traverse or discard an arbitrary wrapper chain.
		bounded := *typed
		bounded.Value = fmt.Sprintf("%s... (%d bytes)", typed.Value[:diagnosticValueBytes], len(typed.Value))
		return &bounded
	}
	return err
}
