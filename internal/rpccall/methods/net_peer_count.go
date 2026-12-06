package methods

import (
	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
)

// MethodPeerCount is the JSON-RPC method spelling for one source's peer count.
// The result is node-local and makes no cross-source agreement claim.
const MethodPeerCount = "net_peerCount"

// peerCountSpec is the method's compiled contract: strict official quantity sampling
// over the local resolver; the value is node-local, so sources are sampled
// without clustering. No whole-key compatibility correction applies to this
// method.
func peerCountSpec() MethodSpec {
	return MethodSpec{
		Method:         MethodPeerCount,
		Workload:       adjudication.WorkloadSmall,
		Resolver:       ResolverLocal,
		ProcessChecked: standardQuantityProcessing(MethodPeerCount),
		Normalize:      standardQuantityResult(MethodPeerCount),
		Encode:         standardQuantityEncoding(MethodPeerCount),
		CompareKind:    adjudication.RuleCompareQuantity,
	}
}

func peerCountDescriptor() MethodDescriptor {
	return MethodDescriptor{
		Adapter:   "PeerCount",
		Alignment: "v1.17.10",
	}
}
