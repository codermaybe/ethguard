package methods

import (
	"encoding/json"
	"fmt"
	"github.com/codermaybe/ethguard/ethapi"
	"github.com/codermaybe/ethguard/internal/ethcodec"
	"github.com/codermaybe/ethguard/internal/rpcengine"
	"github.com/codermaybe/ethguard/rpc"
)

// MethodBlockNumber is the JSON-RPC method spelling this file owns: the
// head height read.
const MethodBlockNumber = "eth_blockNumber"

// blockNumberSpec is the method's compiled contract: quantity sampling over
// the median resolver; the median resolver pins its comparison-key class
// internally. No whole-key compatibility correction applies to this method.
func blockNumberSpec() MethodSpec {
	return MethodSpec{
		Method:    MethodBlockNumber,
		Reference: ReferenceSpec{ImplicitTag: "latest"},
		KeySource: rpcengine.RuleKeyCanonicalBytes,
		ProjectReference: func(ref rpc.ReferenceEvidence) (json.RawMessage, error) {
			return json.Marshal(fmt.Sprintf("0x%x", ref.Height))
		},
		Resolver:    ResolverStrict,
		Normalize:   standardQuantityResult(ethapi.NewBlockNumberResult, ethcodec.FoldWireHexCase),
		Encode:      standardQuantityEncoding(ethapi.NewBlockNumberResult, ethcodec.FoldWireHexCase),
		CompareKind: rpcengine.RuleCompareQuantity,
	}
}

func blockNumberDescriptor() MethodDescriptor {
	return MethodDescriptor{
		Name:      MethodBlockNumber,
		Kind:      RegisteredMethod,
		Family:    FamilyRead,
		Coverage:  CoverageRegistered,
		Policy:    "CompilePlan",
		Adapter:   "BlockNumber",
		Alignment: "v1.17.10",
	}
}
