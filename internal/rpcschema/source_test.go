package rpcschema

import (
	"encoding/json"
	"io/fs"
	"reflect"
	"strconv"
	"testing"
	"testing/fstest"

	"github.com/codermaybe/ethguard/internal/rpcschema/spec"
)

func TestReadOriginalFromInventoryPositions(t *testing.T) {
	var source SourceMetadata
	if err := json.Unmarshal(spec.SourceJSON(), &source); err != nil {
		t.Fatal(err)
	}
	var inventory SourceInventory
	if err := json.Unmarshal(spec.InventoryJSON(), &inventory); err != nil {
		t.Fatal(err)
	}
	files := fstest.MapFS{}
	for _, name := range []string{"VERSION", "methods.json", "requests.json", "vectors/SOURCE.json"} {
		raw, err := fs.ReadFile(spec.FS(), name)
		if err != nil {
			t.Fatal(err)
		}
		files[name] = &fstest.MapFile{Data: raw}
	}
	// Keep names sorted and make upstream order explicitly different. Only
	// the last method refers to position zero, so aliases cannot collide.
	last := len(inventory.Methods) - 1
	for i := range inventory.Methods {
		inventory.Methods[i].OpenRPCPointer = "/methods/" + strconv.Itoa(last-i)
	}
	read := func(t *testing.T, pointer string) (Bundle, error) {
		t.Helper()
		inventory.Methods[last].OpenRPCPointer = pointer
		raw := mustJSON(t, inventory)
		source.Bundles["inventory.json"] = digest(raw)
		files["inventory.json"] = &fstest.MapFile{Data: raw}
		files["SOURCE.json"] = &fstest.MapFile{Data: mustJSON(t, source)}
		return ReadOriginalFrom(files)
	}
	bundle, err := read(t, "/methods/0")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(bundle.Inventory, inventory.Methods) {
		t.Fatal("loading changed the original method positions")
	}
	for _, tc := range []struct{ name, pointer string }{
		{"wrong root", "0"},
		{"missing index", "/methods/"},
		{"nested", "/methods/0/params"},
		{"leading zero", "/methods/00"},
		{"signed", "/methods/+0"},
		{"negative", "/methods/-1"},
		{"past end", "/methods/" + strconv.Itoa(len(inventory.Methods))},
		{"duplicate", "/methods/1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := read(t, tc.pointer)
			if err == nil || !reflect.DeepEqual(got, Bundle{}) {
				t.Fatalf("invalid inventory pointer %q must fail without a partial bundle: %v", tc.pointer, err)
			}
		})
	}
}
