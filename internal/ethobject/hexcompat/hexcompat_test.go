package hexcompat

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/codermaybe/ethguard/ethapi"
)

func TestTransactionUsesSelectedBranchForHexByte(t *testing.T) {
	for _, tc := range []struct {
		kind, value, want string
	}{
		{"0X0", "0X01", "0x01"}, // legacy v is QUANTITY; never repair its width
		{"0X1", "0X00", "0x0"},
		{"0X2", "0X01", "0x1"},
		{"0X3", "0X00", "0x0"},
		{"0X4", "0X01", "0x1"},
		{"0X2", "0X000", "0x000"}, // invalid HexByte width remains invalid
	} {
		t.Run(tc.kind+"/"+tc.value, func(t *testing.T) {
			got, err := Transaction(json.RawMessage(`{"type":"` + tc.kind + `","v":"` + tc.value + `","input":"0XAB00","gas":"0X01","vendor":{"v":"0X00"}}`))
			if err != nil {
				t.Fatal(err)
			}
			want := `{"gas":"0x01","input":"0xab00","type":"` + strings.ToLower(tc.kind) + `","v":"` + tc.want + `","vendor":{"v":"0X00"}}`
			if string(got) != want {
				t.Fatalf("unexpected branch compatibility:\n got %s\nwant %s", got, want)
			}
			if _, err := ethapi.NewQuantity(json.RawMessage(`"0x01"`)); err == nil {
				t.Fatal("leading-zero quantity became accepted")
			}
		})
	}
	for _, raw := range []string{`{"v":"0X00"}`, `{"type":"0X9","v":"0X00"}`, `{"type":2,"v":"0X00"}`} {
		got, err := Transaction(json.RawMessage(raw))
		if err != nil || string(got) != raw {
			t.Fatalf("unknown/malformed discriminator was rewritten: %s: %v", got, err)
		}
	}
}

func TestTransactionInputPreservesUnchangedNestedSpelling(t *testing.T) {
	raw := json.RawMessage(` { "type":"0x2", "accessList":[ {"storageKeys":["0xab"],"vendor":"0XAB"} ], "gas":"0x01" } `)
	before := bytes.Clone(raw)
	got, err := Transaction(raw)
	if err != nil || !bytes.Equal(got, before) || !bytes.Equal(raw, before) {
		t.Fatalf("unchanged transaction was rewritten: %s, %v", got, err)
	}
}

func TestTransactionInputRejectsUnsafeJSON(t *testing.T) {
	for _, raw := range []string{`{"vendor":1,"vendor":2}`, `{"vendor":{"gas":1,"gas":2}}`, `{"vendor":`} {
		if _, err := Transaction(json.RawMessage(raw)); err == nil {
			t.Fatalf("unsafe JSON reached input normalization: %s", raw)
		}
	}
}

func TestTransactionInputNormalizesDeclaredNestedFields(t *testing.T) {
	raw := json.RawMessage(`{"type":"0X2","accessList":[{"address":"0XABCDEF0000000000000000000000000000000000","storageKeys":["0XAB"],"vendor":{"address":"0XAB"}},null],"vendor":{"storageKeys":["0XAB"]}}`)
	before := bytes.Clone(raw)
	got, err := Transaction(raw)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"accessList":[{"address":"0xabcdef0000000000000000000000000000000000","storageKeys":["0xab"],"vendor":{"address":"0XAB"}},null],"type":"0x2","vendor":{"storageKeys":["0XAB"]}}`
	if string(got) != want {
		t.Fatalf("nested input = %s, want %s", got, want)
	}
	if !bytes.Equal(raw, before) {
		t.Fatal("input bytes were mutated")
	}
}
