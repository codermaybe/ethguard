package block

import (
	"context"
	"encoding/json"
	"fmt"
	"math/big"
	"strings"

	"github.com/codermaybe/ethguard/ethapi"
	objectheader "github.com/codermaybe/ethguard/internal/ethobject/header"
	"github.com/codermaybe/ethguard/internal/ethobject/transaction"
	"github.com/codermaybe/ethguard/internal/jsonsafe"
	"github.com/codermaybe/ethguard/internal/protocol"
	"github.com/codermaybe/ethguard/internal/protocol/fromrpc"
	"github.com/codermaybe/ethguard/internal/rpcschema/codec"
	"github.com/codermaybe/ethguard/rpc"
)

// MaxUncles bounds dependency count before dispatch. The byte limits are local
// admission checks after each reply is received and cap retained evidence.
// They do not bound transport reception or encoding temporaries; bounded
// dependency calls require separate caller/transport enforcement.
const (
	MaxUncles             = 2
	MaxHeaderBytes        = 16 << 10
	MaxUncleEvidenceBytes = MaxUncles*MaxHeaderBytes + MaxUncles + 1
)

type blockWire struct {
	Hash        *protocol.Hash         `json:"hash"`
	UncleHashes []protocol.Hash        `json:"uncles"`
	Withdrawals []*protocol.Withdrawal `json:"withdrawals"`
}

// FullBlock retains the complete canonical value and same-source uncle
// evidence produced by full-block admission. Its bytes are owned privately;
// methods reuse both products while content delivery requests a transaction view.
// The transaction view decodes the canonical Block representation after the
// source-local typed model used for trie verification has been released.
type FullBlock struct {
	canonical json.RawMessage
	uncles    json.RawMessage
}

// Canonical returns an independent copy of the value built during admission.
func (b *FullBlock) Canonical() json.RawMessage {
	out := make(json.RawMessage, len(b.canonical))
	copy(out, b.canonical)
	return out
}

// UncleEvidence returns an independent copy of the admitted uncle responses.
func (b *FullBlock) UncleEvidence() json.RawMessage {
	if b.uncles == nil {
		return nil
	}
	out := make(json.RawMessage, len(b.uncles))
	copy(out, b.uncles)
	return out
}

// Transactions parses the checked canonical Block's private payload view.
// The stored bytes have already passed object admission; delivery constructs
// each selected transaction branch and converts it to the protocol value.
// This delivery step is separate from admission: methods that only consume
// evidence do not pay for it or acquire an additional failure stage.
func (b *FullBlock) Transactions() (protocol.Transactions, error) {
	value, err := ethapi.NewBlock(b.canonical)
	if err != nil {
		return nil, err
	}
	rows := value.Transactions.FullTransactions
	if rows == nil {
		return protocol.Transactions{}, nil
	}
	txs := make(protocol.Transactions, 0, len(*rows))
	for _, row := range *rows {
		tx, err := transaction.CalculationFromBlockValue(row)
		if err != nil {
			return nil, err
		}
		txs = append(txs, tx)
	}
	return txs, nil
}

// AdmitBlock validates the complete source-local value, request binding and
// body commitments. It retains the canonical value produced by the shape
// check so content delivery can consume it without encoding the original again.
func AdmitBlock(ctx context.Context, req rpc.Request, raw json.RawMessage, byHash bool, call rpc.AdmissionCaller) (*FullBlock, error) {
	view, err := jsonsafe.Parse(raw)
	if err != nil {
		return nil, malformed("block JSON", err)
	}
	return AdmitBlockChecked(ctx, req, view, byHash, call)
}

