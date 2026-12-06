package methods

import (
	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
)

// MethodMaxPriorityFeePerGas is the JSON-RPC method spelling this file owns:
// the priority-fee suggestion.
const MethodMaxPriorityFeePerGas = "eth_maxPriorityFeePerGas"

// maxPriorityFeePerGasSpec is the method's compiled contract: quantity
// sampling over the median resolver; the median resolver pins its
// comparison-key class internally. No whole-key compatibility correction
// applies to this method.
func maxPriorityFeePerGasSpec() MethodSpec {
	return MethodSpec{
		Method:         MethodMaxPriorityFeePerGas,
		Workload:       adjudication.WorkloadSmall,
		Resolver:       ResolverMedian,
		ProcessChecked: standardQuantityProcessing(MethodMaxPriorityFeePerGas),
		Normalize:      standardQuantityResult(MethodMaxPriorityFeePerGas),
		Encode:         standardQuantityEncoding(MethodMaxPriorityFeePerGas),
		CompareKind:    adjudication.RuleCompareQuantity,
	}
}

func maxPriorityFeePerGasDescriptor() MethodDescriptor {
	return MethodDescriptor{
		Adapter:   "SuggestGasTipCap",
		Alignment: "v1.17.10",
	}
}
