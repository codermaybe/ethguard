package response_test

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
	"github.com/codermaybe/ethguard/internal/rpcschema/response"
)

func parsed(t *testing.T, raw []byte) jsonsafe.Value {
	t.Helper()
	v, err := jsonsafe.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func transaction(t *testing.T) []byte {
	t.Helper()
	raw, err := os.ReadFile("../../ethobject/transaction/testdata/tx-one-mainnet-1559.json")
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestConcreteTransactionBoundaryDoesNotMergeOtherBranches(t *testing.T) {
	raw := transaction(t)
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		t.Fatal(err)
	}
	fields["maxFeePerBlobGas"] = json.RawMessage(`{"opaque": [1, 1.0, "\u0061"]}`)
	fields["FROM"] = json.RawMessage(`{"opaque":true}`)
	encoded, err := json.Marshal(fields)
	if err != nil {
		t.Fatal(err)
	}
	v := parsed(t, encoded)
	official, err := response.ProjectResult("eth_getTransactionByHash", v)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(official, []byte("maxFeePerBlobGas")) || bytes.Contains(official, []byte(`"FROM"`)) {
		t.Fatalf("cross-branch or alias entered official projection: %s", official)
	}
	if _, err := ethapi.NewGetTransactionByHashResult(official); err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	if err := response.WalkUnknown("eth_getTransactionByHash", v, func(path []string, value jsonsafe.Value) error {
		got[strings.Join(path, "/")] = string(value.Raw())
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got["maxFeePerBlobGas"] == "" || got["FROM"] != `{"opaque":true}` {
		t.Fatalf("unknown=%v", got)
	}
	delete(fields, "from")
	encoded, _ = json.Marshal(fields)
	if _, err := response.ProjectResult("eth_getTransactionByHash", parsed(t, encoded)); err == nil {
		t.Fatal("wrong-case alias supplied missing required field")
	}
	fields["from"] = json.RawMessage(`"0x0000000000000000000000000000000000000001"`)
	fields["type"] = json.RawMessage(`"0x3"`)
	encoded, _ = json.Marshal(fields)
	if _, err := response.ProjectResult("eth_getTransactionByHash", parsed(t, encoded)); err == nil {
		t.Fatal("malformed current-branch official blob fields became unknown")
	}
}

func TestConcreteTransactionShapeIgnoresObjectMemberOrder(t *testing.T) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(transaction(t), &fields); err != nil {
		t.Fatal(err)
	}
	fields["maxFeePerBlobGas"] = json.RawMessage(`{ "opaque": [1,1.0,"\u0061"] }`)
	fields["vendor"] = json.RawMessage(`[ {"n":1e0}, true ]`)
	names := make([]string, 0, len(fields))
	for name := range fields {
		if name != "type" {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	reversed := slices.Clone(names)
	slices.Reverse(reversed)
	orders := [][]string{
		append([]string{"type"}, names...),
		append(slices.Clone(names), "type"),
		append(reversed, "type"),
	}
	var firstOfficial json.RawMessage
	for i, order := range orders {
		var raw bytes.Buffer
		raw.WriteByte('{')
		for j, name := range order {
			if j > 0 {
				raw.WriteByte(',')
			}
			key, err := json.Marshal(name)
			if err != nil {
				t.Fatal(err)
			}
			raw.Write(key)
			raw.WriteByte(':')
			raw.Write(fields[name])
		}
		raw.WriteByte('}')
		value := parsed(t, raw.Bytes())
		if err := response.ValidateResult("eth_getTransactionByHash", value); err != nil {
			t.Fatalf("order %d rejected: %v", i, err)
		}
		official, err := response.ProjectResult("eth_getTransactionByHash", value)
		if err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			firstOfficial = official
		} else if !bytes.Equal(official, firstOfficial) {
			t.Fatalf("order %d changed the official result", i)
		}
		typed, err := ethapi.NewGetTransactionByHashResult(official)
		if err != nil || typed.Signed1559Transaction == nil {
			t.Fatalf("order %d selected a different transaction branch: %v", i, err)
		}
		unknown := map[string]string{}
		if err := response.WalkUnknown("eth_getTransactionByHash", value, func(path []string, child jsonsafe.Value) error {
			unknown[strings.Join(path, "/")] = string(child.Raw())
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		want := map[string]string{"maxFeePerBlobGas": string(fields["maxFeePerBlobGas"]), "vendor": string(fields["vendor"])}
		if !reflect.DeepEqual(unknown, want) {
			t.Fatalf("order %d changed unknown values: %v", i, unknown)
		}
	}
}

func TestUnknownValuesRetainTokenSpellingAndStopAtMember(t *testing.T) {
	const raw = `{"accessList":[{"address":"0x0000000000000000000000000000000000000001","storageKeys":[],"a/b~c":  { "n":1e0,"s":"\u0061", "a":[ 1,2 ] } }],"vendor": [ 1, {"x":2} ]}`
	v := parsed(t, []byte(raw))
	official, err := response.ProjectResult("eth_createAccessList", v)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ethapi.NewCreateAccessListResult(official); err != nil {
		t.Fatal(err)
	}
	var paths [][]string
	var values []string
	if err := response.WalkUnknown("eth_createAccessList", v, func(path []string, value jsonsafe.Value) error {
		paths = append(paths, append([]string(nil), path...))
		values = append(values, string(value.Raw()))
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	wantPaths := [][]string{{"vendor"}, {"accessList", "0", "a/b~c"}}
	wantValues := []string{`[ 1, {"x":2} ]`, `{ "n":1e0,"s":"\u0061", "a":[ 1,2 ] }`}
	if !reflect.DeepEqual(paths, wantPaths) || !reflect.DeepEqual(values, wantValues) {
		t.Fatalf("paths=%v values=%q", paths, values)
	}
	if _, err := ethapi.NewCreateAccessListResult([]byte(raw)); err == nil {
		t.Fatal("public closed constructor accepted raw unknown members")
	}
	before := bytes.Clone(official)
	for i := range v.Raw() {
		v.Raw()[i] = ' '
	}
	if !bytes.Equal(official, before) {
		t.Fatal("projection borrows source bytes")
	}
}

func TestGeneratedProjectionDoesNotRepairOfficialValues(t *testing.T) {
	for _, raw := range []string{
		`{"accessList":[],"gasUsed":"0x01"}`,
		`{"accessList":[],"gasUsed":null}`,
		`{"accessList":null}`,
		`{"accessList":[{"address":"0X0000000000000000000000000000000000000001","storageKeys":[]}]}`,
	} {
		value := parsed(t, []byte(raw))
		if err := response.ValidateResult("eth_createAccessList", value); err == nil {
			t.Fatalf("accepted invalid official value %s", raw)
		}
		if _, err := response.ProjectResult("eth_createAccessList", value); err == nil {
			t.Fatalf("repaired invalid official value %s", raw)
		}
	}
	for _, raw := range []string{`null`, `[]`} {
		if _, err := response.ProjectResult("eth_getTransactionByHash", parsed(t, []byte(raw))); (err == nil) != (raw == "null") {
			t.Fatalf("nullable root raw=%s err=%v", raw, err)
		}
	}
	if _, err := response.ProjectResult("eth_getLogs", parsed(t, []byte(`[]`))); err != nil {
		t.Fatal(err)
	}
}

func TestPinnedTransactionRepresentationAfterBranchSelection(t *testing.T) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(transaction(t), &fields); err != nil {
		t.Fatal(err)
	}
	fields["from"] = json.RawMessage(`"0xABcdEF0000000000000000000000000000000000"`)
	fields["yParity"] = json.RawMessage(`"0x01"`)
	raw, _ := json.Marshal(fields)
	v, err := ethapi.NewGetTransactionByHashResult(raw)
	if err != nil {
		t.Fatal(err)
	}
	if v.Signed1559Transaction == nil || string(v.Signed1559Transaction.From) != "0xabcdef0000000000000000000000000000000000" || string(v.Signed1559Transaction.YParity) != "0x1" {
		t.Fatalf("selected representation=%+v", v.Signed1559Transaction)
	}
}

func TestGeneratedMethodCapabilityAndPrefixBounds(t *testing.T) {
	if !response.HasResult("eth_getBlockByHash") || response.HasResult("vendor_unknown") {
		t.Fatal("wrong method capability")
	}
	if err := response.ValidateResult("vendor_unknown", parsed(t, []byte(`null`))); err == nil {
		t.Fatal("unknown method has a generated validator")
	}
	global, err := response.MaxResultPrefixBytes(7)
	if err != nil || global <= 0 {
		t.Fatalf("global=%d err=%v", global, err)
	}
	for _, method := range []string{"eth_getBlockByHash", "eth_getLogs", "eth_getTransactionByHash", "eth_createAccessList"} {
		bound, err := response.MaxOfficialPrefixBytes(method, 7)
		if err != nil || bound > global {
			t.Fatalf("method=%s bound=%d err=%v", method, bound, err)
		}
	}
	if _, err := response.MaxOfficialPrefixBytes("vendor_unknown", 7); err == nil {
		t.Fatal("unknown method has prefix bound")
	}
	if _, err := response.MaxResultPrefixBytes(0); err == nil {
		t.Fatal("zero index width accepted")
	}
	if _, err := response.MaxResultPrefixBytes(int(^uint(0) >> 1)); err == nil {
		t.Fatal("overflowing prefix bound accepted")
	}
}
