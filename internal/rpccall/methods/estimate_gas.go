package methods

import (
	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
)

// MethodEstimateGas is the JSON-RPC method spelling this file owns: the gas
// estimate read.
const MethodEstimateGas = "eth_estimateGas"

// estimateGasSpec is the method's execution contract: quantity sampling over
// the median resolver with a moving reference riding the block parameter.
// Provider revert shapes stay provider-local estimates, not execution
// observations. No whole-key compatibility correction applies to this
// method.
func estimateGasSpec() adjudication.ReadPlan {
	return adjudication.ReadPlan{
		Method:    MethodEstimateGas,
		Workload:  adjudication.WorkloadDynamic,
		Engine:    adjudication.NewCheckedMedianEngine(medianQuantityProcessing(MethodEstimateGas)),
		Normalize: standardQuantityResult(MethodEstimateGas),

		Reference: ReferenceSpec{Kind: ReferenceShapeHashAt, Positions: []int{1}, EIP1898: true, DefaultTag: "latest"},
		Pending:   PendingSpec{Mode: PendingObserve, Pos: 1},
	}
}

func estimateGasDescriptor() MethodDescriptor {
	return MethodDescriptor{
		Adapter:   "EstimateGas",
		Alignment: "v1.17.10",
	}
}
