package methods

import (
	"github.com/codermaybe/ethguard/ethapi"
	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/internal/rpcschema/codec"
)

// MethodBlobBaseFee is the JSON-RPC method spelling this file owns: the
// blob base-fee estimate.
const MethodBlobBaseFee = "eth_blobBaseFee"

// blobBaseFeeSpec is the method's compiled contract: quantity sampling over
// the median resolver; the median resolver pins its comparison-key class
// internally. No whole-key compatibility correction applies to this method.
func blobBaseFeeSpec() MethodSpec {
	return MethodSpec{
		Method:       MethodBlobBaseFee,
		Workload:     adjudication.WorkloadSmall,
		RequestFacts: requestFactsFor(MethodBlobBaseFee),
		Resolver:     ResolverMedian,
		Normalize:    standardQuantityResult(ethapi.NewBlobBaseFeeResult, codec.FoldWireHexCase),
		Encode:       standardQuantityEncoding(ethapi.NewBlobBaseFeeResult, codec.FoldWireHexCase),
		CompareKind:  adjudication.RuleCompareQuantity,
	}
}

func blobBaseFeeDescriptor() MethodDescriptor {
	return MethodDescriptor{
		Alignment: "v1.17.10",
	}
}
