package transaction_test

import (
	"bytes"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/codermaybe/ethguard/ethapi"
	"github.com/codermaybe/ethguard/internal/client/values"
	"github.com/codermaybe/ethguard/internal/ethobject/transaction"
	"github.com/codermaybe/ethguard/internal/rpcschema/conformance"
	"github.com/codermaybe/ethguard/internal/rpcschema/spec"
	"github.com/codermaybe/ethguard/rpc"
)

func TestTypedSignatureByteCompatibilityReachesPayloadBridge(t *testing.T) {
	fields := recordedMainnetTransaction(t)
	baseline, err := json.Marshal(fields)
	if err != nil {
		t.Fatal(err)
	}
	want, err := transaction.Prepare(baseline)
	if err != nil {
		t.Fatal(err)
	}
	var requestedHash string
	if err := json.Unmarshal(fields["hash"], &requestedHash); err != nil {
		t.Fatal(err)
	}
	for _, value := range []string{`"0x00"`} {
		t.Run(value, func(t *testing.T) {
			fields["v"], fields["yParity"] = json.RawMessage(value), json.RawMessage(value)
			raw, err := json.Marshal(fields)
			if err != nil {
				t.Fatal(err)
			}
			before := bytes.Clone(raw)
			got, err := transaction.Prepare(raw)
			if err != nil || !bytes.Equal(got.Canonical(), want.Canonical()) {
				t.Fatalf("equivalent signature byte changed canonical value: %v", err)
			}
			if err := got.AdmitByHash(rpc.Request{Params: []any{requestedHash}}); err != nil {
				t.Fatalf("legal signature byte rejected by private payload bridge: %v", err)
			}
			if _, _, err := values.DecodeTransaction(raw); err != nil {
				t.Fatalf("public raw decoder rejected legal signature byte: %v", err)
			}
			if !bytes.Equal(raw, before) {
				t.Fatal("source evidence mutated")
			}
		})
	}
	fields["v"], fields["yParity"] = json.RawMessage(`"0x000"`), json.RawMessage(`"0x000"`)
	invalid, _ := json.Marshal(fields)
	if _, err := transaction.Prepare(invalid); err == nil {
		t.Fatal("invalid HexByte width was silently repaired")
	}
	if _, _, err := values.DecodeTransaction(invalid); err == nil {
		t.Fatal("public decoder silently repaired invalid HexByte width")
	}
}

func TestLegacySignatureQuantityKeepsItsWidthContract(t *testing.T) {
	vectors, err := conformance.ParseVector(spec.VectorsFS(), "vectors/eth_getTransactionByHash/get-legacy-create.io")
	if err != nil {
		t.Fatal(err)
	}
	for _, vector := range vectors {
		raw := vector.Result
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(raw, &fields); err != nil {
			t.Fatal(err)
		}
		if string(fields["type"]) != `"0x0"` {
			continue
		}
		if _, err := ethapi.NewTransaction(raw); err != nil {
			t.Fatalf("official legacy vector invalid: %v", err)
		}
		fields["v"] = json.RawMessage(`"0x01"`)
		invalid, _ := json.Marshal(fields)
		if _, err := transaction.Prepare(invalid); err == nil {
			t.Fatal("legacy QUANTITY v was treated as HexByte and repaired")
		}
		if _, _, err := values.DecodeTransaction(invalid); err == nil {
			t.Fatal("public decoder repaired legacy QUANTITY v")
		}
		return
	}
	t.Fatal("no official legacy vector exercised")
}

func TestPublicTransactionInBlockRetainsSenderCaseCompatibility(t *testing.T) {
	fields := recordedMainnetTransaction(t)
	var blockHash ethapi.Hash
	if err := json.Unmarshal(fields["blockHash"], &blockHash); err != nil {
		t.Fatal(err)
	}
	fields["from"] = json.RawMessage(strings.Replace(strings.ToUpper(string(fields["from"])), "0X", "0x", 1))
	raw, err := json.Marshal(fields)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := transaction.DecodeInBlockValue(raw, blockHash, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, from := transaction.QueryContext(decoded)
	if from != "0x2252f216f4a494a87025123425181ca1bb754fb8" {
		t.Fatalf("declared sender changed: %s", from)
	}
}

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
