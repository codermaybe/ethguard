package methods

import (
	"errors"
	"testing"

	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/rpc"
)

func TestWorkloadDeclarationCoversRegisteredMethods(t *testing.T) {
	for _, spec := range Specs() {
		plan, err := CompilePlan(spec)
		if err != nil {
			t.Fatal(err)
		}
		want := workloadClassForTest(spec.Method)
		if spec.Workload != want || plan.Workload != want {
			t.Fatalf("%s: spec workload=%d plan workload=%d want=%d", spec.Method, spec.Workload, plan.Workload, want)
		}
	}
	// The validator consumes declared shape, not an Ethereum method-name list.
	spec := chainIDSpec()
	spec.Method = "quantity_fixture"
	if _, err := CompilePlan(spec); err != nil {
		t.Fatalf("same declared shape under another name: %v", err)
	}
}

func TestWorkloadDeclarationRejectsUnknownClass(t *testing.T) {
	spec := chainIDSpec()
	spec.Workload = adjudication.WorkloadClass(99)
	if _, err := CompilePlan(spec); !errors.Is(err, rpc.ErrInvalidReadPlan) {
		t.Fatalf("unsafe workload compiled: %v", err)
	}
}

func TestChainIDOwnsItsInputAndDependencyContract(t *testing.T) {
	spec := chainIDSpec()
	plan, err := CompilePlan(spec)
	if err != nil {
		t.Fatal(err)
	}
	req := rpc.Request{Method: MethodChainID}
	limits := adjudication.RequestLimits{MaxBytes: 4096, MaxItems: 256, MaxDepth: 16, MaxDependencies: 0}
	facts, err := CheckWorkloadInput(MethodChainID, nil, limits)
	if err != nil || facts.Dependencies != 0 {
		t.Fatalf("no-parameter input: %+v / %v", facts, err)
	}
	if _, needed := plan.ReferenceRequirement(req); needed || plan.Pending.Mode != PendingNone || plan.Read != nil || plan.Bind != nil {
		t.Fatal("chain identity acquired reference, dependency, pending or projector work")
	}
	rule := plan.MethodRule()
	if rule.CompareKind != adjudication.RuleCompareQuantity || rule.KeySource != adjudication.RuleKeyCanonicalBytes {
		t.Fatalf("chain identity lost canonical quantity semantics: %+v", rule)
	}
	if _, err := validatePlanRequest(plan, t.Context(), req); err != nil {
		t.Fatal(err)
	}
	if _, err := validatePlanRequest(plan, t.Context(), rpc.Request{Method: MethodChainID, Params: []any{1}}); !errors.Is(err, rpc.ErrInvalidRequest) {
		t.Fatalf("parameters accepted: %v", err)
	}
}

func workloadClassForTest(method string) adjudication.WorkloadClass {
	switch method {
	case MethodGetBlockByHash, MethodGetBlockByNumber, MethodGetBlockReceipts, MethodGetLogs, MethodFeeHistory, MethodSimulateV1:
		return adjudication.WorkloadHeavy
	case MethodGetCode, MethodCall, MethodEstimateGas, MethodSyncing, MethodGetTransactionByHash, MethodGetTransactionByBlockHashAndIndex, MethodGetTransactionReceipt, MethodCreateAccessList:
		return adjudication.WorkloadDynamic
	default:
		return adjudication.WorkloadSmall
	}
}
