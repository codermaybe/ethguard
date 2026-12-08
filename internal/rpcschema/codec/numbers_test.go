package codec_test

import (
	"encoding/json"
	"testing"

	"github.com/codermaybe/ethguard/ethapi"
	"github.com/codermaybe/ethguard/internal/rpcschema/codec"
)

func TestHexByteCompatibilityUsesStandardScalar(t *testing.T) {
	tests := []struct {
		name  string
		input string
		want  string
	}{
		{name: "zero", input: `"0x0"`, want: "0x0"},
		{name: "padded zero", input: `"0x00"`, want: "0x0"},
		{name: "single digit", input: `"0x4"`, want: "0x4"},
		{name: "padded digit", input: `"0x04"`, want: "0x4"},
		{name: "uppercase digit", input: `"0xA"`, want: "0xa"},
		{name: "mixed case", input: `"0xaF"`, want: "0xaf"},
		{name: "maximum", input: `"0xFF"`, want: "0xff"},
		{name: "JSON whitespace", input: " \n\t\"0x10\"\r ", want: "0x10"},
		{name: "JSON escape", input: `"0\u00784A"`, want: "0x4a"},
		{name: "empty input", input: ""},
		{name: "null", input: `null`},
		{name: "number", input: `12`},
		{name: "boolean", input: `true`},
		{name: "array", input: `["0x1"]`},
		{name: "object", input: `{}`},
		{name: "empty string", input: `""`},
		{name: "no digits", input: `"0x"`},
		{name: "no prefix", input: `"ff"`},
		{name: "uppercase prefix", input: `"0Xff"`, want: "0xff"},
		{name: "uppercase prefix overflow", input: `"0X100"`},
		{name: "uppercase prefix invalid digit", input: `"0Xg1"`},
		{name: "three digits", input: `"0x100"`},
		{name: "three zero digits", input: `"0x000"`},
		{name: "plus sign", input: `"0x+1"`},
		{name: "minus sign", input: `"0x-1"`},
		{name: "invalid digit", input: `"0xg1"`},
		{name: "internal whitespace", input: `"0x 1"`},
		{name: "unterminated string", input: `"0x1`},
		{name: "second JSON value", input: `"0x1" null`},
		{name: "adjacent JSON value", input: `"0x1""0x2"`},
		{name: "malformed trailing input", input: `"0x1" garbage`},
		{name: "trailing punctuation", input: `"0x1",`},
		{name: "non JSON whitespace", input: "\v\"0x1\""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			value, err := ethapi.NewHexByte(codec.FoldHexSpelling(json.RawMessage(tt.input)))
			got := string(value)
			if tt.want == "" {
				if err == nil {
					t.Fatalf("hex byte compatibility(%q) = %q, want an error", tt.input, got)
				}
				return
			}
			if err != nil || got != tt.want {
				t.Fatalf("hex byte compatibility(%q) = %q, %v; want %q, nil", tt.input, got, err, tt.want)
			}
		})
	}
}
