package subscription

// Logs and Receipts share the complete block content beneath a selected head.

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"

	"github.com/codermaybe/ethguard/ethapi"
	objectblock "github.com/codermaybe/ethguard/internal/ethobject/block"
	objectreceipt "github.com/codermaybe/ethguard/internal/ethobject/receipt"
	"github.com/codermaybe/ethguard/internal/protocol"
	"github.com/codermaybe/ethguard/rpc"
)

// decodeBlockTransactions owns the decode slot only while proving content.
// Block admission loads uncles synchronously and stops on the first error, so
// only a successful fetch needs a new slot before handing back its raw bytes.
func (s *contentSubscription[E]) decodeBlockTransactions(ctx context.Context, head *protocol.Header, raw json.RawMessage, call rpc.AdmissionCaller) (protocol.Transactions, error) {
	release, err := s.hooks.acquireDecode(ctx)
	if err != nil {
		return nil, err
	}
	defer func() {
		if release != nil {
			release()
		}
	}()
	return verifyBlockTransactions(ctx, head, raw, func(ctx context.Context, method string, args []any) (json.RawMessage, error) {
		release()
		release = nil
		answer, err := call(ctx, method, args)
		if err != nil {
			return nil, err
		}
		release, err = s.hooks.acquireDecode(ctx)
		if err != nil {
			return nil, err
		}
		return answer, nil
	})
}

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
// Receipt delivery needs the same proof, but need not retain the decoded logs.
func proveBlockReceiptRows(head *protocol.Header, txs protocol.Transactions, raw json.RawMessage, collectLogs bool) ([]json.RawMessage, []ethapi.Log, error) {
	if head == nil || head.Number == nil || !head.Number.IsUint64() {
		return nil, nil, fmt.Errorf("ethguard: invalid content header")
	}
	rows, err := objectreceipt.VerifyBlockRows(head, txs, raw)
	if err != nil {
		return nil, nil, err
	}
	logs := make([]ethapi.Log, 0)
	if len(rows) == 0 {
		return rows, logs, nil
	}
	blockHash := head.Hash().Hex()
	blockNumber := "0x" + strconv.FormatUint(head.Number.Uint64(), 16)
	timestamp := ethapi.Quantity("0x" + strconv.FormatUint(head.Time, 16))
	index := 0
	for i, row := range rows {
		var receipt struct {
			Logs []ethapi.Log `json:"logs"`
		}
		if err := json.Unmarshal(row, &receipt); err != nil {
			return nil, nil, err
		}
		if len(receipt.Logs) == 0 {
			continue
		}
		txHash := txs[i].Hash().Hex()
		txIndex := "0x" + strconv.FormatUint(uint64(i), 16)
		for _, entry := range receipt.Logs {
			if string(*entry.BlockHash) != blockHash || string(*entry.BlockNumber) != blockNumber ||
				string(entry.TransactionHash) != txHash || string(*entry.TransactionIndex) != txIndex ||
				string(*entry.LogIndex) != "0x"+strconv.FormatUint(uint64(index), 16) || *entry.Removed ||
				(entry.BlockTimestamp != nil && *entry.BlockTimestamp != timestamp) {
				return nil, nil, fmt.Errorf("ethguard: receipt %d log %d disagrees with proven block location", i, index)
			}
			if collectLogs {
				// The decoded location fields are owned and exactly match the proof.
				// Timestamp alone can be absent; give each log its own header value.
				ts := timestamp
				entry.BlockTimestamp = &ts
				logs = append(logs, entry)
			}
			index++
		}
	}
	return rows, logs, nil
}
