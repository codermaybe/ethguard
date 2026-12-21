package subscription

import (
	"encoding/json"
	"fmt"

	"github.com/codermaybe/ethguard/ethapi"
	"github.com/codermaybe/ethguard/internal/protocol"
	"github.com/codermaybe/ethguard/internal/rpcschema/codec"
	"github.com/codermaybe/ethguard/rpc"
)

type receiptsFilter map[ethapi.Hash]struct{}

func compileReceiptsFilter(query *ethapi.TransactionReceiptsQuery) (receiptsFilter, error) {
	filter := make(receiptsFilter)
	if query != nil && query.TransactionHashes != nil {
		for _, hash := range *query.TransactionHashes {
			quoted, err := json.Marshal(string(hash))
			if err != nil {
				return nil, fmt.Errorf("%w: invalid receipt transaction hash %q", rpc.ErrInvalidRequest, hash)
			}
			canonical, err := ethapi.NewHash(codec.FoldHexSpelling(quoted))
			if err != nil {
				return nil, fmt.Errorf("%w: invalid receipt transaction hash %q", rpc.ErrInvalidRequest, hash)
			}
			filter[canonical] = struct{}{}
		}
	}
	return filter, nil
}

func (filter receiptsFilter) indices(txs protocol.Transactions) []int {
	if len(filter) == 0 {
		indices := make([]int, len(txs))
		for i := range indices {
			indices[i] = i
		}
		return indices
	}
	indices := make([]int, 0, len(txs))
	for i, tx := range txs {
		if _, matches := filter[ethapi.Hash(tx.Hash().Hex())]; matches {
			indices = append(indices, i)
		}
	}
	return indices
}

// proveSelectedReceipts validates the whole committed block before filtering.
// It compares the original canonical official rows, preserving optional and
// nullable fields according to the existing receipt/log encoders.
func proveSelectedReceipts(head *protocol.Header, txs protocol.Transactions, indices []int, raw json.RawMessage) (json.RawMessage, error) {
	rows, _, err := proveBlockReceiptRows(head, txs, raw, false)
	if err != nil {
		return nil, err
	}
	selected := make([]json.RawMessage, len(indices))
	for i, index := range indices {
		selected[i] = rows[index]
	}
	return codec.MarshalNoEscape(selected)
}

func decodeCommittedReceipts(canonical json.RawMessage) ([]ethapi.Receipt, error) {
	var rows []json.RawMessage
	if err := json.Unmarshal(canonical, &rows); err != nil {
		return nil, err
	}
	values := make([]ethapi.Receipt, len(rows))
	for i, row := range rows {
		value, err := ethapi.NewReceipt(row)
		if err != nil {
			return nil, err
		}
		values[i] = value
	}
	return values, nil
}
