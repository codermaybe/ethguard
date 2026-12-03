package methods

import (
	"context"
	"encoding/json"

	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/rpc"
)

// MethodGetBlockByNumber is the JSON-RPC method spelling this file owns: the
// block read addressed by height or tag, and the moving-tag anchor the
// reference establishment rides.
const MethodGetBlockByNumber = "eth_getBlockByNumber"

// getBlockByNumberSpec is the method's compiled contract: block-object
// strict comparison of canonical blocks, pending observed at the height
// parameter, and the full-block admission binding. No whole-key
// compatibility correction applies to this method.
func getBlockByNumberSpec() MethodSpec {
	return MethodSpec{
		Method:                 MethodGetBlockByNumber,
		Workload:               adjudication.WorkloadHeavy,
		RequestFacts:           requestFactsFor(MethodGetBlockByNumber),
		Resolver:               ResolverStrict,
		Normalize:              normalizeBlockIdentity,
		ProcessCanonical:       processBlockByNumber,
		KeySource:              adjudication.RuleKeyCanonicalBytes,
		CompareKind:            adjudication.RuleCompareMethodSpecific,
		Reference:              ReferenceSpec{Kind: ReferenceShapeHashAt, Positions: []int{0}, HashMethod: MethodGetBlockByHash},
		Pending:                PendingSpec{Mode: PendingObserve, Pos: 0},
		Bind:                   bindReferenceBlock,
		ObservationProjectorID: ProjectorBlock,
	}
}

func getBlockByNumberDescriptor() MethodDescriptor {
	return MethodDescriptor{
		Adapter:   "BlockByNumber",
		Alignment: "v1.17.10",
	}
}

// processBlockByNumber binds the number-addressed block identity
// including the hash route frozen by reference preparation.
func processBlockByNumber(ctx context.Context, req rpc.Request, value json.RawMessage, call rpc.AdmissionCaller) (adjudication.CanonicalResult, error) {
	return processBlockResponse(ctx, req, value, req.Method == MethodGetBlockByHash, call)
}
