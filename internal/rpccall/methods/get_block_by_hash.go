package methods

import (
	"context"

	"github.com/codermaybe/ethguard/internal/jsonsafe"
	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/rpc"
)

// MethodGetBlockByHash is the JSON-RPC method spelling this file owns: the
// block read addressed by hash.
const MethodGetBlockByHash = "eth_getBlockByHash"

// getBlockByHashSpec is the method's compiled contract: block-object
// strict comparison of canonical blocks with the hash-addressed admission
// binding. No whole-key compatibility correction applies to this method.
func getBlockByHashSpec() MethodSpec {
	return MethodSpec{
		Method:           MethodGetBlockByHash,
		Workload:         adjudication.WorkloadHeavy,
		RequestFacts:     blockRequestFacts,
		Resolver:         ResolverStrict,
		Normalize:        normalizeBlockIdentity,
		ProcessCanonical: processBlockByHash,
		KeySource:        adjudication.RuleKeyCanonicalBytes,
		CompareKind:      adjudication.RuleCompareMethodSpecific,
	}
}

func getBlockByHashDescriptor() MethodDescriptor {
	return MethodDescriptor{
		Adapter:   "BlockByHash",
		Alignment: "v1.17.10",
	}
}

// processBlockByHash binds the hash-addressed block identity
// explicitly instead of inferring it from the request method.
func processBlockByHash(ctx context.Context, req rpc.Request, value jsonsafe.Value, call rpc.AdmissionCaller) (adjudication.CanonicalResult, error) {
	return processBlockResponse(ctx, req, value, true, call)
}
