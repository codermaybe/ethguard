package subscription

import (
	"encoding/json"
	"fmt"

	"github.com/codermaybe/ethguard/ethapi"
	"github.com/codermaybe/ethguard/internal/protocol"
)

// proveBlockLogs verifies the complete receipt commitment, then checks every
// log's supplied location against its unique position in that committed block.
// Only log content enters the public result. Receipt sender, fee and other
// uncommitted metadata are never promoted to verified delivery fields.
//
// The returned logs are constructed: timestamp always comes from the header,
// removed is always false, and path retractions carry removal separately.
func proveBlockLogs(head *protocol.Header, txs protocol.Transactions, raw json.RawMessage) ([]ethapi.Log, error) {
	if head == nil || head.Number == nil || !head.Number.IsUint64() {
		return nil, fmt.Errorf("ethguard: invalid content header")
	}
	_, receipts, err := proveBlockReceiptRows(head, txs, raw)
	if err != nil {
		return nil, err
	}
	blockHash := ethapi.Hash(head.Hash().Hex())
	blockNumber := ethapi.Quantity(fmt.Sprintf("0x%x", head.Number.Uint64()))
	timestamp := ethapi.Quantity(fmt.Sprintf("0x%x", head.Time))
	logs := make([]ethapi.Log, 0)
	for i, receipt := range receipts {
		txHash := ethapi.Hash(txs[i].Hash().Hex())
		txIndex := ethapi.Quantity(fmt.Sprintf("0x%x", i))
		for _, entry := range receipt {
			index := ethapi.Quantity(fmt.Sprintf("0x%x", len(logs)))
			removed := false
			// Each delivery owns independent field pointers, even when several
			// logs share a block or transaction.
			bh, bn, ts, ti := blockHash, blockNumber, timestamp, txIndex
			logs = append(logs, ethapi.Log{Address: entry.Address, Topics: entry.Topics, Data: entry.Data, BlockNumber: &bn, TransactionHash: txHash, TransactionIndex: &ti, BlockHash: &bh, LogIndex: &index, Removed: &removed, BlockTimestamp: &ts})
		}
	}
	return logs, nil
}
