package log

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/codermaybe/ethguard/internal/jsonsafe"
)

func TestRawLogsSafetyBeforeShape(t *testing.T) {
	oversized := bytes.Repeat([]byte{' '}, int(jsonsafe.MaxBodyBytes)+1)
	copy(oversized[len(oversized)-4:], "null")
	for _, decoder := range []struct {
		name string
		run  func(json.RawMessage) error
	}{
		{"single", func(raw json.RawMessage) error { _, err := EncodeOne(raw); return err }},
		{"array", func(raw json.RawMessage) error { _, err := Decode(raw); return err }},
	} {
		t.Run(decoder.name, func(t *testing.T) {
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
					err := decoder.run(input.raw)
					if err == nil {
						t.Fatal("invalid log JSON accepted")
					}
					if input.cause != nil && !errors.Is(err, input.cause) {
						t.Fatalf("safety check must precede log shape: %v, want %v", err, input.cause)
					}
				})
			}
		})
	}
}

func TestDecodeLogsKeepsNullDistinctFromEmpty(t *testing.T) {
	for _, spelling := range []string{"null", "  null  ", "\tnull\n"} {
		if logs, err := Decode(json.RawMessage(spelling)); err == nil || logs != nil {
			t.Fatalf("null array (%q) must fail, got logs=%v err=%v", spelling, logs, err)
		}
	}
	logs, err := Decode(json.RawMessage(`[]`))
	if err != nil || logs == nil || len(logs) != 0 {
		t.Fatalf("empty array must stay an empty non-nil slice, got %v err=%v", logs, err)
	}
}

func TestSharedLogRejectsOriginalDuplicateDeclarations(t *testing.T) {
	raw := json.RawMessage(`{"address":"0x` + strings.Repeat("00", 20) + `","topics":[],"data":"0x","blockNumber":"0x1","transactionHash":"0x` + strings.Repeat("11", 32) + `","transactionIndex":"0x0","blockHash":"0x` + strings.Repeat("22", 32) + `","logIndex":"0x0","removed":false}`)
	if _, err := EncodeOne(raw); err != nil {
		t.Fatal(err)
	}
	// Equal duplicate values must also fail before a map erases their presence.
	duplicate := append([]byte(`{"removed":false,`), raw[1:]...)
	for _, tc := range []struct {
		name string
		run  func() error
	}{
		{"validate", func() error { return Validate(duplicate) }},
		{"object", func() error { _, err := EncodeOne(duplicate); return err }},
		{"list", func() error { _, err := Encode(append(append([]byte{'['}, duplicate...), ']')); return err }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := tc.run(); !errors.Is(err, jsonsafe.ErrDuplicateKey) {
				t.Fatalf("duplicate log declaration was erased before validation: %v", err)
			}
		})
	}
}
