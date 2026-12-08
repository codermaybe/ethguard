package methods

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/codermaybe/ethguard/internal/ethobject/transaction"
	"github.com/codermaybe/ethguard/internal/jsonsafe"
	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/rpc"
)

const MethodGetTransactionByBlockHashAndIndex = "eth_getTransactionByBlockHashAndIndex"

func transactionInBlockSpec() MethodSpec {
	return MethodSpec{
		Method:    MethodGetTransactionByBlockHashAndIndex,
		Workload:  adjudication.WorkloadDynamic,
		Resolver:  ResolverStrict,
		Normalize: normalizeTransactionInBlock,
		// KeySource is canonical-bytes for the same convergence as by-hash:
		// the normalizer returns the encoder's bytes, so the clusters and
		// their ordering are unchanged while the declared key source now
		// names what the route actually compares.
		KeySource:        adjudication.RuleKeyCanonicalBytes,
		CompareKind:      adjudication.RuleCompareMethodSpecific,
		ProcessCanonical: processTransactionInBlock,
	}
}

func transactionInBlockDescriptor() MethodDescriptor {
	return MethodDescriptor{
		Adapter:   "TransactionInBlock",
		Alignment: "v1.17.10",
	}
}

// processTransactionInBlock is the method's canonical processing entry. Its
// acceptance rides the shared object encoding and the official schema
// branches, with this method's mined-only condition: a transaction addressed
// by block hash and index is by definition included, so a null inclusion
// context cannot satisfy the request. No whole-key compatibility correction
// applies here — by-hash's pending timestamp derivation is not this method's
// rule and is not copied.
func processTransactionInBlock(_ context.Context, req rpc.Request, value jsonsafe.Value, _ rpc.AdmissionCaller) (adjudication.CanonicalResult, error) {
	candidate, err := transaction.PrepareChecked(value)
	if err != nil {
		return adjudication.CanonicalResult{}, err
	}
	if err := requireMinedTransaction(candidate); err != nil {
		return adjudication.CanonicalResult{}, err
	}
	if _, err := candidate.AdmitInBlock(req); err != nil {
		return adjudication.CanonicalResult{}, err
	}
	return adjudication.NewCanonicalResultOwned(candidate.Canonical(), nil)
}

// requireMinedTransaction uses the checked query model's inclusion consistency:
// preparation requires all four mined members together, so no second schema
// construction or canonical copy is needed to enforce this method's policy.
func requireMinedTransaction(candidate transaction.Candidate) error {
	if candidate.Pending() {
		return fmt.Errorf("%w: pending transaction has no requested block/index", rpc.ErrMalformedResponse)
	}
	return nil
}

func normalizeTransactionInBlock(value json.RawMessage) (string, error) {
	candidate, err := prepareTransactionInBlock(value)
	return string(candidate), err
}

// prepareTransactionInBlock supplies the standalone normalizer with the
// canonical bytes of a prepared, mined transaction.
func prepareTransactionInBlock(value json.RawMessage) (json.RawMessage, error) {
	candidate, err := transaction.Prepare(value)
	if err != nil {
		return nil, err
	}
	if err := requireMinedTransaction(candidate); err != nil {
		return nil, err
	}
	return candidate.Canonical(), nil
}
