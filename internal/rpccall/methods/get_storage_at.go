package methods

import (
	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
)

// MethodGetStorageAt is the JSON-RPC method spelling this file owns: the
// contract storage slot read.
const MethodGetStorageAt = "eth_getStorageAt"

// getStorageAtSpec is the method's execution contract: canonical storage-word
// comparison over the strict resolver, a moving reference riding the block
// parameter, and pending observed as a source-local read. No whole-key
// compatibility correction applies to this method.
func getStorageAtSpec() adjudication.ReadPlan {
	return adjudication.ReadPlan{
		Method:   MethodGetStorageAt,
		Workload: adjudication.WorkloadSmall, Engine: adjudication.NewCheckedStrictEngine(standardDataProcessing(MethodGetStorageAt, 32), adjudication.
				RuleCompareMethodSpecific), Normalize: standardDataResult(MethodGetStorageAt, 32),

		Reference: ReferenceSpec{Kind: ReferenceShapeHashAt, Positions: []int{2}, EIP1898: true},
		Pending:   PendingSpec{Mode: PendingObserve, Pos: 2},
	}
}

func getStorageAtDescriptor() MethodDescriptor {
	return MethodDescriptor{
		Adapter:   "StorageAt",
		Alignment: "v1.17.10",
	}
}
