package methods

import (
	"context"
	"encoding/json"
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

func TestWorkloadDeclarationRejectsUnboundedHooksAndOtherShapes(t *testing.T) {
	for name, mutate := range map[string]func(*MethodSpec){
		"unknown workload": func(s *MethodSpec) { s.Workload = adjudication.WorkloadClass(99) },
		"prepare": func(s *MethodSpec) {
			s.Prepare = func(context.Context, rpc.Request) (rpc.Request, error) { panic("validation executed preparation") }
		},
		"read": func(s *MethodSpec) {
			s.Read = func(context.Context, rpc.Request, *rpc.ReferenceEvidence, rpc.AdmissionCaller) (json.RawMessage, error) {
				panic("validation executed read")
			}
		},
		"bind": func(s *MethodSpec) {
			s.Bind = func(context.Context, rpc.Request, *rpc.ReferenceEvidence, json.RawMessage, rpc.AdmissionCaller) error {
				panic("validation executed bind")
			}
		},
		"project reference": func(s *MethodSpec) {
			s.ProjectReference = func(rpc.ReferenceEvidence) (json.RawMessage, error) { panic("validation executed projection") }
		},
		"reference":                  func(s *MethodSpec) { s.Reference = ReferenceSpec{ImplicitTag: "latest"} },
		"orphan reference positions": func(s *MethodSpec) { s.Reference.Positions = []int{0} },
		"pending":                    func(s *MethodSpec) { s.Pending = PendingSpec{Mode: PendingObserve} },
		"projector":                  func(s *MethodSpec) { s.ObservationProjectorID = ProjectorScalarStandard },
		"non quantity":               func(s *MethodSpec) { s.CompareKind = adjudication.RuleCompareObject },
		"local resolver":             func(s *MethodSpec) { s.Resolver = ResolverLocal },
		"raw result":                 func(s *MethodSpec) { s.KeySource, s.Encode = "", nil },
		"arbitrary processor": func(s *MethodSpec) {
			s.Encode = nil
			s.ProcessCanonical = func(context.Context, rpc.Request, json.RawMessage, rpc.AdmissionCaller) (adjudication.CanonicalResult, error) {
				panic("validation executed processor")
			}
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

func workloadClassForTest(method string) adjudication.WorkloadClass {
	switch method {
	case MethodChainID:
		return adjudication.WorkloadQuantityNoParams
	case MethodGetBlockByHash, MethodGetBlockByNumber, MethodGetBlockReceipts, MethodGetLogs, MethodFeeHistory, MethodSimulateV1:
		return adjudication.WorkloadHeavy
	case MethodGetCode, MethodCall, MethodEstimateGas, MethodSyncing, MethodGetTransactionByHash, MethodGetTransactionByBlockHashAndIndex, MethodGetTransactionReceipt, MethodCreateAccessList:
		return adjudication.WorkloadDynamic
	default:
		return adjudication.WorkloadSmall
	}
}
