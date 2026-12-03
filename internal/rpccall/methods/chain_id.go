package methods

import (
	"github.com/codermaybe/ethguard/ethapi"
	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/internal/rpcschema/codec"
)

// MethodChainID is the JSON-RPC method spelling this file owns: the chain
// identity read.
const MethodChainID = "eth_chainId"

// chainIDSpec is the method's compiled contract: canonical quantity
// comparison over the strict resolver, no reference, no pending handling.
// No whole-key compatibility correction applies to this method.
func chainIDSpec() MethodSpec {
	return MethodSpec{
		Method:      MethodChainID,
		Workload:    adjudication.WorkloadQuantityNoParams,
		Resolver:    ResolverStrict,
		Normalize:   standardQuantityResult(ethapi.NewChainIdResult, codec.FoldWireHexCase),
		Encode:      standardQuantityEncoding(ethapi.NewChainIdResult, codec.FoldWireHexCase),
		KeySource:   adjudication.RuleKeyCanonicalBytes,
		CompareKind: adjudication.RuleCompareQuantity,
	}
}

func chainIDDescriptor() MethodDescriptor {
	return MethodDescriptor{
		Adapter:   "ChainID",
		Alignment: "v1.17.10",
	}
}
