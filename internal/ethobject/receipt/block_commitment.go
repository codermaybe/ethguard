package receipt

import (
	"encoding/json"
	"fmt"
	"strconv"

	"github.com/codermaybe/ethguard/internal/jsonsafe"
	"github.com/codermaybe/ethguard/internal/protocol"
	"github.com/codermaybe/ethguard/internal/rpcschema/codec"
)

// VerifyBlockCommitment checks a complete receipt list against a previously
// verified header and its complete, ordered, transaction-root-verified txs.
// The caller owns those prerequisites: this function does not verify the
// header, transaction root, signatures, fork rules, or chain validity again.
// No input is mutated. Failure returns no canonical value.
//
// Success binds receipt count, order, block/transaction identity and type,
// and verifies the consensus receipt encoding against header.ReceiptHash.
// The returned official JSON retains its original optional-field presence.
// An omitted type is supplied from txs only to the private root calculation;
// an explicitly supplied type must match the corresponding transaction.
//
// This is not full official-field verification. Sender, gasUsed, prices,
// recipient/contract addresses, blob fields and log location/removal metadata
// still need their own evidence. Receipt consensus encoding selects root when
// present, otherwise status; when both are supplied, the extra status remains
// in the canonical JSON but is not proved by this commitment. Existing Encode
// checks still apply, including log/bloom consistency and field shapes.
func VerifyBlockCommitment(header *protocol.Header, txs protocol.Transactions, raw json.RawMessage) (json.RawMessage, error) {
	rows, err := VerifyBlockRows(header, txs, raw)
	if err != nil {
		return nil, err
	}
	return codec.MarshalNoEscape(rows)
}

// VerifyBlockRows has the same proof contract as VerifyBlockCommitment. It
// transfers individually canonical rows to content consumers that must check
// locations or filter before assembling their final batch, avoiding an encode
// and immediate reparse of the complete array.
func VerifyBlockRows(header *protocol.Header, txs protocol.Transactions, raw json.RawMessage) ([]json.RawMessage, error) {
	if header == nil || header.Number == nil || header.Number.Sign() < 0 {
		return nil, fmt.Errorf("receipt commitment: missing or invalid header")
	}
	rows, err := jsonsafe.Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("receipt commitment JSON: %w", err)
	}
	if rows.Kind() != '[' {
		return nil, fmt.Errorf("receipt commitment: expected an array, not null")
	}
	count, err := rows.ArrayLen()
	if err != nil {
		return nil, err
	}
	if count != len(txs) {
		return nil, fmt.Errorf("receipt commitment: receipt count %d does not match transaction count %d", count, len(txs))
	}
	var blockHash, blockNumber string
	if count != 0 {
		blockHash = header.Hash().Hex()
		blockNumber = "0x" + header.Number.Text(16)
	}
	canonical := make([]json.RawMessage, 0)
	receipts := make([]*protocol.Receipt, 0)
	if err := rows.Elements(func(i int, row jsonsafe.Value) error {
		if txs[i] == nil {
			return fmt.Errorf("receipt commitment: transaction %d is nil", i)
		}
		checked, r, err := decodeWithCanonicalChecked(row)
		if err != nil {
			return fmt.Errorf("receipt commitment: receipt %d: %w", i, err)
		}
		if string(r.value.BlockHash) != blockHash || string(r.value.BlockNumber) != blockNumber {
			return fmt.Errorf("receipt commitment: receipt %d block identity mismatch", i)
		}
		if string(r.value.TransactionHash) != txs[i].Hash().Hex() || string(r.value.TransactionIndex) != "0x"+strconv.FormatUint(uint64(i), 16) {
			return fmt.Errorf("receipt commitment: receipt %d transaction identity or order mismatch", i)
		}
		txType := txs[i].Type()
		if r.value.Type != nil && r.Type != txType {
			return fmt.Errorf("receipt commitment: receipt %d transaction type mismatch", i)
		}
		r.Type = txType
		canonical = append(canonical, checked)
		receipts = append(receipts, r.Receipt)
		return nil
	}); err != nil {
		return nil, err
	}
	if root := protocol.ReceiptRoot(receipts); root != header.ReceiptHash {
		return nil, fmt.Errorf("receipt commitment: receipts root mismatch")
	}
	return canonical, nil
}
