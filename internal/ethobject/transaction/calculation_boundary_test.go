package transaction

import (
	"encoding/json"
	"testing"
)

// A field that belongs to another transaction variant remains an extension
// on the open Legacy schema. The computation adapter must not run geth's JSON
// decoder and impose that other variant's quantity grammar on the extension.
func TestCalculationUsesSelectedEthapiVariantGrammar(t *testing.T) {
	seen := map[string]bool{}
	for _, raw := range officialFixtures(t) {
		var fields map[string]json.RawMessage
		if json.Unmarshal(raw, &fields) != nil || fields == nil {
			continue
		}
		kind := string(fields["type"])
		if (kind != `"0x0"` && kind != `"0x2"`) || seen[kind] {
			continue
		}
		seen[kind] = true
		fields["maxFeePerGas"] = json.RawMessage(`"not-a-quantity"`)
		modified, _ := json.Marshal(fields)
		candidate, err := Prepare(modified)
		if kind == `"0x0"` {
			if err != nil {
				t.Fatalf("Legacy extension was rejected: %v", err)
			}
			if _, err := candidate.Calculation(); err != nil {
				t.Fatalf("calculation imposed a second JSON grammar: %v", err)
			}
		} else if err == nil {
			t.Fatal("dynamic fee transaction accepted an invalid official fee field")
		}
	}
	if len(seen) != 2 {
		t.Fatalf("missing official variant fixtures: %v", seen)
	}
}
