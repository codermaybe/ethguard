package methods

import (
	"github.com/codermaybe/ethguard/ethapi"
	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/internal/rpcschema/codec"
)

// MethodPeerCount is the JSON-RPC method spelling this file owns. Note the
// namespace: this is a net_ method, corroborated like any other registered
// method.
const MethodPeerCount = "net_peerCount"

// peerCountSpec is the method's compiled contract: folded-quantity sampling
// over the local resolver; the value is node-local, so sources are sampled
// without clustering. No whole-key compatibility correction applies to this
// method.
func peerCountSpec() MethodSpec {
	return MethodSpec{
		Method:       MethodPeerCount,
		Workload:     adjudication.WorkloadSmall,
		RequestFacts: requestFactsFor(MethodPeerCount),
		Resolver:     ResolverLocal,
		Normalize:    standardQuantityResult(ethapi.NewPeerCountResult, codec.FoldPeerQuantity),
		Encode:       standardQuantityEncoding(ethapi.NewPeerCountResult, codec.FoldPeerQuantity),
		CompareKind:  adjudication.RuleCompareQuantity,
	}
}

func peerCountDescriptor() MethodDescriptor {
	return MethodDescriptor{
		Adapter:   "PeerCount",
		Alignment: "v1.17.10",
	}
}
