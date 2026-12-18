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
func blockNumberSpec() adjudication.ReadPlan {
	return adjudication.ReadPlan{
		Method:    MethodBlockNumber,
		Workload:  adjudication.WorkloadSmall,
		Reference: ReferenceSpec{ImplicitTag: "latest"},

		ProjectReference: func(ref rpc.ReferenceEvidence) (json.RawMessage, error) {
			return json.Marshal(fmt.Sprintf("0x%x", ref.Height))
		}, Engine: adjudication.NewCheckedStrictEngine(standardQuantityProcessing(MethodBlockNumber), adjudication.
			RuleCompareQuantity), Normalize: standardQuantityResult(MethodBlockNumber),
	}
}

func blockNumberDescriptor() MethodDescriptor {
	return MethodDescriptor{
		Adapter:   "BlockNumber",
		Alignment: "v1.17.10",
	}
}
