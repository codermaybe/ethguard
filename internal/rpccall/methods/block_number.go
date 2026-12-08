package methods

import (
	"encoding/json"
	"fmt"
	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/rpc"
)

// MethodBlockNumber is the JSON-RPC method spelling this file owns: the
// head height read.
const MethodBlockNumber = "eth_blockNumber"

// blockNumberSpec projects the height of the established latest reference,
// without a second business fan-out or median sampling of unbound tip heights.
// Its strict quantity resolver also supports standalone plan consumers.
func blockNumberSpec() MethodSpec {
	return MethodSpec{
		Method:    MethodBlockNumber,
		Workload:  adjudication.WorkloadSmall,
		Reference: ReferenceSpec{ImplicitTag: "latest"},
		KeySource: adjudication.RuleKeyCanonicalBytes,
		ProjectReference: func(ref rpc.ReferenceEvidence) (json.RawMessage, error) {
			return json.Marshal(fmt.Sprintf("0x%x", ref.Height))
		},
		Resolver:       ResolverStrict,
		ProcessChecked: standardQuantityProcessing(MethodBlockNumber),
		Normalize:      standardQuantityResult(MethodBlockNumber),
		Encode:         standardQuantityEncoding(MethodBlockNumber),
		CompareKind:    adjudication.RuleCompareQuantity,
	}
}

func blockNumberDescriptor() MethodDescriptor {
	return MethodDescriptor{
		Adapter:   "BlockNumber",
		Alignment: "v1.17.10",
	}
}
