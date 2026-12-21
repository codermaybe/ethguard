package receipt

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/codermaybe/ethguard/ethapi"
	"github.com/codermaybe/ethguard/internal/jsonsafe"
	"github.com/codermaybe/ethguard/internal/rpcschema/codec"
	"github.com/codermaybe/ethguard/internal/rpcschema/response"
	"github.com/codermaybe/ethguard/rpc"
)

// Project -> public constructor -> Marshal remains an independent representation
// oracle: it does not call the new receipt canonical writer.
func TestBorrowedReceiptMatchesTypedRepresentation(t *testing.T) {
	row := logFixture()
	row["address"] = "0x" + strings.ToUpper(logAddress[2:])
	row["data"] = "0x" + strings.Repeat("ab", 128<<10)
	base := receiptFixture(t, row)
	escaped := bytes.ReplaceAll(base, []byte("0x"), []byte("\\u0030\\u0078"))
	// Omit type and to for a pre-status receipt with empty logs. The other
	// variant exercises nullable addresses, HexByte folding and nested extras.
	var fields map[string]any
	if err := json.Unmarshal(receiptFixture(t), &fields); err != nil {
		t.Fatal(err)
	}
	delete(fields, "type")
	delete(fields, "to")
	delete(fields, "status")
	fields["root"] = receiptBlkHash
	fields["contractAddress"] = logAddress
	root := commitmentJSON(t, fields)
	entry := logFixture()
	entry["blockTimestamp"] = "0x1"
	entry["vendor"] = "<extra>"
	fields = nil
	if err := json.Unmarshal(receiptFixture(t, entry, logFixture()), &fields); err != nil {
		t.Fatal(err)
	}
	fields["type"] = "0x02"
	fields["to"], fields["contractAddress"] = nil, nil
	fields["blobGasUsed"], fields["blobGasPrice"] = "0x1", "0x2"
	fields["vendor"] = true
	for _, raw := range []json.RawMessage{base, escaped, root, commitmentJSON(t, fields)} {
		view, err := jsonsafe.Parse(raw)
		if err != nil {
			t.Fatal(err)
		}
		projected, err := response.ProjectReceipt(view)
		if err != nil {
			t.Fatal(err)
		}
		model, err := ethapi.NewReceipt(projected)
		if err != nil {
			t.Fatal(err)
		}
		want, err := codec.MarshalNoEscape(model)
		if err != nil {
			t.Fatal(err)
		}
		got, err := PrepareTransaction(rpc.Request{Params: []any{receiptTxHash}}, raw)
		if err != nil || !bytes.Equal(got, want) {
			t.Fatalf("borrowed receipt disagrees with typed oracle: %v", err)
		}
		canonical, decoded, err := DecodeWithCanonical(raw)
		if err != nil || decoded == nil || !bytes.Equal(canonical, want) {
			t.Fatalf("receipt proof bytes disagree with typed oracle: %v", err)
		}
		if len(got) != cap(got) {
			t.Fatalf("canonical capacity=%d length=%d", cap(got), len(got))
		}
		got[0] = ' '
		if raw[0] != '{' || want[0] != '{' {
			t.Fatal("canonical output aliases input/oracle")
		}
	}
}
