package fieldinventory_test

import (
	"bytes"
	"encoding/json"
	"reflect"
	"slices"
	"testing"

	"github.com/codermaybe/ethguard/internal/diagnostics/fieldinventory"
)

func TestInspectOwnsOfficialLeavesAndOpaqueUnknownValues(t *testing.T) {
	raw := []byte(`{"accessList":[{"address":"0x0000000000000000000000000000000000000001","storageKeys":[],"a/b~c": { "n":1e0,"nested":[ 1,2 ] }}],"gasUsed":"\u0030x1","vendor": [true, {"x":"\u0061"}]}`)
	got, err := fieldinventory.Inspect("eth_createAccessList", raw)
	if err != nil {
		t.Fatal(err)
	}
	wantOfficial := map[string]json.RawMessage{
		"/accessList/0/address":     json.RawMessage(`"0x0000000000000000000000000000000000000001"`),
		"/accessList/0/storageKeys": json.RawMessage(`[]`),
		"/gasUsed":                  json.RawMessage(`"\u0030x1"`),
	}
	wantUnknown := map[string]json.RawMessage{
		"/accessList/0/a~1b~0c": json.RawMessage(`{ "n":1e0,"nested":[ 1,2 ] }`),
		"/vendor":               json.RawMessage(`[true, {"x":"\u0061"}]`),
	}
	if !reflect.DeepEqual(got.Official, wantOfficial) || !reflect.DeepEqual(got.Unknown, wantUnknown) {
		t.Fatalf("inventory changed spelling or expanded unknown members: %+v", got)
	}
	second, err := fieldinventory.Inspect("eth_createAccessList", raw)
	if err != nil {
		t.Fatal(err)
	}
	copy(raw, bytes.Repeat([]byte{' '}, len(raw)))
	if !reflect.DeepEqual(got.Official, wantOfficial) || !reflect.DeepEqual(got.Unknown, wantUnknown) {
		t.Fatal("inventory borrows the source response")
	}
	got.Official["/gasUsed"][0] = ' '
	got.Unknown["/vendor"][0] = ' '
	if !reflect.DeepEqual(second.Official, wantOfficial) || !reflect.DeepEqual(second.Unknown, wantUnknown) {
		t.Fatal("separate inventories share mutable values")
	}
}

func TestInspectRejectsInvalidResponseWithoutPartialInventory(t *testing.T) {
	for _, tc := range []struct{ method, raw string }{
		{"eth_createAccessList", `{"accessList":[],"gasUsed":"0x01","vendor":1}`},
		{"eth_createAccessList", `{"accessList":[{"Address":"0x0000000000000000000000000000000000000001","storageKeys":[]}],"vendor":1}`},
		{"eth_createAccessList", `{"accessList":[],"vendor":{"x":1,"x":2}}`},
		{"eth_createAccessList", `{"accessList":[],"vendor":[1,]}`},
		{"vendor_unknown", `{"vendor":1}`},
	} {
		got, err := fieldinventory.Inspect(tc.method, json.RawMessage(tc.raw))
		if err == nil || got.Official != nil || got.Unknown != nil {
			t.Fatalf("method=%s raw=%s: inventory=%+v err=%v", tc.method, tc.raw, got, err)
		}
	}
}

func TestDeclaredPathsIsSortedCatalogAcrossTransactionBranches(t *testing.T) {
	paths, err := fieldinventory.DeclaredPaths("eth_getTransactionByHash")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.IsSorted(paths) || len(paths) == 0 || len(slices.Compact(slices.Clone(paths))) != len(paths) {
		t.Fatalf("catalog is empty, unsorted, or duplicated: %v", paths)
	}
	for _, path := range []string{"/gasPrice", "/maxFeePerGas", "/maxFeePerBlobGas", "/blobVersionedHashes/*"} {
		if !slices.Contains(paths, path) {
			t.Fatalf("catalog omitted a branch field %s", path)
		}
	}
	if _, err := fieldinventory.DeclaredPaths("vendor_unknown"); err == nil {
		t.Fatal("unknown method has an official catalog")
	}
}
