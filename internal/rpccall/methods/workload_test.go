package methods

import (
	"context"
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

func TestWorkloadDeclarationRejectsUnknownClassAndUnboundedPreparation(t *testing.T) {
	for name, mutate := range map[string]func(*MethodSpec){
		"unknown workload": func(s *MethodSpec) { s.Workload = adjudication.WorkloadClass(99) },
		"unbounded preparation": func(s *MethodSpec) {
			s.Prepare = func(context.Context, rpc.Request) (rpc.Request, error) { panic("validation executed preparation") }
			s.PrepareBounded = nil
		},
	} {
		t.Run(name, func(t *testing.T) {
			spec := chainIDSpec()
			mutate(&spec)
			if _, err := CompilePlan(spec); !errors.Is(err, rpc.ErrInvalidReadPlan) {
				t.Fatalf("unsafe workload compiled: %v", err)
			}
		})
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
	if _, needed := plan.ReferenceRequirement(req); needed || plan.Pending.Mode != PendingNone || plan.Read != nil || plan.Bind != nil || plan.ProjectorID != "" {
		t.Fatal("chain identity acquired reference, dependency, pending or projector work")
	}
	rule := plan.MethodRule()
	if rule.CompareKind != adjudication.RuleCompareQuantity || rule.KeySource != adjudication.RuleKeyCanonicalBytes {
		t.Fatalf("chain identity lost canonical quantity semantics: %+v", rule)
	}
	for _, prepare := range []func(rpc.Request) error{
		func(req rpc.Request) error { _, err := plan.Prepare(t.Context(), req); return err },
		func(req rpc.Request) error { _, err := plan.PrepareBounded(t.Context(), req, limits, nil); return err },
		func(req rpc.Request) error { _, err := CheckWorkloadInput(req.Method, req.Params, limits); return err },
	} {
		if err := prepare(req); err != nil {
			t.Fatal(err)
		}
		if err := prepare(rpc.Request{Method: MethodChainID, Params: []any{1}}); !errors.Is(err, rpc.ErrInvalidRequest) {
			t.Fatalf("parameters accepted: %v", err)
		}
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
