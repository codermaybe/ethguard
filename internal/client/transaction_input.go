package client

import (
	"fmt"

	"github.com/codermaybe/ethguard/ethapi"
	"github.com/codermaybe/ethguard/internal/ethobject/hexcompat"
	transactionobject "github.com/codermaybe/ethguard/internal/ethobject/transaction"
	"github.com/codermaybe/ethguard/internal/protocol"
	"github.com/codermaybe/ethguard/internal/rpcschema/codec"
	"github.com/codermaybe/ethguard/rpc"
)

// transactionPayload re-validates a caller-constructed public transaction
// and returns its native protocol payload for hash computation and sender
// binding. The constructor's canonical copy is what gets bridged: a directly
// constructed value is re-parsed through the generated schema, canonicalized,
// and the declared hash of that checked copy is
// compared against the recomputed signed-payload hash — so a
// case-equivalent spelling succeeds and a genuinely mismatched hash fails.
// nil, a zero-selected or multi-selected union, an illegal branch structure,
// or any payload violation is an input error (ErrInvalidRequest) rejected
// before any network contact; the response decoders keep their own
// response-error classification.
func (e *execution) transactionPayload(tx *ethapi.Transaction) (*protocol.Transaction, error) {
	release, err := e.reservation.AcquireProcessing(e.ctx)
	if err != nil {
		return nil, err
	}
	defer release()
	return transactionPayload(tx)
}

func transactionPayload(tx *ethapi.Transaction) (*protocol.Transaction, error) {
	if tx == nil {
		return nil, fmt.Errorf("ethguard: nil transaction: %w", rpc.ErrInvalidRequest)
	}
	raw, err := codec.MarshalNoEscape(*tx)
	if err != nil {
		return nil, fmt.Errorf("ethguard: transaction union: %v: %w", err, rpc.ErrInvalidRequest)
	}
	candidate, err := hexcompat.Transaction(raw)
	if err != nil {
		return nil, fmt.Errorf("ethguard: transaction candidate: %v: %w", err, rpc.ErrInvalidRequest)
	}
	checked, err := ethapi.NewTransaction(candidate)
	if err != nil {
		return nil, fmt.Errorf("ethguard: transaction structure: %v: %w", err, rpc.ErrInvalidRequest)
	}
	payload, err := transactionobject.PayloadFromValue(checked)
	if err != nil {
		// The caller's bytes are the input here, not a provider response:
		// re-attribute the failure to the input-error class while keeping
		// the diagnostics.
		return nil, fmt.Errorf("ethguard: invalid transaction input: %v: %w", err, rpc.ErrInvalidRequest)
	}
	return payload, nil
}
