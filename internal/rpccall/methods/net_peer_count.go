package methods

import (
	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
)

// MethodPeerCount is the JSON-RPC method spelling for one source's peer count.
// The result is node-local and makes no cross-source agreement claim.
const MethodPeerCount = "net_peerCount"

// peerCountSpec is the method's execution contract: strict official quantity sampling
// over the local resolver; the value is node-local, so sources are sampled
// without clustering. No whole-key compatibility correction applies to this
// method.
func peerCountSpec() adjudication.ReadPlan {
	return adjudication.ReadPlan{
		Method:   MethodPeerCount,
		Workload: adjudication.WorkloadSmall, Engine: adjudication.NewCheckedLocalEngine(standardQuantityProcessing(MethodPeerCount), adjudication.
				RuleCompareQuantity), Normalize: standardQuantityResult(MethodPeerCount),
	}
}

func peerCountDescriptor() MethodDescriptor {
	return MethodDescriptor{
		Adapter:   "PeerCount",
		Alignment: "v1.17.10",
	}
}
