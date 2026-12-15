package methods

import "github.com/codermaybe/ethguard/internal/rpccall/adjudication"

// CompilePlan checks the catalog declaration and the execution contract before
// installing the same plan for diagnostics, admission and execution.
func CompilePlan(spec MethodSpec) (adjudication.ReadPlan, error) {
	if err := validatePlanComposition(spec); err != nil {
		return adjudication.ReadPlan{}, err
	}
	if err := spec.ValidateExecution(); err != nil {
		return adjudication.ReadPlan{}, err
	}
	return spec, nil
}
