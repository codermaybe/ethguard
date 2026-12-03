package methods

import (
	"github.com/codermaybe/ethguard/ethapi"
	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/internal/rpcschema/codec"
)

// MethodGetTransactionCount is the JSON-RPC method spelling this file owns:
// the account nonce read. It is distinct from
// eth_getBlockTransactionCountByHash, which counts transactions in a block.
const MethodGetTransactionCount = "eth_getTransactionCount"

// getTransactionCountSpec is the method's compiled contract: canonical
// quantity comparison over the strict resolver, a moving reference riding
// the block parameter, and pending observed as a source-local read. No
// whole-key compatibility correction applies to this method.
func getTransactionCountSpec() MethodSpec {
	return MethodSpec{
		Method:       MethodGetTransactionCount,
		Workload:     adjudication.WorkloadSmall,
		RequestFacts: requestFactsFor(MethodGetTransactionCount),
		Resolver:     ResolverStrict,
		Normalize:    standardQuantityResult(ethapi.NewGetTransactionCountResult, codec.FoldWireHexCase),
		Encode:       standardQuantityEncoding(ethapi.NewGetTransactionCountResult, codec.FoldWireHexCase),
		KeySource:    adjudication.RuleKeyCanonicalBytes,
		CompareKind:  adjudication.RuleCompareQuantity,
		Reference:    ReferenceSpec{Kind: ReferenceShapeHashAt, Positions: []int{1}, EIP1898: true},
		Pending:      PendingSpec{Mode: PendingObserve, Pos: 1},
	}
}

func getTransactionCountDescriptor() MethodDescriptor {
	return MethodDescriptor{
		Adapter:   "NonceAt",
		Alignment: "v1.17.10",
	}
}
