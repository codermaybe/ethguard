package methods

import (
	"context"
	"fmt"

	"github.com/codermaybe/ethguard/ethapi"
	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/internal/rpcschema/codec"
	"github.com/codermaybe/ethguard/rpc"
)

// MethodChainID is the JSON-RPC method spelling this file owns: the chain
// identity read.
const MethodChainID = "eth_chainId"

// chainIDSpec is the method's compiled contract: canonical quantity
// comparison over the strict resolver, no reference, no pending handling.
// No whole-key compatibility correction applies to this method.
func chainIDSpec() MethodSpec {
	spec := MethodSpec{
		Method:       MethodChainID,
		Workload:     adjudication.WorkloadSmall,
		RequestFacts: chainIDRequestFacts,
		Resolver:     ResolverStrict,
		Normalize:    standardQuantityResult(ethapi.NewChainIdResult, codec.FoldWireHexCase),
		Encode:       standardQuantityEncoding(ethapi.NewChainIdResult, codec.FoldWireHexCase),
		KeySource:    adjudication.RuleKeyCanonicalBytes,
		CompareKind:  adjudication.RuleCompareQuantity,
		Prepare: func(_ context.Context, req rpc.Request) (rpc.Request, error) {
			_, err := chainIDRequestFacts(req)
			return req, err
		},
	}
	spec.PrepareBounded = boundedValidation(spec.Prepare)
	return spec
}

// Chain identity has no input parameters or dependent reads. Preparation owns
// this method rule in ordinary execution; admission uses the same check before
// copying controlled inputs. Its byte reservation is the complete Small class.
func chainIDRequestFacts(req rpc.Request) (adjudication.WorkloadFacts, error) {
	if len(req.Params) != 0 {
		return adjudication.WorkloadFacts{}, fmt.Errorf("%w: eth_chainId expects no parameters", rpc.ErrInvalidRequest)
	}
	return adjudication.WorkloadFacts{}, nil
}

func chainIDDescriptor() MethodDescriptor {
	return MethodDescriptor{
		Adapter:   "ChainID",
		Alignment: "v1.17.10",
	}
}
