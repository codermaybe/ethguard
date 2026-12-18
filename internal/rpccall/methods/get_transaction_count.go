package methods

import (
	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
)

// MethodGetTransactionCount is the JSON-RPC method spelling this file owns:
// the account nonce read. It is distinct from
// eth_getBlockTransactionCountByHash, which counts transactions in a block.
const MethodGetTransactionCount = "eth_getTransactionCount"

// getTransactionCountSpec is the method's execution contract: canonical
// quantity comparison over the strict resolver, a moving reference riding
// the block parameter, and pending observed as a source-local read. No
// whole-key compatibility correction applies to this method.
func getTransactionCountSpec() adjudication.ReadPlan {
	return adjudication.ReadPlan{
		Method:   MethodGetTransactionCount,
		Workload: adjudication.WorkloadSmall, Engine: adjudication.NewCheckedStrictEngine(standardQuantityProcessing(MethodGetTransactionCount),
			adjudication.
				RuleCompareQuantity), Normalize: standardQuantityResult(MethodGetTransactionCount),

		Reference: ReferenceSpec{Kind: ReferenceShapeHashAt, Positions: []int{1}, EIP1898: true},
		Pending:   PendingSpec{Mode: PendingObserve, Pos: 1},
	}
}

func getTransactionCountDescriptor() MethodDescriptor {
	return MethodDescriptor{
		Adapter:   "NonceAt",
		Alignment: "v1.17.10",
	}
}
