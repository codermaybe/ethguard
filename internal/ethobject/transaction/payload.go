package transaction

import (
	"fmt"

	"github.com/codermaybe/ethguard/ethapi"
	"github.com/codermaybe/ethguard/internal/protocol"
	"github.com/codermaybe/ethguard/internal/protocol/fromrpc"
	"github.com/codermaybe/ethguard/rpc"
)

// DeclaredHash returns the declared hash of the selected public union branch.
// Every branch carries exactly one hash member; a zero-selected or
// multi-selected directly constructed value is rejected here instead of
// silently projecting the first branch.
func DeclaredHash(tx *ethapi.Transaction) (ethapi.Hash, error) {
	if tx == nil {
		return "", fmt.Errorf("nil transaction")
	}
	selected := 0
	var declared ethapi.Hash
	if tx.Signed7702Transaction != nil {
		selected++
		declared = tx.Signed7702Transaction.Hash
	}
	if tx.Signed4844Transaction != nil {
		selected++
		declared = tx.Signed4844Transaction.Hash
	}
	if tx.Signed1559Transaction != nil {
		selected++
		declared = tx.Signed1559Transaction.Hash
	}
	if tx.Signed2930Transaction != nil {
		selected++
		declared = tx.Signed2930Transaction.Hash
	}
	if tx.SignedLegacyTransaction != nil {
		selected++
		declared = tx.SignedLegacyTransaction.Hash
	}
	if selected != 1 {
		return "", fmt.Errorf("transaction union has %d selected branches", selected)
	}
	return declared, nil
}

// PayloadFromValue projects a checked official transaction into protocol inputs,
// requires a signature, and verifies the value's own declared payload hash.
// checked must be the constructor's canonical copy, not an arbitrary
// caller-constructed public struct. This entry adds no JSON parsing or admission
// checks. Failures retain the response-error classification; caller-input
// boundaries must re-attribute them to ErrInvalidRequest.
func PayloadFromValue(checked ethapi.Transaction) (*protocol.Transaction, error) {
	tx, _, err := payloadFromValue(checked)
	return tx, err
}

// payloadFromValue owns the signed consensus encoding used to check the declared
// hash. Callers that also need a trie value can consume it without re-encoding;
// PayloadFromValue releases it instead of retaining it on the returned payload.
func payloadFromValue(checked ethapi.Transaction) (*protocol.Transaction, []byte, error) {
	declared, err := DeclaredHash(&checked)
	if err != nil {
		return nil, nil, fmt.Errorf("%w: transaction payload: %w", rpc.ErrMalformedResponse, err)
	}
	tx, err := fromrpc.Transaction(checked)
	if err != nil {
		return nil, nil, fmt.Errorf("%w: transaction payload: %w", rpc.ErrMalformedResponse, err)
	}
	if !querySignaturePresent(tx) {
		return nil, nil, fmt.Errorf("%w: transaction without signature", rpc.ErrMalformedResponse)
	}
	consensus, err := tx.ConsensusBytes()
	if err != nil {
		return nil, nil, fmt.Errorf("%w: transaction payload: %w", rpc.ErrMalformedResponse, err)
	}
	computed := protocol.Keccak(consensus)
	if computed != protocol.HexToHash(string(declared)) {
		return nil, nil, fmt.Errorf("%w: wire hash %s disagrees with computed transaction hash %s",
			rpc.ErrMalformedResponse, declared, computed)
	}
	return tx, consensus, nil
}

func querySignaturePresent(tx *protocol.Transaction) bool {
	_, r, s := tx.RawSignatureValues()
	return r != nil && s != nil && r.Sign() != 0 && s.Sign() != 0
}
