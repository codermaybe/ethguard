package methods

import (
	"github.com/codermaybe/ethguard/ethapi"
	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/internal/rpcschema/codec"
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
		Method:       MethodMaxPriorityFeePerGas,
		Workload:     adjudication.WorkloadSmall,
		RequestFacts: requestFactsFor(MethodMaxPriorityFeePerGas),
		Resolver:     ResolverMedian,
		Normalize:    standardQuantityResult(ethapi.NewMaxPriorityFeePerGasResult, codec.FoldWireHexCase),
		Encode:       standardQuantityEncoding(ethapi.NewMaxPriorityFeePerGasResult, codec.FoldWireHexCase),
		CompareKind:  adjudication.RuleCompareQuantity,
	}
}

func maxPriorityFeePerGasDescriptor() MethodDescriptor {
	return MethodDescriptor{
		Adapter:   "SuggestGasTipCap",
		Alignment: "v1.17.10",
	}
}
