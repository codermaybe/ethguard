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

// chainIDSpec is the method's execution contract: canonical quantity
// comparison over the strict resolver, no reference, no pending handling.
// No whole-key compatibility correction applies to this method.
func chainIDSpec() adjudication.ReadPlan {
	return adjudication.ReadPlan{
		Method:    MethodChainID,
		Workload:  adjudication.WorkloadSmall,
		Engine:    adjudication.NewCheckedStrictEngine(standardQuantityProcessing(MethodChainID), adjudication.RuleCompareQuantity),
		Normalize: standardQuantityResult(MethodChainID),
		ValidateRequest: func(_ context.Context, view adjudication.RequestView) error {
			if len(view.Request().Params) != 0 {
				return fmt.Errorf("%w: eth_chainId expects no parameters", rpc.ErrInvalidRequest)
			}
			return nil
		},
	}
}

func chainIDDescriptor() MethodDescriptor {
	return MethodDescriptor{
		Adapter:   "ChainID",
		Alignment: "v1.17.10",
	}
}
