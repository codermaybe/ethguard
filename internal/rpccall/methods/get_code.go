package methods

import (
	"github.com/codermaybe/ethguard/ethapi"
	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
)

// MethodGetCode is the JSON-RPC method spelling this file owns: the account
// code read.
const MethodGetCode = "eth_getCode"

// getCodeSpec is the method's compiled contract: canonical DATA comparison
// over the strict resolver, a moving reference riding the block parameter,
// and pending observed as a source-local read. No whole-key compatibility
// correction applies to this method.
func getCodeSpec() MethodSpec {
	return MethodSpec{
		Method:       MethodGetCode,
		Workload:     adjudication.WorkloadDynamic,
		RequestFacts: requestFactsFor(MethodGetCode),
		Resolver:     ResolverStrict,
		Normalize:    standardDataResult(ethapi.NewGetCodeResult, 0),
		Encode:       standardDataEncoding(ethapi.NewGetCodeResult, 0),
		KeySource:    adjudication.RuleKeyCanonicalBytes,
		CompareKind:  adjudication.RuleCompareMethodSpecific,
		Reference:    ReferenceSpec{Kind: ReferenceShapeHashAt, Positions: []int{1}, EIP1898: true},
		Pending:      PendingSpec{Mode: PendingObserve, Pos: 1},
	}
}

func getCodeDescriptor() MethodDescriptor {
	return MethodDescriptor{
		Adapter:   "CodeAt",
		Alignment: "v1.17.10",
	}
}
