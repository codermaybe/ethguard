package methods

import (
	"encoding/json"

	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"

	accesslist "github.com/codermaybe/ethguard/internal/ethobject/accesslist"
)

// MethodCreateAccessList is the JSON-RPC method spelling this file owns: the
// access-list construction read. It has no ethclient-shaped facade method;
// callers reach it through the raw Call surface.
const MethodCreateAccessList = "eth_createAccessList"

// createAccessListSpec is the method's compiled contract: canonical
// access-list comparison over the strict resolver with a moving reference
// riding the block parameter. The error field keeps its decoded text
// spelling; no whole-key compatibility correction applies to this method.
func createAccessListSpec() MethodSpec {
	return MethodSpec{
		Method:      MethodCreateAccessList,
		Workload:    adjudication.WorkloadDynamic,
		Resolver:    ResolverStrict,
		Normalize:   normalizeAccessList,
		Encode:      accesslist.Encode,
		KeySource:   adjudication.RuleKeyCanonicalBytes,
		CompareKind: adjudication.RuleCompareMethodSpecific,
		Reference:   ReferenceSpec{Kind: ReferenceShapeHashAt, Positions: []int{1}, EIP1898: true},
		Pending:     PendingSpec{Mode: PendingObserve, Pos: 1},
	}
}

func createAccessListDescriptor() MethodDescriptor {
	return MethodDescriptor{
		Alignment: "v1.17.10",
	}
}

// normalizeAccessList uses the same checked official value as delivery.
func normalizeAccessList(value json.RawMessage) (string, error) {
	canonical, err := accesslist.Encode(value)
	return string(canonical), err
}
