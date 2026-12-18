package methods

import (
	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
)

// MethodGetCode is the JSON-RPC method spelling this file owns: the account
// code read.
const MethodGetCode = "eth_getCode"

// getCodeSpec is the method's execution contract: canonical DATA comparison
// over the strict resolver, a moving reference riding the block parameter,
// and pending observed as a source-local read. No whole-key compatibility
// correction applies to this method.
func getCodeSpec() adjudication.ReadPlan {
	return adjudication.ReadPlan{
		Method:   MethodGetCode,
		Workload: adjudication.WorkloadDynamic, Engine: adjudication.NewCheckedStrictEngine(standardDataProcessing(MethodGetCode, 0), adjudication.
				RuleCompareMethodSpecific,
		), Normalize: standardDataResult(MethodGetCode, 0),

		Reference: ReferenceSpec{Kind: ReferenceShapeHashAt, Positions: []int{1}, EIP1898: true},
		Pending:   PendingSpec{Mode: PendingObserve, Pos: 1},
	}
}

func getCodeDescriptor() MethodDescriptor {
	return MethodDescriptor{
		Adapter:   "CodeAt",
		Alignment: "v1.17.10",
	}
}
