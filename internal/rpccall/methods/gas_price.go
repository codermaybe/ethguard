package methods

import (
	"github.com/codermaybe/ethguard/ethapi"
	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/internal/rpcschema/codec"
)

// MethodGasPrice is the JSON-RPC method spelling this file owns: the node's
// price suggestion.
const MethodGasPrice = "eth_gasPrice"

// gasPriceSpec is the method's compiled contract: quantity sampling over the
// median resolver; the median resolver pins its comparison-key class
// internally. No whole-key compatibility correction applies to this method.
func gasPriceSpec() MethodSpec {
	return MethodSpec{
		Method:       MethodGasPrice,
		Workload:     adjudication.WorkloadSmall,
		RequestFacts: requestFactsFor(MethodGasPrice),
		Resolver:     ResolverMedian,
		Normalize:    standardQuantityResult(ethapi.NewGasPriceResult, codec.FoldWireHexCase),
		Encode:       standardQuantityEncoding(ethapi.NewGasPriceResult, codec.FoldWireHexCase),
		CompareKind:  adjudication.RuleCompareQuantity,
	}
}

func gasPriceDescriptor() MethodDescriptor {
	return MethodDescriptor{
		Adapter:   "SuggestGasPrice",
		Alignment: "v1.17.10",
	}
}
