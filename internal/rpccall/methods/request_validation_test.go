package methods

import (
	"context"

	"github.com/codermaybe/ethguard/internal/jsonsafe"
	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/rpc"
)

func freezeRequestForTest(req rpc.Request) (*adjudication.FrozenRequest, error) {
	return adjudication.FreezeRequest(req, adjudication.RequestLimits{MaxBytes: jsonsafe.MaxBodyBytes, MaxDepth: jsonsafe.MaxNestingDepth, MaxItems: 2 * jsonsafe.MaxValues})
}

func freezePlanRequest(plan adjudication.ReadPlan, req rpc.Request) (*adjudication.FrozenRequest, error) {
	frozen, err := freezeRequestForTest(req)
	if err != nil {
		return nil, err
	}
	if err = frozen.ApplyReferenceDefault(plan); err != nil {
		return nil, err
	}
	return frozen, nil
}

func validatePlanRequest(plan adjudication.ReadPlan, ctx context.Context, req rpc.Request) (rpc.Request, error) {
	frozen, err := freezePlanRequest(plan, req)
	if err != nil {
		return rpc.Request{}, err
	}
	_, err = frozen.PrepareMethod(ctx, plan)
	return frozen.Request(), err
}

func prepareReferenceForTest(plan adjudication.ReadPlan, req rpc.Request, ref rpc.ReferenceEvidence, refOK bool, basis adjudication.Basis) (rpc.Request, string, error) {
	frozen, err := freezePlanRequest(plan, req)
	if err != nil {
		return rpc.Request{}, "", err
	}
	pin, _, err := frozen.PrepareWithReference(plan, ref, refOK, basis)
	return frozen.Request(), pin, err
}
