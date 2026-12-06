// Package values owns the single production projection from canonical RPC
// values to public business values. Every business family projects onto the
// generated ethapi models; the object owners keep structure, integrity and
// request binding, and this package re-validates and freezes the public
// values at the typed boundary. Facades share these decoders rather than
// maintaining parallel implementations.
package values

import (
	"encoding/json"
	"errors"
	"fmt"

	"github.com/codermaybe/ethguard/ethapi"
	blockobject "github.com/codermaybe/ethguard/internal/ethobject/block"
	headerobject "github.com/codermaybe/ethguard/internal/ethobject/header"
	receiptobject "github.com/codermaybe/ethguard/internal/ethobject/receipt"
	transactionobject "github.com/codermaybe/ethguard/internal/ethobject/transaction"
	"github.com/codermaybe/ethguard/internal/jsonsafe"
	"github.com/codermaybe/ethguard/rpc"
)

// DecodeBlock projects one caller-supplied raw block response onto the
// official generated Block. This is the direct raw entry: the bytes have not
// been through the object admission, so the checks this entry has always
// owned ride here — the declared wire hash against the recomputed header
// hash (through the shared header kernel), the hash-only transaction-list
// rejection, the empty/non-empty transaction-root consistency, the
// uncle-list consistency and, when uncle header responses are supplied as
// same-source evidence, their per-uncle hash and root commitments. This
// entry does not independently re-verify the whole transaction trie; that
// proof belongs to the admission owner.
func DecodeBlock(raw json.RawMessage) (*ethapi.Block, error) {
	return DecodeBlockWithEvidence(raw, nil)
}

// DecodeBlockWithEvidence is the direct raw entry with same-source uncle
// evidence supplied by the caller. Evidence carries the admitted uncle
// header responses; a block whose uncle list is non-empty without evidence
// is rejected rather than accepted on faith.
//
// The order is fixed by the frozen input contract: the generated model
// re-validates and normalizes FIRST (composed exactly like the protected
// block encoder), and only then does the private per-transaction payload
// bridge consume the canonical transaction bytes re-marshalled from that
// re-validated value — never the original spelling, so generated-accepted
// equivalent JSON spellings are not re-judged by a narrower wire grammar.
func DecodeBlockWithEvidence(raw json.RawMessage, evidence json.RawMessage) (*ethapi.Block, error) {
	view, err := jsonsafe.Parse(raw)
	if err != nil {
		return nil, wrapMalformed("decode block", err)
	}
	if view.Kind() == 'n' {
		return nil, rpc.ErrNotFound
	}
	value, err := blockobject.DecodeWithEvidenceChecked(view, evidence)
	if err != nil && !errors.Is(err, rpc.ErrUnsupportedTypedObject) {
		return nil, fmt.Errorf("%w: %w", rpc.ErrMalformedResponse, err)
	}
	return value, err
}

// DecodeBlockAdmitted projects a value that has already been through the
// object admission onto the public Block. The owner verified the header
// self-hash, the transaction trie, withdrawals and the same-source uncle
// evidence, and the canonical committed bytes carry the declared members
// only — uncle header bodies are intentionally not part of the value, so
// re-running the direct-entry checks here would demand material the admitted
// projection does not carry and would reject legitimate admitted historical
// blocks. The generated constructor is the remaining boundary work.
func DecodeBlockAdmitted(raw json.RawMessage) (*ethapi.Block, error) {
	value, err := ethapi.NewGetBlockByHashResult(raw)
	if err != nil {
		return nil, wrapMalformed("decode block", err)
	}
	if value == nil {
		return nil, rpc.ErrNotFound
	}
	return value, nil
}

// DecodeBlockHeaderOnly decodes the header returned by a fullTx=false block
// query. The header kernel checks the declared wire hash against the
// recomputed one and returns the already checked official Header.
// Transaction and uncle bodies are intentionally absent;
// callers must not present this value as a fully content-corroborated block.
func DecodeBlockHeaderOnly(raw json.RawMessage) (*ethapi.Header, error) {
	view, err := jsonsafe.Parse(raw)
	if err != nil {
		return nil, wrapMalformed("decode block header", err)
	}
	if view.Kind() == 'n' {
		return nil, rpc.ErrNotFound
	}
	header, err := headerobject.DecodeValueChecked(view)
	if err != nil {
		return nil, wrapMalformed("decode block header", err)
	}
	return header, nil
}

// DecodeReceipt projects the shared checked receipt representation onto the
// official generated Receipt. The object owner keeps requiredness, status
// and root presence, log bindings and bloom consistency; its checked model
// preserves absence and explicit null without another JSON parse.
func DecodeReceipt(raw json.RawMessage) (*ethapi.Receipt, error) {
	view, err := jsonsafe.Parse(raw)
	if err != nil {
		return nil, wrapMalformed("decode receipt", err)
	}
	if view.Kind() == 'n' {
		return nil, rpc.ErrNotFound
	}
	value, err := receiptobject.DecodeValueChecked(view)
	if err != nil {
		return nil, wrapMalformed("decode receipt", err)
	}
	return value, nil
}

// DecodeReceiptAdmitted projects only a successful receipt read's committed
// canonical value. Its owner already checked log bindings, bloom, status and
// request identity. Field aggregation adds diagnostics without rebuilding this
// value. Check the final bytes' safety budget because encoding cannot inherit
// the original response's byte budget, then construct the public model.
func DecodeReceiptAdmitted(raw json.RawMessage) (*ethapi.Receipt, error) {
	value, err := ethapi.NewGetTransactionReceiptResult(raw)
	if err != nil {
		return nil, wrapMalformed("decode receipt", err)
	}
	if value == nil {
		return nil, rpc.ErrNotFound
	}
	return value, nil
}

