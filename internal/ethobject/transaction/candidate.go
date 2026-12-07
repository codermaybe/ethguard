package transaction

import (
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
	// Both products belong to this single-source preparation. Only canonical
	// bytes enter the cross-source CandidateTable; the typed value is released
	// after protocol checks and request binding.
	canonical json.RawMessage
	value     *ethapi.Transaction
}

// Prepare validates the concrete official shape and retains its typed model
// for protocol calculation. Payload integrity and request binding remain the
// responsibility of AdmitByHash and AdmitInBlock.
func Prepare(raw json.RawMessage) (Candidate, error) {
	view, err := jsonsafe.Parse(raw)
	if err != nil {
		return Candidate{}, fmt.Errorf("%w: transaction JSON: %w", rpc.ErrMalformedResponse, err)
	}
	return PrepareChecked(view)
}

// PrepareChecked consumes the complete response safety gate without rescanning
// the original bytes. Official projection and payload admission remain separate.
func PrepareChecked(view jsonsafe.Value) (Candidate, error) {
	value, canonical, err := prepareValueChecked(view)
	if err != nil {
		return Candidate{}, err
	}
	return Candidate{canonical: canonical, value: value}, nil
}

// DecodeValue checks a raw query response through the same complete admission
// rules as method execution, without binding it to a caller-supplied identity.
func DecodeValue(raw json.RawMessage) (*ethapi.Transaction, bool, error) {
	candidate, err := Prepare(raw)
	if err != nil {
		return nil, false, err
	}
	if candidate.value == nil {
		return nil, false, rpc.ErrNotFound
	}
	if _, err := validatePrepared(candidate); err != nil {
		return nil, false, errors.Join(rpc.ErrMalformedResponse, err)
	}
	return candidate.value, candidate.Pending(), nil
}

// DecodeInBlockValue additionally applies the mined-only block/index binding.
// It verifies the signed payload once and does not recover the declared sender
// or establish a transaction inclusion proof.
func DecodeInBlockValue(raw json.RawMessage, blockHash ethapi.Hash, index uint64) (*ethapi.Transaction, error) {
	candidate, err := Prepare(raw)
	if err != nil {
		return nil, err
	}
	if candidate.value == nil {
		return nil, rpc.ErrNotFound
	}
	if _, err := candidate.AdmitInBlock(rpc.Request{Params: []any{string(blockHash), index}}); err != nil {
		return nil, err
	}
	return candidate.value, nil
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
	if c.value == nil {
		return nil, fmt.Errorf("transaction: absent payload")
	}
	return fromrpc.Transaction(*c.value)
}

// Pending reports whether the candidate's inclusion context is a pending
// state: a non-null candidate whose blockHash is null. The object kernel does
// not act on pending by itself — whether a pending object is acceptable is
// the method's acceptance rule; preparation guarantees the four
// inclusion members agree with each other.
func (c Candidate) Pending() bool {
	return c.value != nil && contextOf(c.value).blockHash == nil
}

// validatedContext is local to one admission call. Retaining the checked
// identity and payload avoids repeated parsing for binding and trie input;
// it does not cache validation or add mutable state to Candidate.
type validatedContext struct {
	hash         protocol.Hash
	payload      *protocol.Transaction
	consensus    []byte
	blockHash    *protocol.Hash
	index        string
	indexPresent bool
}

// validatePrepared reuses the checked typed model for payload and inclusion
// validation. Official key presence and spelling were checked before this
// model was constructed; no original unknown fields enter protocol checks.
func validatePrepared(c Candidate) (validatedContext, error) {
	return validateValue(c.value)
}

func validateValue(value *ethapi.Transaction) (validatedContext, error) {
	if value == nil {
		return validatedContext{}, fmt.Errorf("transaction: absent payload")
	}
	tx, consensus, err := payloadFromValue(*value)
	if err != nil {
		return validatedContext{}, err
	}
	wire := contextOf(value)
	if tx.Type() == protocol.LegacyTxType && tx.Protected() && wire.chainID != nil {
		declared, err := codec.QuantityDecimal(string(*wire.chainID))
		if err != nil || declared != tx.ChainId().String() {
			return validatedContext{}, fmt.Errorf("transaction: chainId does not match signed payload")
		}
	}
	var blockHash *protocol.Hash
	if wire.blockHash != nil {
		if wire.blockNumber == nil || wire.index == nil {
			return validatedContext{}, fmt.Errorf("transaction: incomplete inclusion context")
		}
		hash := protocol.HexToHash(string(*wire.blockHash))
		blockHash = &hash
	}
	var index string
	if wire.index != nil {
		index, err = codec.QuantityDecimal(string(*wire.index))
		if err != nil {
			return validatedContext{}, err
		}
	}
	return validatedContext{hash: protocol.HexToHash(string(wire.hash)), payload: tx, consensus: consensus,
		blockHash: blockHash, index: index, indexPresent: wire.index != nil}, nil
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
