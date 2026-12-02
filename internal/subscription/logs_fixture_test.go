package subscription

import (
	"bytes"
	"context"
	"fmt"
	"testing"

	"github.com/ethereum/go-ethereum/common"

	"github.com/codermaybe/ethguard/ethapi"
	"github.com/codermaybe/ethguard/internal/verification/testkit/protocoloracle"
)

func TestLogsBlockPayloadTemplatePreservesCommitmentsAndOwnership(t *testing.T) {
	for _, payload := range []bool{false, true} {
		t.Run(fmt.Sprint(payload), func(t *testing.T) {
			counts := []int{3, 0, 2}
			template := newLogsBlockPayloadTemplate(t, 1, payload, counts...)
			counts[0] = 99
			first := template.block(t, nil, 100)
			second := template.block(t, first.head, 101)
			if second.head.ParentHash != first.head.Hash() || second.head.Hash() == first.head.Hash() {
				t.Fatal("template lost independent block identity")
			}
			if first.head.TxHash != second.head.TxHash || first.head.ReceiptHash != second.head.ReceiptHash {
				t.Fatal("identical payload commitments differ")
			}
			check := func(t *testing.T, fixture logsBlockFixture) {
				t.Helper()
				header := protocoloracle.Header(t, fixture.head)
				txs, err := verifyBlockTransactions(context.Background(), header, fixture.block, nil)
				if err != nil {
					t.Fatal(err)
				}
				logs, err := proveBlockLogs(header, txs, logsJSON(t, fixture.receipts))
				if err != nil {
					t.Fatal(err)
				}
				if len(txs) != 3 || len(fixture.receipts) != 3 || len(logs) != 5 {
					t.Fatalf("payload size: txs=%d receipts=%d logs=%d", len(txs), len(fixture.receipts), len(logs))
				}
				for i, entry := range logs {
					if *entry.BlockHash != ethapi.Hash(fixture.head.Hash().Hex()) || *entry.BlockNumber != ethapi.Quantity(fmt.Sprintf("0x%x", fixture.head.Number.Uint64())) || *entry.LogIndex != ethapi.Quantity(fmt.Sprintf("0x%x", i)) {
						t.Fatalf("wrong block/log location: %+v", entry)
					}
				}
			}
			check(t, first)
			check(t, second)
			snapshot := func(f logsBlockFixture) []byte {
				return logsJSON(t, []any{f.head, f.txs, f.block, f.receipts})
			}
			firstBefore, secondBefore := snapshot(first), snapshot(second)
			first.head.Number.SetUint64(999)
			first.head.Extra[0] = 99
			if payload {
				first.txs[0].Data()[0] ^= 0xff
			}
			_, r, _ := first.txs[0].RawSignatureValues()
			r.SetInt64(0)
			first.txs[0] = first.txs[1]
			first.receipts[0]["blockHash"] = "mutated"
			entries := first.receipts[0]["logs"].([]map[string]any)
			entries[0]["topics"].([]common.Hash)[0][0] ^= 0xff
			entries[0]["data"] = "0xffff"
			first.block[0] = '!'
			if !bytes.Equal(secondBefore, snapshot(second)) {
				t.Fatal("mutating one fixture changed another fixture")
			}
			rebuilt := template.block(t, nil, 100)
			if !bytes.Equal(firstBefore, snapshot(rebuilt)) {
				t.Fatal("mutating a fixture changed its template")
			}
			for i := range 4 {
				t.Run(fmt.Sprintf("concurrent-%d", i), func(t *testing.T) {
					t.Parallel()
					check(t, template.block(t, second.head, uint64(102+i)))
				})
			}
		})
	}
}