// DecodeReceiptsAdmitted is the batch counterpart of DecodeReceiptAdmitted.
// Only a successful block-receipt read may use it; raw and subscription
// payloads still require DecodeReceipts or DecodeReceiptBatch.
func DecodeReceiptsAdmitted(raw json.RawMessage) ([]ethapi.Receipt, error) {
	return projectReceiptRows(raw)
}

// DecodeReceipts keeps null/NotFound distinct from a non-nil empty array.
// Each element uses the same object checks as queries and subscription events.
func DecodeReceipts(raw json.RawMessage) ([]ethapi.Receipt, error) {
	values, _, err := DecodeReceiptBatch(raw)
	return values, err
}

// DecodeReceiptBatch retains the checked official bytes alongside the public
// projection. Subscription keys and Pull filtering must use those bytes:
// encoding a projection back to JSON would discard required sender/context
// information.
func DecodeReceiptBatch(raw json.RawMessage) ([]ethapi.Receipt, json.RawMessage, error) {
	view, err := jsonsafe.Parse(raw)
	if err != nil {
		return nil, nil, wrapMalformed("decode receipts", err)
	}
	if view.Kind() == 'n' {
		return nil, nil, rpc.ErrNotFound
	}
	values, canonical, err := receiptobject.DecodeBlockValueChecked(view)
	if err != nil {
		return nil, nil, wrapMalformed("decode receipts", err)
	}
	return values, canonical, nil
}

func projectReceiptRows(canonical json.RawMessage) ([]ethapi.Receipt, error) {
	value, err := ethapi.NewGetBlockReceiptsResult(canonical)
	if err != nil {
		return nil, wrapMalformed("decode receipts", err)
	}
	if value == nil {
		return nil, rpc.ErrNotFound
	}
	return *value, nil
}

// DecodeTransaction checks a caller-supplied raw query response through the
// transaction owner's full schema, payload and inclusion consistency rules.
func DecodeTransaction(raw json.RawMessage) (*ethapi.Transaction, bool, error) {
	return transactionobject.DecodeValue(raw)
}

// DecodeTransactionAdmitted projects only a successful method admission's
// canonical value. The owner already checked the signed payload and inclusion;
// the final encoded bytes still cross their own JSON safety boundary.
func DecodeTransactionAdmitted(raw json.RawMessage) (*ethapi.Transaction, bool, error) {
	value, err := ethapi.NewGetTransactionByHashResult(raw)
	if err != nil {
		return nil, false, wrapMalformed("decode transaction", err)
	}
	if value == nil {
		return nil, false, rpc.ErrNotFound
	}
	pending, _ := transactionobject.QueryContext(value)
	return value, pending, nil
}

// DecodedTransaction preserves the inclusion metadata needed by
// TransactionInBlock and TransactionSender. The public transaction value is
// the generated union; metadata stays inside this typed boundary so it can
// be validated before projection.
type DecodedTransaction struct {
	Tx               *ethapi.Transaction
	TxHash           ethapi.Hash
	From             ethapi.Address
	HasFrom          bool
	BlockHash        ethapi.Hash
	HasBlockHash     bool
	TransactionIndex uint64
	HasIndex         bool
}

// DecodeTransactionInBlock decodes one transaction returned by
// eth_getTransactionByBlockHashAndIndex and binds its inclusion context to
// the requested block and index. The by-block/index contract keeps its own
// non-pending admission; the generated union is only the public projection.
func DecodeTransactionInBlock(raw json.RawMessage, blockHash ethapi.Hash, index uint64) (*DecodedTransaction, error) {
	tx, err := transactionobject.DecodeInBlockValue(raw, blockHash, index)
	if err != nil {
		return nil, err
	}
	return projectTransactionInBlock(tx, blockHash, index)
}

// DecodeTransactionInBlockAdmitted projects a successful block/index admission
// without repeating the owner's payload checks or request binding.
func DecodeTransactionInBlockAdmitted(raw json.RawMessage, blockHash ethapi.Hash, index uint64) (*DecodedTransaction, error) {
	tx, _, err := DecodeTransactionAdmitted(raw)
	if err != nil {
		return nil, err
	}
	return projectTransactionInBlock(tx, blockHash, index)
}

func projectTransactionInBlock(tx *ethapi.Transaction, blockHash ethapi.Hash, index uint64) (*DecodedTransaction, error) {
	declared, err := transactionobject.DeclaredHash(tx)
	if err != nil {
		return nil, wrapMalformed("decode transaction inclusion context", err)
	}
	_, from := transactionobject.QueryContext(tx)
	return &DecodedTransaction{
		Tx:               tx,
		TxHash:           declared,
		From:             from,
		HasFrom:          true,
		BlockHash:        blockHash,
		HasBlockHash:     true,
		TransactionIndex: index,
		HasIndex:         true,
	}, nil
}

// wrapMalformed keeps every decode failure inside the malformed response
// class with its cause attached.
func wrapMalformed(what string, cause error) error {
	if errors.Is(cause, rpc.ErrUnsupportedTypedObject) {
		return errors.Join(rpc.ErrMalformedResponse, cause, fmt.Errorf("%s", what))
	}
	if cause == nil {
		return fmt.Errorf("%w: %s", rpc.ErrMalformedResponse, what)
	}
	return fmt.Errorf("%w: %s: %w", rpc.ErrMalformedResponse, what, cause)
}
