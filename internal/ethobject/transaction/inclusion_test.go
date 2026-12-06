package transaction

import (
	"bytes"
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/codermaybe/ethguard/ethapi"
)

func TestQueryFromBlockPreservesEveryDeclaredField(t *testing.T) {
	kinds := []string{"0x0", "0x1", "0x2", "0x3", "0x4"}
	if branches := reflect.TypeFor[ethapi.BlockTransaction]().NumField(); branches != len(kinds) {
		t.Fatalf("block transaction has %d branches; extend the %d conversion fixtures", branches, len(kinds))
	}
	for _, kind := range kinds {
		t.Run(kind, func(t *testing.T) {
			fields := officialTransactionFields(t, kind)
			if kind == "0x0" {
				// The unprotected legacy vector omits optional chainId. Its
				// chain ID is zero; include it to exercise that copy too.
				fields["chainId"] = json.RawMessage(`"0x0"`)
			}
			raw := marshalRepresentation(t, fields)
			block, err := ethapi.NewBlockTransaction(raw)
			if err != nil {
				t.Fatalf("block fixture: %v", err)
			}
			want, err := block.MarshalJSON()
			if err != nil {
				t.Fatal(err)
			}
			var encoded map[string]json.RawMessage
			if err := json.Unmarshal(want, &encoded); err != nil {
				t.Fatal(err)
			}
			// A new optional generated field must require an explicit fixture
			// update. Otherwise two empty values could hide a missing copy.
			branches := reflect.ValueOf(block)
			for i := range branches.NumField() {
				branch := branches.Field(i)
				if branch.IsNil() {
					continue
				}
				shape := branch.Elem().Type()
				for j := range shape.NumField() {
					name := strings.SplitN(shape.Field(j).Tag.Get("json"), ",", 2)[0]
					if _, present := encoded[name]; !present {
						t.Fatalf("fixture does not exercise declared field %s.%s", shape.Name(), name)
					}
				}
			}
			query, err := queryFromBlock(block)
			if err != nil {
				t.Fatal(err)
			}
			got, err := query.MarshalJSON()
			if err != nil || !bytes.Equal(got, want) {
				t.Fatalf("conversion changed official fields:\nblock %s\nquery %s\nerror %v", want, got, err)
			}
			if _, err := ethapi.NewTransaction(got); err != nil {
				t.Fatalf("converted fixture fails the independent query constructor: %v", err)
			}
		})
	}
}
