package header

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/codermaybe/ethguard/internal/jsonsafe"
)

func TestRawHeaderSafetyBeforeShape(t *testing.T) {
	oversized := bytes.Repeat([]byte{' '}, int(jsonsafe.MaxBodyBytes)+1)
	copy(oversized[len(oversized)-4:], "null")
	for _, input := range []struct {
		name  string
		raw   json.RawMessage
		cause error
	}{
		{"null", []byte("null"), nil},
		{"padded-null", []byte(" \t\r\nnull \n\r\t"), nil},
		{"vertical-tab", []byte("\vnull\v"), nil},
		{"nbsp", []byte("\u00a0null\u00a0"), nil},
		{"oversized-padded-null", oversized, jsonsafe.ErrTooLarge},
		{"empty", nil, nil},
		{"decoded-duplicate", []byte(`{"unknown":{"x":1,"\u0078":2}}`), jsonsafe.ErrDuplicateKey},
		{"too-deep", []byte(strings.Repeat("[", jsonsafe.MaxNestingDepth+1) + "0" + strings.Repeat("]", jsonsafe.MaxNestingDepth+1)), jsonsafe.ErrTooDeep},
	} {
		t.Run(input.name, func(t *testing.T) {
			prepared, err := Prepare(input.raw)
			if err == nil || prepared.Value != nil {
				t.Fatalf("invalid header accepted: %+v, %v", prepared.Value, err)
			}
			if input.cause != nil && !errors.Is(err, input.cause) {
				t.Fatalf("safety check must precede header shape: %v, want %v", err, input.cause)
			}
		})
	}
}

func TestSharedHeaderRejectsOriginalDuplicateHash(t *testing.T) {
	raw := testHeader(t)
	if _, err := Normalize(raw); err != nil {
		t.Fatal(err)
	}
	var fields map[string]json.RawMessage
	_ = json.Unmarshal(raw, &fields)
	// The repeated declaration is byte-for-byte equal. Map decoding would
	// erase even this ambiguity before the commitment checker could see it.
	duplicate := append(append([]byte(`{"hash":`), append(fields["hash"], ',')...), raw[1:]...)
	for _, tc := range []struct {
		name string
		run  func(json.RawMessage) error
	}{
		{"projection", func(raw json.RawMessage) error { _, err := Projection(raw); return err }},
		{"decode", func(raw json.RawMessage) error { _, err := Decode(raw); return err }},
		{"normalize", func(raw json.RawMessage) error { _, err := Normalize(raw); return err }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := tc.run(duplicate); !errors.Is(err, jsonsafe.ErrDuplicateKey) {
				t.Fatalf("duplicate hash was erased before validation: %v", err)
			}
		})
	}
}
