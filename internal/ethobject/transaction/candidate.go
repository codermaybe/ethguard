package transaction

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/codermaybe/ethguard/ethapi"
	"github.com/codermaybe/ethguard/internal/jsonsafe"
	"github.com/codermaybe/ethguard/internal/protocol"
	"github.com/codermaybe/ethguard/internal/protocol/fromrpc"
	"github.com/codermaybe/ethguard/internal/rpcschema/codec"
	"github.com/codermaybe/ethguard/rpc"
)

// Candidate is one response's prepared representation. It is a processed
// value, not an admitted one: request binding happens only through the
// admission entries below, and a candidate carries no cross-call state —
// nothing here caches between invocations, and no candidate method mutates
// the receiver.
type Candidate struct {
	// canonical is the merged canonical bytes: typed values win, members the
	// official mask kept but the typed branch did not express are backfilled
	// from the official projection.
	canonical json.RawMessage
	// fields owns only the original declarations used by admission. Signed
	// payload bytes live in canonical; unknown fields are never retained here.
	fields map[string]json.RawMessage
}

// Prepare runs the object's representation work on one raw response: the
// bounded JSON-safety gate, the official-mask projection with its hex
// canonicalization, the applicable generated-schema parse (unsupported typed
// payloads keep their joined sentinel), the pending/mined consistency guard,
// and the canonical merge. Payload integrity and request binding are checked
// by Candidate.AdmitByHash or Candidate.AdmitInBlock before commitment.
func Prepare(raw json.RawMessage) (Candidate, error) {
	canonical, err := encodeCanonical(raw)
	if err != nil {
		return Candidate{}, err
	}
	return Candidate{canonical: canonical, fields: fieldsOf(raw)}, nil
}

// Canonical returns a copy of the candidate's canonical bytes. The bytes are
// freshly built by Prepare and never aliased with the caller's input, and the
// copy keeps the candidate immutable when a caller writes to the returned
// slice: no read ever changes the candidate's later output.
func (c Candidate) Canonical() json.RawMessage {
	return append(json.RawMessage(nil), c.canonical...)
}

// Calculation constructs the signed-payload algorithm input through the
// audited native model, without invoking geth's JSON acceptance grammar.
func (c Candidate) Calculation() (*protocol.Transaction, error) {
	v, err := ethapi.NewTransaction(c.canonical)
	if err != nil {
		return nil, err
	}
	return fromrpc.Transaction(v)
}

// Pending reports whether the candidate's inclusion context is a pending
// state: a non-null candidate whose blockHash is null. The object kernel does
// not act on pending by itself — whether a pending object is acceptable is
// the method's acceptance rule; the encode merge only guarantees the three
// inclusion members agree with each other.
func (c Candidate) Pending() bool {
	if c.fields == nil {
		return false
	}
	return codec.IsJSONNull(c.fields["blockHash"])
}

// fieldsOf retains independent copies of the few original declarations that
// admission needs. Prepare has already validated the complete source. Borrowed
// views stay local so a candidate neither aliases nor pins a large raw response.
func fieldsOf(raw json.RawMessage) map[string]json.RawMessage {
	value, err := jsonsafe.Parse(raw)
	if err != nil || value.Kind() != '{' {
		return nil
	}
	fields := make(map[string]json.RawMessage, 4)
	_ = value.Members(func(name string, member jsonsafe.Value) error {
		switch name {
		case "hash", "from", "blockHash", "chainId":
			fields[name] = bytes.Clone(member.Raw())
		}
		return nil
	})
	return fields
}

// validatedContext is local to one admission call. Retaining the checked
// identity and payload avoids repeated parsing for binding and trie input;
// it does not cache validation or add mutable state to Candidate.
type validatedContext struct {
	hash         protocol.Hash
	payload      *protocol.Transaction
	blockHash    *protocol.Hash
	index        string
	indexPresent bool
}

