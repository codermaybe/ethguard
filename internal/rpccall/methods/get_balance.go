package methods

import (
	"github.com/codermaybe/ethguard/ethapi"
	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/internal/rpcschema/codec"
)

// MethodGetBalance is the JSON-RPC method spelling this file owns: the
// account balance read.
const MethodGetBalance = "eth_getBalance"

// getBalanceSpec is the method's compiled contract: canonical quantity
// comparison over the strict resolver, a moving reference riding the block
// parameter, and pending observed as a source-local read. No whole-key
// compatibility correction applies to this method.
func getBalanceSpec() MethodSpec {
	return MethodSpec{
		Method:                 MethodGetBalance,
		Workload:               adjudication.WorkloadSmall,
		RequestFacts:           requestFactsFor(MethodGetBalance),
		Resolver:               ResolverStrict,
		Normalize:              standardQuantityResult(ethapi.NewGetBalanceResult, codec.FoldWireHexCase),
		Encode:                 standardQuantityEncoding(ethapi.NewGetBalanceResult, codec.FoldWireHexCase),
		KeySource:              adjudication.RuleKeyCanonicalBytes,
		CompareKind:            adjudication.RuleCompareQuantity,
		Reference:              ReferenceSpec{Kind: ReferenceShapeHashAt, Positions: []int{1}, EIP1898: true},
		Pending:                PendingSpec{Mode: PendingObserve, Pos: 1},
		ObservationProjectorID: ProjectorScalarStandard,
	}
}

func getBalanceDescriptor() MethodDescriptor {
	return MethodDescriptor{
		Adapter:   "BalanceAt",
		Alignment: "v1.17.10",
	}
}
