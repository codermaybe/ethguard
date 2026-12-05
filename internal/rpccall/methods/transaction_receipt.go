package methods

import (
	"context"
	"encoding/json"

	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"

	receiptobject "github.com/codermaybe/ethguard/internal/ethobject/receipt"
	"github.com/codermaybe/ethguard/internal/ethobject/wiremask"
	"github.com/codermaybe/ethguard/rpc"
)

// MethodGetTransactionReceipt is the JSON-RPC method spelling this file
// owns: the single receipt read.
const MethodGetTransactionReceipt = "eth_getTransactionReceipt"

// getTransactionReceiptSpec is the method's compiled contract: canonical
// receipt-object comparison over the strict resolver with the receipt
// admission binding. No whole-key compatibility correction applies to this
// method.
func getTransactionReceiptSpec() MethodSpec {
	return MethodSpec{
		Method:                 MethodGetTransactionReceipt,
		Workload:               adjudication.WorkloadDynamic,
		RequestFacts:           receiptRequestFacts,
		Resolver:               ResolverStrict,
		Normalize:              normalizeReceiptObject,
		KeySource:              adjudication.RuleKeyCanonicalBytes,
		CompareKind:            adjudication.RuleCompareMethodSpecific,
		ProcessCanonical:       processReceipt,
		Reference:              ReferenceSpec{ImplicitTag: "latest"},
		Bind:                   bindInclusion,
		ObservationProjectorID: ProjectorReceipt,
	}
}

func getTransactionReceiptDescriptor() MethodDescriptor {
	return MethodDescriptor{
		Adapter:   "TransactionReceipt",
		Alignment: "v1.17.10",
	}
}

// processReceipt validates and binds the response, then returns its checked
// canonical bytes for resolution. Failure returns no result; success carries
// no additional admission evidence.
func processReceipt(_ context.Context, req rpc.Request, value json.RawMessage, _ rpc.AdmissionCaller) (adjudication.CanonicalResult, error) {
	canonical, err := receiptobject.PrepareTransaction(req, value)
	if err != nil {
		return adjudication.CanonicalResult{}, err
	}
	return adjudication.NewCanonicalResult(canonical, nil)
}

func normalizeReceiptObject(value json.RawMessage) (string, error) {
	return receiptobject.Normalize(value, wiremask.PruneMethod, MethodGetTransactionReceipt)
}

// receiptRequestFacts reserves the same-source block lookup for inclusion binding.
func receiptRequestFacts(rpc.Request) (adjudication.WorkloadFacts, error) {
	return adjudication.WorkloadFacts{Dependencies: 1}, nil
}
