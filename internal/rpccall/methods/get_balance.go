package methods

import (
	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
)

// MethodGetBalance is the JSON-RPC method spelling this file owns: the
// account balance read.
const MethodGetBalance = "eth_getBalance"

// getBalanceSpec is the method's execution contract: canonical quantity
// comparison over the strict resolver, a moving reference riding the block
// parameter, and pending observed as a source-local read. No whole-key
// compatibility correction applies to this method.
func getBalanceSpec() adjudication.ReadPlan {
	return adjudication.ReadPlan{
		Method:   MethodGetBalance,
		Workload: adjudication.WorkloadSmall, Engine: adjudication.NewCheckedStrictEngine(standardQuantityProcessing(MethodGetBalance), adjudication.
				RuleCompareQuantity), Normalize: standardQuantityResult(MethodGetBalance),

		Reference: ReferenceSpec{Kind: ReferenceShapeHashAt, Positions: []int{1}, EIP1898: true},
		Pending:   PendingSpec{Mode: PendingObserve, Pos: 1},
	}
}

func getBalanceDescriptor() MethodDescriptor {
	return MethodDescriptor{
		Adapter:   "BalanceAt",
		Alignment: "v1.17.10",
	}
}
