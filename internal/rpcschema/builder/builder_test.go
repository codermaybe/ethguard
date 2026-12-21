package builder

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/codermaybe/ethguard/internal/rpcschema"
)

func TestBuildSelectedPreservesSourceBytesAndScope(t *testing.T) {
	const result = `{"x-extra":{"z":1.2300,"a":false},"type":"number"}`
	const first = `{"type":"number","minimum":0.30000000000000001}`
	const second = `{"type":"string"}`
	const params = `[{"name":"z","summary":"keep","schema":` + first + `},{"name":"a","required":false,"x-extra":42,"schema":` + second + `}]`
	source := []byte(`{"methods":[
		{"name":"net_z","params":[],"result":{"schema":` + result + `}},
		{"name":"eth_a","params":` + params + `,"result":{"schema":true}}
	]}`)
	manifest := rpcschema.Manifest{
		FormatVersion: 1, ResultMethods: []string{"net_z"},
		RequestInventoryPrefixes: []string{"eth_"}, DefaultExclusionReason: "fixture",
	}
	got, err := BuildSelected(source, "pin", manifest)
	if err != nil {
		t.Fatal(err)
	}
	check := func(label string, raw []byte, want string) {
		t.Helper()
		var buf bytes.Buffer
		if err := json.Indent(&buf, []byte(want), "", " "); err != nil {
			t.Fatal(err)
		}
		buf.WriteByte('\n')
		if !bytes.Equal(raw, buf.Bytes()) {
			t.Fatalf("%s = %s, want %s", label, raw, buf.Bytes())
		}
	}
	check("methods", got.Methods, `{"version":"pin","results":{"net_z":`+result+`}}`)
	check("requests", got.Requests, `{"version":"pin","requests":{"eth_a":`+params+`}}`)
	sum := func(compact string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(compact))) }
	check("inventory", got.Inventory, fmt.Sprintf(`{"version":"pin","methods":[
		{"name":"eth_a","openrpcPointer":"/methods/1","parameterDescriptorsSHA256":%q,
		 "resultSchemaSHA256":%q,"parameterCount":2,"parameterSchemaSHA256":[%q,%q]},
		{"name":"net_z","openrpcPointer":"/methods/0","parameterDescriptorsSHA256":%q,
		 "resultSchemaSHA256":%q,"parameterCount":0,"parameterSchemaSHA256":[]}
	]}`, sum(params), sum("true"), sum(first), sum(second), sum("[]"), sum(result)))
}

func TestBuildSelectedRejectsIncompleteInventoryAtomically(t *testing.T) {
	manifest := rpcschema.Manifest{
		FormatVersion: 1, ResultMethods: []string{"eth_x"},
		RequestInventoryPrefixes: []string{"eth_"}, DefaultExclusionReason: "fixture",
	}
	source := []byte(`{"methods":[
		{"name":"eth_x","params":[],"result":{"schema":true}},
		{"name":"debug_x","params":[{"name":"missingSchema"}],"result":{"schema":true}}
	]}`)
	got, err := BuildSelected(source, "pin", manifest)
	if err == nil || !strings.Contains(err.Error(), "debug_x param:") {
		t.Fatalf("unexpected inventory error: %v", err)
	}
	if got.Methods != nil || got.Requests != nil || got.Inventory != nil {
		t.Fatal("returned partial artifacts despite incomplete inventory")
	}
}

func TestStandaloneBuildersIgnoreUnrelatedFields(t *testing.T) {
	results, err := Build([]byte(`{"methods":[{"name":"eth_x","params":{},"result":{"schema":true}}]}`), "pin", []string{"eth_x"})
	if err != nil || !bytes.Contains(results, []byte(`"eth_x": true`)) {
		t.Fatalf("result selection: %s, %v", results, err)
	}
	requests, err := BuildRequests([]byte(`{"methods":[{"name":"eth_x","params":[{"name":"x"}],"result":false}]}`), "pin", "eth_")
	if err != nil || !bytes.Contains(requests, []byte(`"name": "x"`)) {
		t.Fatalf("request selection: %s, %v", requests, err)
	}
}