// validatePrepared is the object's one full payload validation: the
// native protocol projection of the canonical bytes, the declared-hash
// grammar and payload match, the declared sender grammar, the signature
// presence, the protected-legacy chainId declaration, and the inclusion
// context grammar. Wire grammar checks use the original exact-key field view.
// The canonical payload and context are each decoded once here, without a
// re-encode or second schema parse. Admission classifies these failures with
// rpc.ErrMalformedResponse, then reuses the checked context for binding.
func validatePrepared(c Candidate) (validatedContext, error) {
	tx, err := c.Calculation()
	if err != nil {
		return validatedContext{}, fmt.Errorf("transaction: invalid payload: %w", err)
	}
	var wireValue struct {
		Hash             *string         `json:"hash"`
		From             *string         `json:"from"`
		BlockHash        *string         `json:"blockHash"`
		BlockNumber      json.RawMessage `json:"blockNumber"`
		TransactionIndex json.RawMessage `json:"transactionIndex"`
	}
	if err := json.Unmarshal(c.canonical, &wireValue); err != nil {
		return validatedContext{}, fmt.Errorf("transaction: invalid context: %w", err)
	}
	if wireValue.Hash == nil {
		return validatedContext{}, fmt.Errorf("transaction: missing hash")
	}
	if _, err := codec.ValidateWireFixedHex(c.fields["hash"], 64, "hash"); err != nil {
		return validatedContext{}, fmt.Errorf("transaction: hash: %w", err)
	}
	declaredHash := protocol.HexToHash(*wireValue.Hash)
	if _, matches := matchPayloadHash(tx, declaredHash); !matches {
		return validatedContext{}, fmt.Errorf("transaction: hash does not match signed payload")
	}
	if tx.Type() == protocol.LegacyTxType && tx.Protected() {
		if declared, exists := c.fields["chainId"]; exists {
			chainID, err := codec.NormalizeWireQuantity(declared)
			if err != nil {
				return validatedContext{}, fmt.Errorf("transaction: chainId: %w", err)
			}
			if chainID != tx.ChainId().String() {
				return validatedContext{}, fmt.Errorf("transaction: chainId does not match signed payload")
			}
		}
	}
	if wireValue.From == nil {
		return validatedContext{}, fmt.Errorf("transaction: missing sender")
	}
	if _, err := codec.ValidateWireFixedHex(c.fields["from"], 40, "from"); err != nil {
		return validatedContext{}, fmt.Errorf("transaction: from: %w", err)
	}
	if !querySignaturePresent(tx) {
		return validatedContext{}, fmt.Errorf("transaction: missing signature")
	}
	blockSet, indexSet := codec.PresentNonNull(wireValue.BlockNumber), codec.PresentNonNull(wireValue.TransactionIndex)
	if blockSet {
		if _, err := codec.NormalizeWireQuantity(wireValue.BlockNumber); err != nil {
			return validatedContext{}, fmt.Errorf("transaction: blockNumber: %w", err)
		}
	}
	var index string
	if indexSet {
		var err error
		index, err = codec.NormalizeWireQuantity(wireValue.TransactionIndex)
		if err != nil {
			return validatedContext{}, fmt.Errorf("transaction: transactionIndex: %w", err)
		}
	}
	if wireValue.BlockHash != nil {
		if _, err := codec.ValidateWireFixedHex(c.fields["blockHash"], 64, "blockHash"); err != nil {
			return validatedContext{}, fmt.Errorf("transaction: blockHash: %w", err)
		}
	}
	if wireValue.BlockHash != nil && (!blockSet || !indexSet) {
		return validatedContext{}, fmt.Errorf("transaction: incomplete inclusion context")
	}
	var blockHash *protocol.Hash
	if wireValue.BlockHash != nil {
		v := protocol.HexToHash(*wireValue.BlockHash)
		blockHash = &v
	}
	return validatedContext{hash: declaredHash, payload: tx, blockHash: blockHash, index: index, indexPresent: indexSet}, nil
}

// AdmitByHash binds a prepared candidate to a by-hash request. A root null
// needs no binding, a request error
// precedes any payload verdict, the object's payload validation runs once,
// and the declared hash must equal the requested hash. The candidate is not
// mutated and no successful value is produced — binding success is the
// method processor's signal to commit the canonical bytes.
func (c Candidate) AdmitByHash(req rpc.Request) error {
	if codec.IsJSONNull(c.canonical) {
		return nil
	}
	want, err := requestedHash(req)
	if err != nil {
		return err
	}
	context, err := validatePrepared(c)
	if err != nil {
		return errors.Join(rpc.ErrMalformedResponse, err)
	}
	if context.hash != want {
		return fmt.Errorf("%w: transaction hash does not match requested hash", rpc.ErrMalformedResponse)
	}
	return nil
}

// AdmitInBlock binds a prepared candidate to a block-hash-and-index request.
// The order is root null, request grammar, payload validation, then inclusion
// binding. Payload validation checks the declared hash against the signed
// transaction; inclusion binding checks the requested block hash and index.
// On success it returns the checked payload for this admission, not a cache.
func (c Candidate) AdmitInBlock(req rpc.Request) (*protocol.Transaction, error) {
	if codec.IsJSONNull(c.canonical) {
		return nil, nil
	}
	if len(req.Params) != 2 {
		return nil, fmt.Errorf("%w: expected block hash and transaction index", rpc.ErrInvalidRequest)
	}
	wantHash, err := requestBlockHash(req.Params[0])
	if err != nil {
		return nil, err
	}
	wantIndex, err := requestIndex(req.Params[1])
	if err != nil {
		return nil, err
	}
	context, err := validatePrepared(c)
	if err != nil {
		return nil, errors.Join(rpc.ErrMalformedResponse, err)
	}
	if context.blockHash == nil || *context.blockHash != wantHash {
		return nil, fmt.Errorf("%w: transaction block hash does not match requested block", rpc.ErrMalformedResponse)
	}
	if !context.indexPresent {
		return nil, fmt.Errorf("%w: transaction missing index", rpc.ErrMalformedResponse)
	}
	if context.index != fmt.Sprintf("%d", wantIndex) {
		return nil, fmt.Errorf("%w: transaction index does not match requested index", rpc.ErrMalformedResponse)
	}
	return context.payload, nil
}
