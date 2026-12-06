package block

import (
	"encoding/json"
	"errors"
	"fmt"

	"github.com/codermaybe/ethguard/ethapi"
	objectheader "github.com/codermaybe/ethguard/internal/ethobject/header"
	"github.com/codermaybe/ethguard/internal/ethobject/transaction"
	"github.com/codermaybe/ethguard/internal/jsonsafe"
	"github.com/codermaybe/ethguard/internal/protocol"
)

// DecodeWithEvidence checks a direct raw block and constructs its official
// value. It verifies the header hash, private transaction payload grammar,
// empty/non-empty transaction and uncle roots, and supplied uncle evidence.
// It does not prove the complete transaction trie or bind a method request;
// those stronger guarantees belong to AdmitBlock. Root absence and delivery
// error classes remain with the typed caller.
func DecodeWithEvidence(raw, evidence json.RawMessage) (*ethapi.Block, error) {
	view, err := jsonsafe.Parse(raw)
	if err != nil {
		return nil, decodeError("decode block JSON", err)
	}
	return DecodeWithEvidenceChecked(view, evidence)
}

// DecodeWithEvidenceChecked shares one safety-checked source view between the
// header and body checks. Projected new bytes retain their constructor gates.
func DecodeWithEvidenceChecked(view jsonsafe.Value, evidence json.RawMessage) (*ethapi.Block, error) {
	head, err := objectheader.DecodeChecked(view)
	if err != nil {
		return nil, decodeError("decode block header", err)
	}
	value, err := prepareBlockChecked(view)
	if err != nil {
		return nil, decodeError("decode block", err)
	}
	if hashes := value.Transactions.TransactionHashes; hashes != nil && len(*hashes) != 0 {
		return nil, decodeError("hash-only transaction list; request the block with full transactions", nil)
	}
	txCount := 0
	if rows := value.Transactions.FullTransactions; rows != nil {
		txCount = len(*rows)
		for i, item := range *rows {
			if _, err := transaction.PayloadFromBlockValue(item); err != nil {
				return nil, decodeError(fmt.Sprintf("decode transaction %d", i), err)
			}
		}
	}
	uncleHashes := value.Uncles
	if head.TxHash == protocol.EmptyTxsHash && txCount > 0 {
		return nil, decodeError("non-empty transactions for an empty transaction root", nil)
	}
	if head.TxHash != protocol.EmptyTxsHash && txCount == 0 {
		return nil, decodeError("empty transactions for a non-empty transaction root", nil)
	}
	if head.UncleHash == protocol.EmptyUncleHash && len(uncleHashes) > 0 {
		return nil, decodeError("server returned uncles for an uncle-free header", nil)
	}
	if head.UncleHash != protocol.EmptyUncleHash && len(uncleHashes) == 0 {
		return nil, decodeError("server returned no uncles for a non-empty uncle root", nil)
	}
	if len(uncleHashes) > 0 {
		if len(evidence) == 0 {
			return nil, decodeError("uncle headers were not admitted", nil)
		}
		uncleRows, err := jsonsafe.Parse(evidence)
		if err != nil {
			return nil, decodeError("decode admitted uncle headers", err)
		}
		count, err := uncleRows.ArrayLen()
		if err != nil || count != len(uncleHashes) {
			return nil, decodeError("decode admitted uncle headers", err)
		}
		uncles := make([]*protocol.Header, count)
		if err := uncleRows.Elements(func(i int, item jsonsafe.Value) error {
			var err error
			uncles[i], err = objectheader.DecodeChecked(item)
			if err != nil {
				return decodeError(fmt.Sprintf("decode uncle %d", i), err)
			}
			if uncles[i].Hash() != protocol.HexToHash(string(uncleHashes[i])) {
				return decodeError(fmt.Sprintf("uncle %d hash mismatch", i), nil)
			}
			return nil
		}); err != nil {
			return nil, err
		}
		if protocol.CalcUncleHash(uncles) != head.UncleHash {
			return nil, decodeError("uncle root mismatch", nil)
		}
	}
	return &value, nil
}

func decodeError(what string, cause error) error {
	if cause == nil {
		return errors.New(what)
	}
	return fmt.Errorf("%s: %w", what, cause)
}