func TestBuildSelectsSortedOfficialResultSchemas(t *testing.T) {
	openRPC := []byte(`{"methods":[{"name":"eth_z","result":{"schema":{"type":"string"}}},{"name":"eth_a","result":{"schema":{"type":"array","items":{"type":"number"}}}}]}`)
	bundle, err := Build(openRPC, "v2", []string{"eth_z", "eth_a"})
	if err != nil {
		t.Fatal(err)
	}
	var decoded struct {
		Version string                     `json:"version"`
		Results map[string]json.RawMessage `json:"results"`
	}
	if err := json.Unmarshal(bundle, &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded.Version != "v2" || len(decoded.Results) != 2 {
		t.Fatalf("bundle = %s", bundle)
	}
	var schema map[string]any
	if err := json.Unmarshal(decoded.Results["eth_a"], &schema); err != nil {
		t.Fatal(err)
	}
	if schema["type"] != "array" {
		t.Fatalf("eth_a schema = %s", decoded.Results["eth_a"])
	}
}

func TestBuildRejectsMissingSchemaAndDuplicateMethod(t *testing.T) {
	openRPC := []byte(`{"methods":[{"name":"eth_x","result":{"schema":{"type":"string"}}}]}`)
	if _, err := Build(openRPC, "v1", []string{"eth_missing"}); err == nil {
		t.Fatal("missing method accepted")
	}
	if _, err := Build(openRPC, "v1", []string{"eth_x", "eth_x"}); err == nil {
		t.Fatal("duplicate method accepted")
	}
}

func TestBuildRequestsPreservesDescriptorsAndOrdering(t *testing.T) {
	const source = `{"methods":[{"name":"debug_trace","params":[]},{"name":"eth_z","params":[{"name":"query","required":false,"summary":"keep descriptor metadata","schema":{"type":"object","properties":{"value":{"type":"number","minimum":0.30000000000000001}}}},{"name":"block","required":true,"schema":{"type":"string"}}]},{"name":"net_version","params":[]},{"name":"eth_a","params":[]}]}`
	raw, err := BuildRequests([]byte(source), "pin", "eth_", "net_")
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Version  string
		Requests map[string]json.RawMessage
	}
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	if got.Version != "pin" || len(got.Requests) != 3 || got.Requests["debug_trace"] != nil {
		t.Fatalf("inventory = %s", raw)
	}
	var document struct {
		Methods []struct {
			Name   string
			Params json.RawMessage
		}
	}
	if err := json.Unmarshal([]byte(source), &document); err != nil {
		t.Fatal(err)
	}
	var want, actual bytes.Buffer
	if err := json.Compact(&want, document.Methods[1].Params); err != nil {
		t.Fatal(err)
	}
	if err := json.Compact(&actual, got.Requests["eth_z"]); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(want.Bytes(), actual.Bytes()) {
		t.Fatalf("descriptor changed: %s -> %s", want.Bytes(), actual.Bytes())
	}
	if strings.Index(string(raw), `"eth_a"`) >= strings.Index(string(raw), `"eth_z"`) {
		t.Fatalf("unstable inventory order: %s", raw)
	}
}

func TestBuildRequestsReportsNonArrayForSelectedMethod(t *testing.T) {
	_, err := BuildRequests([]byte(`{"methods":[{"name":"eth_x","params":{}}]}`), "pin", "eth_")
	var typeErr *json.UnmarshalTypeError
	if !errors.As(err, &typeErr) || !strings.HasPrefix(err.Error(), `method "eth_x" params must be an array:`) {
		t.Fatalf("unexpected params error: %v", err)
	}
}

func TestBuildRequestsRejectsAmbiguousOrMissingSource(t *testing.T) {
	for _, tc := range []struct{ name, source, version, want string }{
		{"version", `{}`, "", "version is required"},
		{"inventory", `{"methods":[{"name":"debug_x","params":[]}]}`, "pin", "no selected request schemas"},
		{"missing", `{"methods":[{"name":"eth_x"}]}`, "pin", `method "eth_x" has no params descriptor`},
		{"null", `{"methods":[{"name":"eth_x","params":null}]}`, "pin", `method "eth_x" has no params descriptor`},
		{"duplicate", `{"methods":[{"name":"eth_x","params":[]},{"name":"eth_x","params":[]}]}`, "pin", `duplicate method "eth_x"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := BuildRequests([]byte(tc.source), tc.version, "eth_", "net_")
			if err == nil || err.Error() != tc.want {
				t.Fatalf("error = %v, want %s", err, tc.want)
			}
		})
	}
}
