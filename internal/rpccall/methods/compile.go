package methods

import (
	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
)

// CompilePlan binds one assembled engine to its request and workload contract.
// Normalize remains independent offline diagnostics; rule projection comes
// directly from Engine, so no duplicate declarations can drift.
func CompilePlan(spec MethodSpec) (adjudication.ReadPlan, error) {
	if err := validatePlanComposition(spec); err != nil {
		return adjudication.ReadPlan{}, err
	}
	plan := adjudication.ReadPlan{
		ProjectReference: spec.ProjectReference,
		Method:           spec.Method,
		Workload:         spec.Workload,
		RequestFacts:     spec.RequestFacts,
		Read:             spec.Read,
		Bind:             spec.Bind,
		Normalize:        spec.Normalize,
		Reference:        spec.Reference,
		Pending:          spec.Pending,
		ValidateRequest:  spec.ValidateRequest,
		PrepareParam:     spec.PrepareParam,
	}
	plan.Engine = spec.Engine
	// The declared pending rejection executes locally only when the method
	// does not own its rejection in the validate hook; otherwise the
	// declaration contributes the rule column alone.
	if spec.Pending.Mode == PendingRefuse && spec.ValidateRequest == nil {
		plan.PendingReject = adjudication.PendingRejectAt(spec.Pending.Pos, spec.Method)
	}
	if err := plan.ValidateExecution(); err != nil {
		return adjudication.ReadPlan{}, err
	}
	return plan, nil
}
