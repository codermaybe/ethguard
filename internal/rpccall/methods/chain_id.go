package methods

import (
	"context"
	"fmt"

	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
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
		RequestFacts: chainIDRequestFacts, Engine: adjudication.NewCheckedStrictEngine(standardQuantityProcessing(MethodChainID), adjudication.
				RuleCompareQuantity,
		), Normalize: standardQuantityResult(MethodChainID),

		ValidateRequest: func(_ context.Context, view adjudication.RequestView) error {
			_, err := chainIDRequestFacts(view.Request())
			return err
		},
	}
	return spec
}

// Chain identity has no input parameters or dependent reads. Preparation checks
// this rule on the owned JSON request, after structural admission has reserved
// the complete Small-class workset.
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
