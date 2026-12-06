package methods

import (
	"context"
	"encoding/json"

	"github.com/codermaybe/ethguard/internal/ethobject/transaction"
	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/rpc"
)

const MethodGetTransactionByHash = "eth_getTransactionByHash"

func transactionByHashSpec() MethodSpec {
	return MethodSpec{
		Method:       MethodGetTransactionByHash,
		Workload:     adjudication.WorkloadDynamic,
		RequestFacts: transactionByHashRequestFacts,
		Resolver:     ResolverStrict,
		Normalize:    normalizeTransactionByHash,
		// KeySource is canonical-bytes: the comparison key is the encoder's
		// output. The normalizer returns exactly those bytes for this method,
		// so the clusters are unchanged — the declaration converges the
		// metadata with the processing route, which clusters on canonical
		// bytes by construction. The within-cluster encoding guard becomes
		// trivially true under this declaration; the commit kernel still
		// carries it for narrow-key methods.
		KeySource:        adjudication.RuleKeyCanonicalBytes,
		CompareKind:      adjudication.RuleCompareMethodSpecific,
		ProcessCanonical: processTransactionByHash,
		Reference:        ReferenceSpec{ImplicitTag: "latest"},
		Bind:             bindInclusion,
	}
}

func transactionByHashDescriptor() MethodDescriptor {
	return MethodDescriptor{
		Adapter:   "TransactionByHash",
		Alignment: "v1.17.10",
	}
}

// processTransactionByHash is the method's canonical processing entry: one
// run validates the concrete official shape and prepares the candidate,
// binds it to the requested
// hash, and hands out the immutable canonical result. The canonical bytes are
// both the comparison key and the committed value; no additional admission
// evidence is needed.
func processTransactionByHash(_ context.Context, req rpc.Request, value json.RawMessage, _ rpc.AdmissionCaller) (adjudication.CanonicalResult, error) {
	candidate, err := prepareTransactionCandidateByHash(value)
	if err != nil {
		return adjudication.CanonicalResult{}, err
	}
	if err := candidate.AdmitByHash(req); err != nil {
		return adjudication.CanonicalResult{}, err
	}
	return adjudication.NewCanonicalResult(candidate.Canonical(), nil)
}

// prepareTransactionCandidateByHash validates the unmodified response.
func prepareTransactionCandidateByHash(value json.RawMessage) (transaction.Candidate, error) {
	return transaction.Prepare(value)
}

func normalizeTransactionByHash(value json.RawMessage) (string, error) {
	candidate, err := prepareTransactionByHash(value)
	return string(candidate), err
}

// prepareTransactionByHash returns only the validated concrete official result.
func prepareTransactionByHash(value json.RawMessage) (json.RawMessage, error) {
	candidate, err := prepareTransactionCandidateByHash(value)
	if err != nil {
		return nil, err
	}
	return candidate.Canonical(), nil
}

// transactionByHashRequestFacts reserves the same-source block lookup for inclusion binding.
func transactionByHashRequestFacts(rpc.Request) (adjudication.WorkloadFacts, error) {
	return adjudication.WorkloadFacts{Dependencies: 1}, nil
}
