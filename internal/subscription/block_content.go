package subscription

// Logs and Receipts share the complete block content beneath a selected head.

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/codermaybe/ethguard/ethapi"
	objectblock "github.com/codermaybe/ethguard/internal/ethobject/block"
	objectreceipt "github.com/codermaybe/ethguard/internal/ethobject/receipt"
	"github.com/codermaybe/ethguard/internal/protocol"
	"github.com/codermaybe/ethguard/rpc"
)

// verifyBlockTransactions uses the existing full-block admission, including the
// transaction root and original declarations. The head is already selected by
// the Head stream; a supplier only proves content beneath that fixed hash.
func verifyBlockTransactions(ctx context.Context, head *protocol.Header, raw json.RawMessage, call rpc.AdmissionCaller) (protocol.Transactions, error) {
	if head == nil || head.Number == nil || !head.Number.IsUint64() {
		return nil, fmt.Errorf("ethguard: invalid content header")
	}
	// An exact null response reaches the delivery absence stage; other
	// spellings pass through full-block admission and its header checks.
	if string(raw) == "null" {
		return nil, fmt.Errorf("ethguard: full block has no transaction list: %v", nil)
	}
	req := rpc.Request{Params: []any{head.Hash().Hex(), true}}
	full, err := objectblock.AdmitBlock(ctx, req, raw, true, call)
	if err != nil {
		return nil, err
	}
	txs, err := full.Transactions()
	if err != nil || txs == nil {
		return nil, fmt.Errorf("ethguard: full block has no transaction list: %v", err)
	}
	return txs, nil
}

// proveBlockReceiptRows checks locations across the complete committed batch,
// before either method applies its filter. Canonical rows retain presence.
func proveBlockReceiptRows(head *protocol.Header, txs protocol.Transactions, raw json.RawMessage) ([]json.RawMessage, [][]ethapi.Log, error) {
	if head == nil || head.Number == nil || !head.Number.IsUint64() {
		return nil, nil, fmt.Errorf("ethguard: invalid content header")
	}
	rows, err := objectreceipt.VerifyBlockRows(head, txs, raw)
	if err != nil {
		return nil, nil, err
	}
	logs := make([][]ethapi.Log, len(rows))
	blockHash, blockNumber, timestamp := head.Hash().Hex(), fmt.Sprintf("0x%x", head.Number.Uint64()), fmt.Sprintf("0x%x", head.Time)
	index := 0
	for i, row := range rows {
		txHash, txIndex := txs[i].Hash().Hex(), fmt.Sprintf("0x%x", i)
		var receipt struct {
			Logs []ethapi.Log `json:"logs"`
		}
		if err := json.Unmarshal(row, &receipt); err != nil {
			return nil, nil, err
		}
		for _, entry := range receipt.Logs {
			if string(*entry.BlockHash) != blockHash || string(*entry.BlockNumber) != blockNumber || string(entry.TransactionHash) != txHash || string(*entry.TransactionIndex) != txIndex || string(*entry.LogIndex) != fmt.Sprintf("0x%x", index) || *entry.Removed || (entry.BlockTimestamp != nil && string(*entry.BlockTimestamp) != timestamp) {
				return nil, nil, fmt.Errorf("ethguard: receipt %d log %d disagrees with proven block location", i, index)
			}
			index++
		}
		logs[i] = receipt.Logs
	}
	return rows, logs, nil
}
