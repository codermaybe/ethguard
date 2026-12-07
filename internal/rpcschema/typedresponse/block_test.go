package typedresponse_test

import (
	"bytes"
	"encoding/json"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/codermaybe/ethguard/ethapi"
	"github.com/codermaybe/ethguard/internal/jsonsafe"
	"github.com/codermaybe/ethguard/internal/rpcschema/codec"
	"github.com/codermaybe/ethguard/internal/rpcschema/response"
	"github.com/codermaybe/ethguard/internal/rpcschema/typedresponse"
)

func transactionFields(t *testing.T, kind string) map[string]json.RawMessage {
	t.Helper()
	raw, err := os.ReadFile("../response/testdata/canonical-block.json")
	if err != nil {
		t.Fatal(err)
	}
	var block map[string]json.RawMessage
	if err := json.Unmarshal(raw, &block); err != nil {
		t.Fatal(err)
	}
	var rows []map[string]json.RawMessage
	if err := json.Unmarshal(block["transactions"], &rows); err != nil {
		t.Fatal(err)
	}
	fields := rows[0]
	fields["type"] = json.RawMessage(`"` + kind + `"`)
	fields["input"] = json.RawMessage(`"\u0030x0001"`)
	fields["vendor"] = json.RawMessage(`{ "n":1e0,"text":"\u0061" }`)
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
		delete(fields, "gasPrice")
		if kind == "0x3" {
			fields["maxFeePerBlobGas"] = json.RawMessage(`"0x1"`)
			fields["blobVersionedHashes"] = json.RawMessage(`["0x` + strings.Repeat("1", 64) + `"]`)
		} else {
			fields["authorizationList"] = json.RawMessage(`[{"address":"0xABCDEF0000000000000000000000000000000000","chainId":"0x1","nonce":"0x0","r":"0x1","s":"0x1","yParity":"0x01","vendor":true}]`)
		}
	}
	if kind != "0x3" {
		fields["maxFeePerBlobGas"] = json.RawMessage(`{"crossBranch":"opaque"}`)
	}
	return fields
}

func orderedTransaction(t *testing.T, fields map[string]json.RawMessage, reverse bool) []byte {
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
	names = append(names, "type")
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

func marshalTransaction(t *testing.T, value ethapi.BlockTransaction) []byte {
	t.Helper()
	raw, err := codec.MarshalNoEscape(value)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestReadBlockTransactionMatchesStrictProjectedOracleAndOwnsValues(t *testing.T) {
	for _, kind := range []string{"0x0", "0x1", "0x2", "0x3", "0x4"} {
		t.Run(kind, func(t *testing.T) {
			for _, reverse := range []bool{false, true} {
				raw := orderedTransaction(t, transactionFields(t, kind), reverse)
				input, err := jsonsafe.Parse(raw)
				if err != nil {
					t.Fatal(err)
				}
				projected, err := response.ProjectBlockTransaction(input)
				if err != nil {
					t.Fatal("old projection", err)
				}
				want, err := ethapi.NewBlockTransaction(projected)
				if err != nil {
					t.Fatal("old typed", err)
				}
				got, err := typedresponse.ReadBlockTransaction(input)
				if err != nil {
					t.Fatal("checked typed", err)
				}
				if !reflect.DeepEqual(got, want) {
					t.Fatal("checked typed result differs from the strict projected constructor")
				}
				before := marshalTransaction(t, got)
				if !bytes.Equal(before, marshalTransaction(t, want)) || bytes.Contains(before, []byte("vendor")) || bytes.Contains(before, []byte("crossBranch")) {
					t.Fatal("checked construction changed official or undeclared content")
				}
				for i := range raw {
					raw[i] = ' '
				}
				if !bytes.Equal(marshalTransaction(t, got), before) {
					t.Fatal("typed transaction retained caller-owned source bytes")
				}
			}
		})
	}
}

func TestReadBlockTransactionRetainsCompleteShapeChecks(t *testing.T) {
	for _, tc := range []struct {
		name, field string
		value       json.RawMessage
		remove      bool
	}{
		{"missing input", "input", nil, true},
		{"null input", "input", json.RawMessage(`null`), false},
		{"odd DATA", "input", json.RawMessage(`"0xa"`), false},
		{"uppercase DATA", "input", json.RawMessage(`"0xAB"`), false},
		{"quantity leading zero", "nonce", json.RawMessage(`"0x00"`), false},
		{"invalid optional null", "v", json.RawMessage(`null`), false},
		{"unknown discriminator", "type", json.RawMessage(`"0x5"`), false},
		{"short access-list storage key", "accessList", json.RawMessage(`[{"address":"0xABCDEF0000000000000000000000000000000000","storageKeys":["0x00"]}]`), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fields := transactionFields(t, "0x2")
			if tc.remove {
				delete(fields, tc.field)
			} else {
				fields[tc.field] = tc.value
			}
			input, err := jsonsafe.Parse(orderedTransaction(t, fields, true))
			if err != nil {
				t.Fatal(err)
			}
			_, want := response.ProjectBlockTransaction(input)
			_, got := typedresponse.ReadBlockTransaction(input)
			if want == nil || got == nil || want.Error() != got.Error() {
				t.Fatalf("checked error=%v, existing projection=%v", got, want)
			}
		})
	}
}
