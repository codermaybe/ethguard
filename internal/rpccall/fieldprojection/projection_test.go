package fieldprojection

import (
	"encoding/json"
	"testing"

	"github.com/codermaybe/ethguard/internal/jsonsafe"
	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/internal/rpcschema/response"
	"github.com/codermaybe/ethguard/rpc"
)

func TestExtractUsesExactGeneratedNamesAndWholeUnknownValues(t *testing.T) {
	raw := json.RawMessage(`{"oldestBlock":"0x1","baseFeePerGas":["0x2"],"gasUsedRatio":[0.5],"OldestBlock":{"untyped":true},"vendor":{ "b":1.0,"a":"\u0061" }}`)
	value, err := jsonsafe.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	sample, err := Extract("eth_feeHistory", rpc.SourceRef{ID: "a"}, value)
	if err != nil {
		t.Fatal(err)
	}
	fields, err := adjudication.CollectExtensions([]adjudication.ExtensionSample{sample})
	if err != nil {
		t.Fatal(err)
	}
	if len(fields.Fields) != 2 || fields.Fields[0].Path != "/OldestBlock" || fields.Fields[1].Path != "/vendor" || string(fields.Fields[1].Value) != `{ "b":1.0,"a":"\u0061" }` {
		t.Fatalf("generated boundary: %+v", fields)
	}
}

func TestExtractRequiresValidOfficialShape(t *testing.T) {
	for _, raw := range []string{
		`{"OldestBlock":"0x1","baseFeePerGas":[],"gasUsedRatio":[]}`,
		`{"oldestBlock":"0x01","baseFeePerGas":[],"gasUsedRatio":[]}`,
		`{"oldestBlock":"0x1","baseFeePerGas":null,"gasUsedRatio":[]}`,
	} {
		value, err := jsonsafe.Parse([]byte(raw))
		if err != nil {
			t.Fatal(err)
		}
		if err := response.ValidateResult("eth_feeHistory", value); err == nil {
			t.Fatalf("invalid official shape admitted: %s", raw)
		}
	}
}

func TestExtractNullableRoot(t *testing.T) {
	value, err := jsonsafe.Parse([]byte("null"))
	if err != nil {
		t.Fatal(err)
	}
	sample, err := Extract("eth_getTransactionByHash", rpc.SourceRef{ID: "a"}, value)
	if err != nil {
		t.Fatal(err)
	}
	fields, err := adjudication.CollectExtensions([]adjudication.ExtensionSample{sample})
	if err != nil || len(fields.Fields) != 0 {
		t.Fatalf("nullable root: %+v %v", fields, err)
	}
	if _, err := Extract("unknown", rpc.SourceRef{ID: "a"}, value); err == nil {
		t.Fatal("unknown method silently accepted")
	}
}
