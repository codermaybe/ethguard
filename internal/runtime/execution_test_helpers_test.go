package runtime

import (
	"context"

	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/internal/rpccall/read"
	"github.com/codermaybe/ethguard/rpc"
)

func executeRuntimeRead(aggregator *read.Aggregator, plans map[string]adjudication.ReadPlan, ctx context.Context, request rpc.Request, limits read.ReceiveLimits) (rpc.Decision, error) {
	plan, ok := plans[request.Method]
	if !ok {
		return rpc.Decision{}, rpc.ErrInvalidReadPlan
	}
	return aggregator.ExecutePlan(ctx, request, plan, false, limits)
}