// AdmitBlockChecked consumes the complete response safety gate shared by the
// canonical processor and later binding; projected buffers keep their own gate.
func AdmitBlockChecked(ctx context.Context, req rpc.Request, view jsonsafe.Value, byHash bool, call rpc.AdmissionCaller) (*FullBlock, error) {
	head, err := objectheader.DecodeChecked(view)
	if err != nil {
		return nil, malformed("block header", err)
	}
	source := make(map[string]json.RawMessage)
	if err := view.Members(func(name string, child jsonsafe.Value) error {
		source[name] = child.Raw()
		return nil
	}); err != nil {
		return nil, malformed("block shape", err)
	}
	value, err := prepareBlockChecked(view)
	if err != nil {
		return nil, malformed("block shape", err)
	}
	canonicalBlock, err := codec.MarshalNoEscape(value)
	if err != nil {
		return nil, malformed("block encoding", err)
	}
	body, err := bodyFromValue(value)
	if err != nil {
		return nil, malformed("block body", err)
	}
	if err := validateBlockWireScalars(source); err != nil {
		return nil, malformed("block scalar", err)
	}
	if body.Hash == nil {
		return nil, malformed("full block missing hash", nil)
	}
	if *body.Hash != head.Hash() {
		return nil, malformed("wire hash disagrees with computed header hash", nil)
	}
	if err := bindBlockRequest(req, head, *body.Hash, byHash); err != nil {
		return nil, err
	}

	txs := make(protocol.Transactions, 0)
	if hashes := value.Transactions.TransactionHashes; hashes != nil && len(*hashes) != 0 {
		return nil, malformed("transactions are hash-only", nil)
	}
	if rows := value.Transactions.FullTransactions; rows != nil {
		for i, item := range *rows {
			tx, err := transaction.AdmitBlockValue(item, head, i)
			if err != nil {
				return nil, malformed(fmt.Sprintf("transaction %d", i), err)
			}
			txs = append(txs, tx)
		}
	}
	if got, err := protocol.TransactionRoot(txs); err != nil || got != head.TxHash {
		return nil, malformed("transactions root mismatch", nil)
	}

	for _, field := range []string{"transactions", "uncles"} {
		item, present := source[field]
		if !present || string(item) == "null" {
			return nil, malformed("full block missing "+field, nil)
		}
	}
	withdrawalsPresent := source["withdrawals"] != nil
	if head.WithdrawalsHash == nil {
		if withdrawalsPresent && string(source["withdrawals"]) != "null" {
			return nil, malformed("withdrawals supplied before withdrawals fork", nil)
		}
	} else {
		if !withdrawalsPresent || string(source["withdrawals"]) == "null" {
			return nil, malformed("withdrawals missing for header commitment", nil)
		}
		for i, withdrawal := range body.Withdrawals {
			if withdrawal == nil {
				return nil, malformed(fmt.Sprintf("withdrawal %d is null", i), nil)
			}
		}
		got := protocol.WithdrawalRoot(body.Withdrawals)
		if got != *head.WithdrawalsHash {
			return nil, malformed("withdrawals root mismatch", nil)
		}
	}

	if len(body.UncleHashes) > MaxUncles {
		return nil, malformed(fmt.Sprintf("uncle count %d exceeds limit %d", len(body.UncleHashes), MaxUncles), nil)
	}

	// An empty uncle list is legal when the header's uncle root is empty,
	// including an empty post-merge block. A non-empty list against that
	// root is not. This is per-response integrity, not a completeness claim.
	if head.UncleHash == protocol.EmptyUncleHash {
		if len(body.UncleHashes) != 0 {
			return nil, malformed("uncle list is non-empty for empty uncle root", nil)
		}
		return &FullBlock{canonical: canonicalBlock}, nil
	}
	if len(body.UncleHashes) == 0 {
		return nil, malformed("uncle list missing for non-empty uncle root", nil)
	}
	if call == nil {
		return nil, malformed("uncle loader unavailable", nil)
	}
	// Keep only the final compact evidence array. Reserve the closing bracket
	// on each check so oversized evidence cannot trigger another dependency.
	uncleEvidence := make(json.RawMessage, 1, MaxUncleEvidenceBytes)
	uncleEvidence[0] = '['
	uncleHeaders := make([]*protocol.Header, len(body.UncleHashes))
	for i, expected := range body.UncleHashes {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		rawUncle, err := call(ctx, "eth_getUncleByBlockHashAndIndex", []any{body.Hash.Hex(), fmt.Sprintf("0x%x", i)})
		if err != nil {
			return nil, fmt.Errorf("uncle %d: %w", i, err)
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if len(rawUncle) > MaxHeaderBytes {
			return nil, fmt.Errorf("local_method_cap: uncle %d header exceeds %d bytes: %w", i, MaxHeaderBytes, rpc.ErrMemoryBudget)
		}
		uncleView, err := jsonsafe.Parse(rawUncle)
		if err != nil {
			return nil, malformed(fmt.Sprintf("uncle %d JSON", i), err)
		}
		if uncleView.Kind() == 'n' {
			return nil, malformed(fmt.Sprintf("uncle %d is null", i), nil)
		}
		uncle, err := objectheader.DecodeChecked(uncleView)
		if err != nil {
			return nil, malformed(fmt.Sprintf("uncle %d header", i), err)
		}
		if uncle.Hash() != expected {
			return nil, malformed(fmt.Sprintf("uncle %d hash mismatch", i), nil)
		}
		// Preserve json.Marshal([]json.RawMessage)'s evidence spelling,
		// including HTML escaping of provider extension strings.
		encoded, err := json.Marshal(rawUncle)
		if err != nil {
			return nil, malformed(fmt.Sprintf("uncle %d evidence", i), err)
		}
		separator := 0
		if i > 0 {
			separator = 1
		}
		if len(encoded) > MaxUncleEvidenceBytes-len(uncleEvidence)-separator-1 {
			return nil, fmt.Errorf("local_method_cap: uncle evidence exceeds %d bytes: %w", MaxUncleEvidenceBytes, rpc.ErrMemoryBudget)
		}
		if separator != 0 {
			uncleEvidence = append(uncleEvidence, ',')
		}
		uncleEvidence = append(uncleEvidence, encoded...)
		uncleHeaders[i] = uncle
	}
	if got := protocol.CalcUncleHash(uncleHeaders); got != head.UncleHash {
		return nil, malformed("uncle root mismatch", nil)
	}
	uncleEvidence = append(uncleEvidence, ']')
	return &FullBlock{canonical: canonicalBlock, uncles: uncleEvidence}, nil
}

// bodyFromValue reuses the official model for the native commitment inputs.
func bodyFromValue(value ethapi.Block) (blockWire, error) {
	hash := protocol.HexToHash(string(value.Hash))
	body := blockWire{Hash: &hash, UncleHashes: make([]protocol.Hash, len(value.Uncles))}
	for i, item := range value.Uncles {
		body.UncleHashes[i] = protocol.HexToHash(string(item))
	}
	if value.Withdrawals != nil {
		body.Withdrawals = make([]*protocol.Withdrawal, len(*value.Withdrawals))
		for i, item := range *value.Withdrawals {
			var err error
			body.Withdrawals[i], err = fromrpc.Withdrawal(item)
			if err != nil {
				return blockWire{}, err
			}
		}
	}
	return body, nil
}

// validateBlockWireScalars applies context-sensitive wire checks to fields
// that are present in a block response. Fork-specific optional fields remain
// optional; their presence still cannot bypass the scalar contract.
func validateBlockWireScalars(obj map[string]json.RawMessage) error {
	for _, field := range []string{"hash", "parentHash", "sha3Uncles", "transactionsRoot", "stateRoot", "receiptsRoot", "withdrawalsRoot", "parentBeaconBlockRoot", "requestsHash"} {
		if value, ok := obj[field]; ok && !codec.IsJSONNull(value) {
			if _, err := codec.ValidateWireFixedHex(value, 64, field); err != nil {
				return fmt.Errorf("%s: %w", field, err)
			}
		}
	}
	for _, field := range []string{"number", "gasLimit", "gasUsed", "timestamp", "size", "baseFeePerGas", "blobGasUsed", "excessBlobGas"} {
		if value, ok := obj[field]; ok && !codec.IsJSONNull(value) {
			if _, err := codec.NormalizeWireQuantity(value); err != nil {
				return fmt.Errorf("%s: %w", field, err)
			}
		}
	}
	if value, ok := obj["logsBloom"]; ok && !codec.IsJSONNull(value) {
		if _, err := codec.ValidateWireFixedHex(value, 512, "logsBloom"); err != nil {
			return err
		}
	}
	if value, ok := obj["nonce"]; ok && !codec.IsJSONNull(value) {
		if _, err := codec.ValidateWireFixedHex(value, 16, "nonce"); err != nil {
			return err
		}
	}
	if value, ok := obj["extraData"]; ok && !codec.IsJSONNull(value) {
		if _, err := codec.NormalizeWireData(value); err != nil {
			return fmt.Errorf("extraData: %w", err)
		}
	}
	if value, ok := obj["miner"]; ok && !codec.IsJSONNull(value) {
		if _, err := codec.ValidateWireFixedHex(value, 40, "miner"); err != nil {
			return err
		}
	}
	return nil
}

func bindBlockRequest(req rpc.Request, head *protocol.Header, hash protocol.Hash, byHash bool) error {
	if len(req.Params) == 0 {
		return fmt.Errorf("%w: block request has no reference", rpc.ErrInvalidRequest)
	}
	ref, ok := req.Params[0].(string)
	if !ok {
		return fmt.Errorf("%w: block reference is not a string", rpc.ErrInvalidRequest)
	}
	ref = strings.ToLower(ref)
	if byHash {
		if !protocol.IsHexHash(ref) || protocol.HexToHash(ref) != hash {
			return malformed("block hash does not match requested hash", nil)
		}
		return nil
	}
	if ref == "latest" || ref == "safe" || ref == "finalized" || ref == "pending" {
		return nil
	}
	if !strings.HasPrefix(ref, "0x") {
		return nil
	}
	var n big.Int
	if _, ok := n.SetString(strings.TrimPrefix(ref, "0x"), 16); !ok || head.Number == nil || n.Cmp(head.Number) != 0 {
		return malformed("block number does not match requested number", nil)
	}
	return nil
}

func malformed(what string, cause error) error {
	if cause == nil {
		return fmt.Errorf("%w: %s", rpc.ErrMalformedResponse, what)
	}
	return fmt.Errorf("%w: %s: %w", rpc.ErrMalformedResponse, what, cause)
}
