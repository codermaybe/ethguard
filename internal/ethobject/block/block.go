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
// The transaction view deliberately decodes the canonical Block representation,
// not the separate transaction candidates used to verify its trie commitment.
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
// The stored bytes have already passed object admission; delivery projects the
// selected official branch without repeating mask/compatibility preparation.
// This delivery step is separate from admission: methods that only consume
// evidence do not pay for it or acquire an additional failure stage.
func (b *FullBlock) Transactions() (protocol.Transactions, error) {
	rows, err := transactionArray(b.canonical)
	if err != nil {
		return nil, err
	}
	txs := make(protocol.Transactions, 0)
	if rows.Kind() == 0 {
		return txs, nil
	}
	err = rows.Elements(func(_ int, row jsonsafe.Value) error {
		value, err := ethapi.NewTransaction(row.Raw())
		if err != nil {
			return err
		}
		tx, err := fromrpc.Transaction(value)
		if err != nil {
			return err
		}
		txs = append(txs, tx)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return txs, nil
}

// AdmitBlock validates the complete source-local value, request binding and
// body commitments. It retains the canonical value produced by the shape
// check so content delivery can consume it without encoding the original again.
func AdmitBlock(ctx context.Context, req rpc.Request, raw json.RawMessage, byHash bool, call rpc.AdmissionCaller) (*FullBlock, error) {
	canonicalHeader, head, err := objectheader.DecodeWithCanonical(raw)
	if err != nil {
		return nil, malformed("block header", err)
	}
	// Header preparation already checked this same source's syntax, required
	// header fields and commitment. Keep one exact-key view for body presence
	// and scalar checks; the borrowed transaction selection below retains its
	// case-insensitive, document-order matching contract.
	source, err := jsonsafe.ObjectFields(raw)
	if err != nil {
		return nil, malformed("block shape", err)
	}
	// Validate the complete source-local official object before accepting any
	// payload commitment. Required metadata cannot be supplied by another source.
	canonicalBlock := canonicalHeader
	_, hasTransactions := source["transactions"]
	_, hasUncles := source["uncles"]
	if hasTransactions || hasUncles {
		fields, err := jsonsafe.ObjectFields(canonicalHeader)
		if err != nil {
			return nil, malformed("block shape", err)
		}
		canonicalBlock, err = encodeBody(raw, fields)
		if err != nil {
			return nil, malformed("block shape", err)
		}
	}
	// The generated contract canonicalizes only this source's declarations.
	// Native protocol projections consume those bytes, so valid JSON string
	// escapes cannot become a contradictory second wire grammar. Keep original
	// transaction objects separately for Candidate's declaration checks below.
	var body blockWire
	if err := decodeBody(canonicalBlock, &body); err != nil {
		return nil, malformed("block body", err)
	}
	rows, err := transactionArray(raw)
	if err != nil {
		return nil, malformed("block transactions", err)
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
	if rows.Kind() != 0 {
		err = rows.Elements(func(i int, item jsonsafe.Value) error {
			if item.Kind() == 'n' || item.Kind() == '"' {
				return malformed(fmt.Sprintf("transaction %d is hash-only", i), nil)
			}
			candidate, err := transaction.Prepare(item.Raw())
			if err != nil {
				return malformed(fmt.Sprintf("transaction %d", i), err)
			}
			// Candidate validates the source's signed payload and declarations
			// before its canonical bytes cross the native protocol projection. JSON
			// string escapes must not become a second, contradictory wire gate.
			tx, err := candidate.AdmitInBlock(rpc.Request{Params: []any{body.Hash.Hex(), fmt.Sprintf("0x%x", i)}})
			if err != nil {
				return malformed(fmt.Sprintf("transaction %d", i), err)
			}
			canonical := candidate.Canonical()
			if err := bindTransaction(canonical, head, i); err != nil {
				return malformed(fmt.Sprintf("transaction %d context", i), err)
			}
			txs = append(txs, tx)
			return nil
		})
		if err != nil {
			return nil, err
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
		if codec.IsJSONNull(rawUncle) {
			return nil, malformed(fmt.Sprintf("uncle %d is null", i), nil)
		}
		uncle, err := objectheader.Decode(rawUncle)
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

// transactionArray selects the same field as encoding/json's former struct
// decode: case-insensitive matches replace earlier arrays in document order,
// null clears the selection, and a wrongly shaped alias is still an error if
// a later field is valid. Only the selected borrowed view survives selection;
// no unchecked per-element storage is allocated.
func transactionArray(raw json.RawMessage) (jsonsafe.Value, error) {
	value, err := jsonsafe.Parse(raw)
	if err != nil {
		return jsonsafe.Value{}, err
	}
	var selected jsonsafe.Value
	err = value.Members(func(name string, member jsonsafe.Value) error {
		if !strings.EqualFold(name, "transactions") {
			return nil
		}
		switch member.Kind() {
		case '[':
			selected = member
		case 'n':
			selected = jsonsafe.Value{}
		default:
			return fmt.Errorf("transactions: expected array or null")
		}
		return nil
	})
	return selected, err
}

// decodeBody constructs private algorithm inputs from audited native values.
// Raw JSON is decoded only into strings and raw messages, never client-specific objects.
func decodeBody(raw json.RawMessage, out *blockWire) error {
	var body struct {
		Hash        *string           `json:"hash"`
		Uncles      []string          `json:"uncles"`
		Withdrawals []json.RawMessage `json:"withdrawals"`
	}
	if err := json.Unmarshal(raw, &body); err != nil {
		return err
	}
	if body.Hash != nil {
		hash := protocol.HexToHash(*body.Hash)
		out.Hash = &hash
	}
	out.UncleHashes = make([]protocol.Hash, len(body.Uncles))
	for i, h := range body.Uncles {
		out.UncleHashes[i] = protocol.HexToHash(h)
	}
	out.Withdrawals = make([]*protocol.Withdrawal, len(body.Withdrawals))
	for i, row := range body.Withdrawals {
		v, err := ethapi.NewWithdrawal(row)
		if err != nil {
			return err
		}
		out.Withdrawals[i], err = fromrpc.Withdrawal(v)
		if err != nil {
			return err
		}
	}
	return nil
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
	return fmt.Errorf("%w: %s: %v", rpc.ErrMalformedResponse, what, cause)
}

// bindTransaction checks the original declarations against the block carrying
// them. Sender syntax and signed-payload hash are checked by the transaction Candidate;
// the sender remains a provider declaration rather than a recovered identity.
func bindTransaction(raw json.RawMessage, head *protocol.Header, index int) error {
	fields, err := jsonsafe.ObjectFields(raw)
	if err != nil {
		return err
	}
	hash, err := codec.ValidateWireFixedHex(fields["blockHash"], 64, "blockHash")
	if err != nil {
		return err
	}
	if protocol.HexToHash(hash) != head.Hash() {
		return fmt.Errorf("blockHash does not match containing block")
	}
	for _, item := range []struct {
		name string
		want string
	}{
		{"blockNumber", head.Number.String()}, {"blockTimestamp", fmt.Sprintf("%d", head.Time)}, {"transactionIndex", fmt.Sprintf("%d", index)},
	} {
		got, err := codec.NormalizeWireQuantity(fields[item.name])
		if err != nil {
			return fmt.Errorf("%s: %w", item.name, err)
		}
		if got != item.want {
			return fmt.Errorf("%s does not match containing block", item.name)
		}
	}
	return nil
}
