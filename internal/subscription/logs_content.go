package subscription

import (
	"encoding/json"

	"github.com/codermaybe/ethguard/ethapi"
	"github.com/codermaybe/ethguard/internal/protocol"
)

// proveBlockLogs verifies the complete receipt commitment, then checks every
// log's supplied location against its unique position in that committed block.
// Only log content enters the public result. Receipt sender, fee and other
// uncommitted metadata are never promoted to verified delivery fields.
//
// Locations must match the proven block exactly. Timestamp comes from the
// header, removed is false, and path retractions carry removal separately.
func proveBlockLogs(head *protocol.Header, txs protocol.Transactions, raw json.RawMessage) ([]ethapi.Log, error) {
	_, logs, err := proveBlockReceiptRows(head, txs, raw, true)
	return logs, err
}
