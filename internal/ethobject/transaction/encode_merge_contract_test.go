package transaction

import (
	"bytes"
	"encoding/json"
	"os"
	"testing"
)

func recordedMainnetTransaction(t *testing.T) map[string]json.RawMessage {
	t.Helper()
	data, err := os.ReadFile("testdata/tx-one-mainnet-1559.json")
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		t.Fatal(err)
	}
	if string(fields["type"]) != `"0x2"` {
		t.Fatalf("fixture is not a 1559 transaction: %s", fields["type"])
	}
	return fields
}

func TestPrepareUsesOnlySuccessfulTransactionBranch(t *testing.T) {
	fields := recordedMainnetTransaction(t)
	raw, _ := json.Marshal(fields)
	base, err := Prepare(raw)
	if err != nil {
		t.Fatal(err)
	}
	// A blob field has no official meaning in a type 0x2 response, even when
	// its value could never satisfy the blob branch's scalar constraints.
	fields["maxFeePerBlobGas"] = json.RawMessage(`{"debug":[1,null,{"nested":true}]}`)
	fields["blobVersionedHashes"] = json.RawMessage(`false`)
	enriched, _ := json.Marshal(fields)
	got, err := Prepare(enriched)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(base.Canonical(), got.Canonical()) {
		t.Fatalf("cross-branch fields changed official value: %s", got.Canonical())
	}
	fields["type"] = json.RawMessage(`"0x3"`)
	blob, _ := json.Marshal(fields)
	if _, err := Prepare(blob); err == nil {
		t.Fatal("blob branch accepted invalid official blob fields")
	}
}
func TestPrepareSeparatesClosedObjectUnknownMembers(t *testing.T) {
	fields := recordedMainnetTransaction(t)
	fields["accessList"] = json.RawMessage(`[{"address":"0x0000000000000000000000000000000000000001","storageKeys":[],"vendor":{"debug":true}}]`)
	raw, _ := json.Marshal(fields)
	got, err := Prepare(raw)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(got.Canonical(), []byte(`"vendor"`)) {
		t.Fatal("nested unknown entered official value")
	}
	if _, err := Prepare(got.Canonical()); err != nil {
		t.Fatal(err)
	}
}
