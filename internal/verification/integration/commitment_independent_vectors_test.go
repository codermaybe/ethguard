package ethguard_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/codermaybe/ethguard/ethapi"
	objectblock "github.com/codermaybe/ethguard/internal/ethobject/block"
	"github.com/codermaybe/ethguard/internal/ethobject/calculation"
	objectheader "github.com/codermaybe/ethguard/internal/ethobject/header"
	objectreceipt "github.com/codermaybe/ethguard/internal/ethobject/receipt"
	"github.com/codermaybe/ethguard/rpc"
)

func TestFullBlockAndReceiptsAgainstIndependentEELSCommitments(t *testing.T) {
	raw, err := os.ReadFile("testdata/independent-commitments.json")
	if err != nil {
		t.Fatal(err)
	}
	var fixture struct {
		Inputs           map[string]string
		Block, Receipts  json.RawMessage
		HeaderRLP        string   `json:"header_rlp"`
		TransactionBytes []string `json:"transaction_bytes"`
		ReceiptBytes     []string `json:"receipt_bytes"`
		WithdrawalBytes  string   `json:"withdrawal_bytes"`
	}
	if err := json.Unmarshal(raw, &fixture); err != nil {
		t.Fatal(err)
	}
	if len(fixture.Inputs) != 7 || len(fixture.TransactionBytes) != 2 || len(fixture.ReceiptBytes) != 2 {
		t.Fatal("independent commitment coverage changed")
	}
	for path, want := range fixture.Inputs {
		data, err := os.ReadFile(filepath.Join("../../..", path))
		if err != nil {
			t.Fatal(err)
		}
		digest := sha256.Sum256(data)
		if hex.EncodeToString(digest[:]) != want {
			t.Fatalf("stale independent commitments: %s changed; rerun testdata/generate_commitment_vectors.py", path)
		}
	}
	head, err := objectheader.Decode(fixture.Block)
	if err != nil {
		t.Fatal(err)
	}
	if got := "0x" + hex.EncodeToString(head.MarshalRLP()); got != fixture.HeaderRLP {
		t.Fatalf("named block header encoding %s, want %s", got, fixture.HeaderRLP)
	}
	req := rpc.Request{Method: "eth_getBlockByHash", Params: []any{head.Hash().Hex(), true}}
	full, err := objectblock.AdmitBlock(context.Background(), req, fixture.Block, true, nil)
	if err != nil {
		t.Fatalf("independent complete block rejected: %v", err)
	}
	txs, err := full.Transactions()
	if err != nil || len(txs) != len(fixture.TransactionBytes) {
		t.Fatalf("admitted transaction view: %d, %v", len(txs), err)
	}
	for i, tx := range txs {
		encoded, err := tx.ConsensusBytes()
		if err != nil || "0x"+hex.EncodeToString(encoded) != fixture.TransactionBytes[i] {
			t.Fatalf("transaction %d bytes changed: %x, %v", i, encoded, err)
		}
	}
	canonical, err := objectreceipt.VerifyBlockCommitment(head, txs, fixture.Receipts)
	if err != nil || len(canonical) == 0 {
		t.Fatalf("independent complete receipt root rejected: %v", err)
	}
	// Mutate source bodies while keeping the independently committed header.
	// Each rejection must reach the relevant root check, not an earlier parse.
	for _, kind := range []string{"transactions", "withdrawals"} {
		t.Run("changed "+kind, func(t *testing.T) {
			var body map[string]json.RawMessage
			if err := json.Unmarshal(fixture.Block, &body); err != nil {
				t.Fatal(err)
			}
			if kind == "transactions" {
				body[kind] = json.RawMessage(`[]`)
			} else {
				var rows []map[string]json.RawMessage
				if err := json.Unmarshal(body[kind], &rows); err != nil {
					t.Fatal(err)
				}
				rows[0]["amount"] = json.RawMessage(`"0x6"`)
				body[kind], err = json.Marshal(rows)
				if err != nil {
					t.Fatal(err)
				}
			}
			bad, err := json.Marshal(body)
			if err != nil {
				t.Fatal(err)
			}
			if result, err := objectblock.AdmitBlock(context.Background(), req, bad, true, nil); result != nil || err == nil || !strings.Contains(err.Error(), kind+" root mismatch") {
				t.Fatalf("changed %s did not reach root rejection: %v", kind, err)
			}
		})
	}
	var rows []json.RawMessage
	if err := json.Unmarshal(fixture.Receipts, &rows); err != nil {
		t.Fatal(err)
	}
	for i, row := range rows {
		decoded, err := objectreceipt.Decode(row)
		if err != nil || "0x"+hex.EncodeToString(decoded.ConsensusBytes()) != fixture.ReceiptBytes[i] {
			t.Fatalf("receipt %d bytes changed: %v", i, err)
		}
	}
	value, err := ethapi.NewBlock(fixture.Block)
	if err != nil {
		t.Fatal(err)
	}
	if value.Withdrawals == nil || len(*value.Withdrawals) != 1 {
		t.Fatal("withdrawal coverage changed")
	}
	withdrawal, err := calculation.Withdrawal((*value.Withdrawals)[0])
	if err != nil {
		t.Fatal(err)
	}
	if "0x"+hex.EncodeToString(withdrawal.MarshalRLP()) != fixture.WithdrawalBytes {
		t.Fatal("withdrawal bytes changed")
	}
	var changed map[string]json.RawMessage
	if err := json.Unmarshal(rows[1], &changed); err != nil {
		t.Fatal(err)
	}
	changed["status"] = json.RawMessage(`"0x0"`)
	rows[1], err = json.Marshal(changed)
	if err != nil {
		t.Fatal(err)
	}
	bad, err := json.Marshal(rows)
	if err != nil {
		t.Fatal(err)
	}
	if result, err := objectreceipt.VerifyBlockCommitment(head, txs, bad); result != nil || err == nil || !strings.Contains(err.Error(), "receipts root mismatch") {
		t.Fatalf("changed typed receipt did not reach root rejection: %v", err)
	}
	if bytes.Equal(bad, fixture.Receipts) {
		t.Fatal("receipt mutation did not change fixture")
	}
}
