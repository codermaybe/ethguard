package response_test

import (
	"bytes"
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/codermaybe/ethguard/ethapi"
	"github.com/codermaybe/ethguard/internal/jsonsafe"
	"github.com/codermaybe/ethguard/internal/rpcschema/codec"
	"github.com/codermaybe/ethguard/internal/rpcschema/response"
)

func canonicalFixture(t *testing.T) (map[string]json.RawMessage, map[string]json.RawMessage) {
	t.Helper()
	raw, err := os.ReadFile("testdata/canonical-block.json")
	if err != nil {
		t.Fatal(err)
	}
	var block map[string]json.RawMessage
	if err := json.Unmarshal(raw, &block); err != nil {
		t.Fatal(err)
	}
	var transactions []map[string]json.RawMessage
	if err := json.Unmarshal(block["transactions"], &transactions); err != nil {
		t.Fatal(err)
	}
	return block, transactions[0]
}

func orderedCanonicalObject(t *testing.T, fields map[string]json.RawMessage, reverse bool) []byte {
	t.Helper()
	names := make([]string, 0, len(fields))
	for name := range fields {
		if name != "type" {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	if reverse {
		slices.Reverse(names)
	}
	if _, ok := fields["type"]; ok {
		names = append(names, "type")
	}
	var out bytes.Buffer
	out.WriteByte('{')
	for i, name := range names {
		if i != 0 {
			out.WriteByte(',')
		}
		key, err := json.Marshal(name)
		if err != nil {
			t.Fatal(err)
		}
		out.Write(key)
		out.WriteByte(':')
		out.Write(fields[name])
	}
	out.WriteByte('}')
	return out.Bytes()
}

func canonicalTransactionFields(t *testing.T, kind string) map[string]json.RawMessage {
	t.Helper()
	_, fields := canonicalFixture(t)
	fields["type"] = json.RawMessage(`"` + kind + `"`)
	fields["vendor"] = json.RawMessage(`{ "n":1e0,"text":"\u0061", "array":[1, 2] }`)
	switch kind {
	case "0x0":
		delete(fields, "accessList")
		delete(fields, "maxFeePerGas")
		delete(fields, "maxPriorityFeePerGas")
		delete(fields, "yParity")
		fields["v"] = json.RawMessage(`"0x1b"`)
	case "0x1":
		delete(fields, "maxFeePerGas")
		delete(fields, "maxPriorityFeePerGas")
	case "0x3", "0x4":
		fields["to"] = fields["from"]
		delete(fields, "gasPrice") // These branches make gasPrice optional.
		if kind == "0x3" {
			fields["maxFeePerBlobGas"] = json.RawMessage(`"0x1"`)
			fields["blobVersionedHashes"] = json.RawMessage(`["0x` + strings.Repeat("1", 64) + `"]`)
		} else {
			fields["authorizationList"] = json.RawMessage(`[{"address":"0xABCDEF0000000000000000000000000000000000","chainId":"0x1","nonce":"0x0","r":"0x1","s":"0x1","yParity":"0x01"}]`)
		}
	}
	if kind != "0x3" {
		fields["maxFeePerBlobGas"] = json.RawMessage(`{"crossBranch":"opaque"}`)
	}
	return fields
}

func assertTransactionOracle(t *testing.T, raw []byte) []byte {
	t.Helper()
	input := parsed(t, raw)
	// Independently require the pre-change Project + typed + encoder path
	// to succeed. Two rejected inputs are not a successful differential.
	projected, err := response.ProjectBlockTransaction(input)
	if err != nil {
		t.Fatal(err)
	}
	typed, err := ethapi.NewBlockTransaction(projected)
	if err != nil {
		t.Fatal(err)
	}
	want, err := codec.MarshalNoEscape(typed)
	if err != nil {
		t.Fatal(err)
	}
	got, err := response.CanonicalBlockTransaction(input)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("canonical transaction differs:\n got %s\nwant %s", got, want)
	}
	if len(got) != cap(got) {
		t.Fatalf("canonical result retained spare capacity: len=%d cap=%d", len(got), cap(got))
	}
	return got
}

func TestCanonicalBlockTransactionTypedOracle(t *testing.T) {
	for _, kind := range []string{"0x0", "0x1", "0x2", "0x3", "0x4"} {
		t.Run(kind, func(t *testing.T) {
			fields := canonicalTransactionFields(t, kind)
			for _, reverse := range []bool{false, true} {
				fields["input"] = json.RawMessage(`"\u0030x0001"`)
				raw := orderedCanonicalObject(t, fields, reverse)
				got := assertTransactionOracle(t, raw)
				if !bytes.Contains(got, []byte(`"input":"0x0001"`)) || bytes.Contains(got, []byte("vendor")) {
					t.Fatal("DATA content or unknown boundary changed")
				}
				if kind != "0x0" && !bytes.Contains(got, []byte(`"yParity":"0x1"`)) {
					t.Fatal("HexByte representation was not applied")
				}
				if !bytes.Contains(got, []byte(`"from":"0xabcdef0000000000000000000000000000000000"`)) {
					t.Fatal("Address representation was not applied")
				}
				want := bytes.Clone(got)
				for i := range raw {
					raw[i] = ' '
				}
				if !bytes.Equal(got, want) {
					t.Fatal("canonical output borrows input")
				}
				got[0] = '['
				if bytes.Equal(got, assertTransactionOracle(t, orderedCanonicalObject(t, fields, reverse))) {
					t.Fatal("canonical outputs alias each other")
				}
			}
		})
	}
}

func TestCanonicalBlockTypedOracle(t *testing.T) {
	block, _ := canonicalFixture(t)
	var transactions []json.RawMessage
	for _, kind := range []string{"0x0", "0x1", "0x2", "0x3", "0x4"} {
		transactions = append(transactions, orderedCanonicalObject(t, canonicalTransactionFields(t, kind), true))
	}
	objects, err := json.Marshal(transactions)
	if err != nil {
		t.Fatal(err)
	}
	for _, rows := range []json.RawMessage{objects, json.RawMessage(`[]`), json.RawMessage(`["0x` + strings.Repeat("0", 64) + `"]`)} {
		block["transactions"] = rows
		block["vendor"] = json.RawMessage(`{ "keep": [1.0,1e0,"\u0061"] }`)
		block["withdrawals"] = json.RawMessage(`[{"index":"0x0","validatorIndex":"0x1","address":"0xABCDEF0000000000000000000000000000000000","amount":"0x1","vendor":true}]`)
		for _, reverse := range []bool{false, true} {
			raw := orderedCanonicalObject(t, block, reverse)
			input := parsed(t, raw)
			projected, err := response.ProjectBlock(input)
			if err != nil {
				t.Fatal(err)
			}
			typed, err := ethapi.NewBlock(projected)
			if err != nil {
				t.Fatal(err)
			}
			want, err := codec.MarshalNoEscape(typed)
			if err != nil {
				t.Fatal(err)
			}
			got, err := response.CanonicalBlock(input)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(got, want) {
				t.Fatalf("canonical block differs:\n got %s\nwant %s", got, want)
			}
			if len(got) != cap(got) {
				t.Fatal("canonical block retained spare capacity")
			}
			if bytes.Contains(got, []byte("vendor")) {
				t.Fatal("unknown member entered canonical block")
			}
			want = bytes.Clone(got)
			for i := range raw {
				raw[i] = ' '
			}
			if !bytes.Equal(got, want) {
				t.Fatal("block output aliases input")
			}
		}
	}
}

func TestCanonicalStrictBoundaryAndProjectSpelling(t *testing.T) {
	for _, tc := range []struct {
		name, field string
		value       json.RawMessage
		remove      bool
	}{
		{"missing", "input", nil, true}, {"null", "input", json.RawMessage(`null`), false},
		{"odd DATA", "input", json.RawMessage(`"0xa"`), false}, {"uppercase DATA", "input", json.RawMessage(`"0xAB"`), false},
		{"quantity zero", "nonce", json.RawMessage(`"0x00"`), false}, {"prefix", "from", json.RawMessage(`"0X` + strings.Repeat("0", 40) + `"`), false},
		{"last discriminator", "type", json.RawMessage(`"0x5"`), false}, {"optional null", "v", json.RawMessage(`null`), false},
		{"short access-list storage key", "accessList", json.RawMessage(`[{"address":"0xABCDEF0000000000000000000000000000000000","storageKeys":["0x00"]}]`), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fields := canonicalTransactionFields(t, "0x2")
			if tc.remove {
				delete(fields, tc.field)
			} else {
				fields[tc.field] = tc.value
			}
			input := parsed(t, orderedCanonicalObject(t, fields, true))
			_, want := response.ProjectBlockTransaction(input)
			_, got := response.CanonicalBlockTransaction(input)
			if want == nil || got == nil || got.Error() != want.Error() {
				t.Fatalf("canonical diagnostic=%v; existing=%v", got, want)
			}
		})
	}
	fields := canonicalTransactionFields(t, "0x2")
	fields["input"] = json.RawMessage(`"\u0030x0001"`)
	input := parsed(t, orderedCanonicalObject(t, fields, true))
	projected, err := response.ProjectBlockTransaction(input)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(projected, []byte(`"\u0030x0001"`)) {
		t.Fatal("Project stopped preserving leaf spelling")
	}
	before := bytes.Clone(input.Raw())
	if _, err := response.CanonicalBlockTransaction(input); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(input.Raw(), before) {
		t.Fatal("canonical writer modified its input")
	}
	for _, raw := range [][]byte{[]byte(`{"input":0,"input":1}`), []byte(`{"unknown":{"a":1,"\u0061":2}}`), []byte(`{} false`)} {
		if _, err := jsonsafe.Parse(raw); err == nil {
			t.Fatalf("unsafe view admitted: %s", raw)
		}
	}
}
