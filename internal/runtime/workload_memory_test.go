package runtime

import (
	"errors"
	"math"
	"strings"
	"testing"

	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/internal/rpccall/methods"
	"github.com/codermaybe/ethguard/internal/rpccall/read"
	"github.com/codermaybe/ethguard/rpc"
)

func workloadMemoryPolicy() CallMemoryPolicy {
	limits := read.ReceiveLimits{ResponseLimit: 4096, IdentityResponseLimit: 512, ReferenceResponseLimit: 4096, DependencyResponseLimit: 4096, MaxRetainedResponseBytes: 1 << 20, Request: adjudication.RequestLimits{MaxBytes: 4096, MaxItems: 1024, MaxDepth: 16, MaxDependencies: 512}}
	policy := CallMemoryPolicy{MaxCalls: 2, ProcessingSlots: 1, Small: Workset{Limits: limits, FixedBytes: 100, PerMemberBytes: 200}, Dynamic: Workset{Limits: limits, FixedBytes: 200, PerMemberBytes: 300}, Heavy: Workset{Limits: limits, FixedBytes: 400, PerMemberBytes: 500}}
	amount, err := worksetBytes(policy.Heavy, 5)
	if err != nil {
		panic(err)
	}
	policy.CapacityBytes = 4 * amount
	return policy
}

func TestWorkloadMemoryPolicySelectionAndOwnership(t *testing.T) {
	policy := workloadMemoryPolicy()
	r := callMemoryRuntime(t, 2, &policy)
	original := policy
	policy.Small.Limits.ResponseLimit = 1
	policy.Dynamic.FixedBytes = math.MaxUint64
	for _, tc := range []struct {
		method string
		params []any
		amount uint64
	}{
		{methods.MethodChainID, nil, completeMemoryAmount(t, original.Small, 2)},
		{methods.MethodGetCode, []any{"0x" + strings.Repeat("0", 40), "pending"}, completeMemoryAmount(t, original.Dynamic, 2)},
		{methods.MethodGetBlockByNumber, []any{"0x1", true}, completeMemoryAmount(t, original.Heavy, 2)},
	} {
		scope, _, err := r.BeginCall(t.Context(), CallEntryNativeRead, tc.method)
		if err != nil {
			t.Fatal(err)
		}
		if usage := r.CallMemoryUsage(); usage.ReservedBytes != tc.amount || usage.Entries != 1 {
			t.Fatalf("wrong workset for %s: %+v", tc.method, usage)
		}
		if _, err := r.consumeCall(t.Context(), rpc.Request{Method: tc.method, Params: tc.params}, scope); !errors.Is(err, rpc.ErrInvalidRequest) {
			t.Fatal("unchecked new-profile input reached preparation")
		}
		if _, err := scope.CheckInput(tc.method, tc.params); err != nil {
			t.Fatal(err)
		}
		limits, err := r.consumeCall(t.Context(), rpc.Request{Method: tc.method, Params: tc.params}, scope)
		if err != nil || limits.ResponseLimit != 4096 || limits.Request.MaxBytes != 4096 {
			t.Fatalf("copied limits or checked credential changed: %+v / %v", limits, err)
		}
		if _, err := r.consumeCall(t.Context(), rpc.Request{Method: tc.method}, scope); !errors.Is(err, rpc.ErrInvalidRequest) {
			t.Fatal("reservation consumed twice")
		}
		scope.Release()
	}
}

func TestWorkloadMemoryPolicyInvalidAndCapacityBoundaries(t *testing.T) {
	for name, change := range map[string]func(*CallMemoryPolicy){
		"no class fits":             func(p *CallMemoryPolicy) { p.CapacityBytes = 1 },
		"overflow configured class": func(p *CallMemoryPolicy) { p.Heavy.PerMemberBytes = math.MaxUint64 },
		"missing request":           func(p *CallMemoryPolicy) { p.Dynamic.Limits.Request = adjudication.RequestLimits{} },
		"missing reference":         func(p *CallMemoryPolicy) { p.Small.Limits.ReferenceResponseLimit = 0 },
		"missing dependency":        func(p *CallMemoryPolicy) { p.Small.Limits.DependencyResponseLimit = 0 },
		"missing retained":          func(p *CallMemoryPolicy) { p.Heavy.Limits.MaxRetainedResponseBytes = 0 },
	} {
		t.Run(name, func(t *testing.T) {
			policy := workloadMemoryPolicy()
			change(&policy)
			r, err := Compose(callMemoryComposition(2, &policy))
			if r != nil {
				r.Close()
			}
			if !errors.Is(err, rpc.ErrInvalidRequest) {
				t.Fatalf("invalid policy accepted: %v", err)
			}
		})
	}
	policy := workloadMemoryPolicy()
	policy.CapacityBytes = completeMemoryAmount(t, policy.Small, 2) // a basic call fits; a declared larger one is a resource refusal
	r := callMemoryRuntime(t, 2, &policy)
	scope, d, err := r.BeginCall(t.Context(), CallEntryNativeRead, methods.MethodGetBlockByNumber)
	if scope != nil || !errors.Is(err, rpc.ErrMemoryBudget) || d.Adjudication.Reason != rpc.ReasonResourceLimit || d.Adjudication.Basis != 2 || d.Prepared != nil {
		t.Fatalf("larger declared class not rejected as a resource: %+v / %v", d, err)
	}
	policy.Heavy = Workset{}
	missing := callMemoryRuntime(t, 2, &policy)
	_, _, err = missing.BeginCall(t.Context(), CallEntryNativeRead, methods.MethodGetBlockByNumber)
	if !errors.Is(err, rpc.ErrInvalidRequest) || errors.Is(err, rpc.ErrMemoryBudget) {
		t.Fatalf("missing class became budget exhaustion: %v", err)
	}
}

func TestWorkloadMemoryInputFailureKeepsRootAndFrozenBasis(t *testing.T) {
	policy := workloadMemoryPolicy()
	r := callMemoryRuntime(t, 3, &policy)
	scope, _, err := r.BeginCall(t.Context(), CallEntryNativeRead, methods.MethodGetCode)
	if err != nil {
		t.Fatal(err)
	}
	defer scope.Release()
	d, err := scope.CheckInput(methods.MethodGetCode, []any{strings.Repeat("x", 8192), "pending"})
	if !errors.Is(err, rpc.ErrMemoryBudget) || d.Status != rpc.Unknown || d.Value != nil || d.Prepared != nil || d.Adjudication.Basis != 3 || d.Adjudication.Required != 2 || d.Adjudication.Reason != rpc.ReasonResourceLimit {
		t.Fatalf("input resource refusal lost facts: %+v / %v", d, err)
	}
	if u := r.CallMemoryUsage(); u.Entries != 1 || u.ReservedBytes == 0 {
		t.Fatalf("shape failure refunded active root: %+v", u)
	}
	// Auxiliary native material shares one cap with the actual wire arguments.
	d, err = scope.CheckInput(methods.MethodGetCode, []any{"0x" + strings.Repeat("0", 40), "pending"}, strings.Repeat("a", 4096))
	if !errors.Is(err, rpc.ErrMemoryBudget) || d.Adjudication.Reason != rpc.ReasonResourceLimit {
		t.Fatalf("auxiliary input bypassed request budget: %+v %v", d, err)
	}
}

func TestWorkloadMemoryZeroItemsAndDependenciesAreStrict(t *testing.T) {
	policy := workloadMemoryPolicy()
	policy.Small.Limits.Request.MaxItems = 0
	policy.Small.Limits.Request.MaxDependencies = 0
	r := callMemoryRuntime(t, 1, &policy)
	scope, _, err := r.BeginCall(t.Context(), CallEntryNativeRead, methods.MethodChainID)
	if err != nil {
		t.Fatal(err)
	}
	defer scope.Release()
	if _, err := scope.CheckInput(methods.MethodChainID, nil); err != nil {
		t.Fatalf("no-argument request should fit strict zero items/dependencies: %v", err)
	}
	if _, err := scope.CheckInput(methods.MethodChainID, []any{1}); !errors.Is(err, rpc.ErrMemoryBudget) {
		t.Fatalf("zero items acted as unlimited: %v", err)
	}
	var zero CallReservation
	if _, err := zero.CheckInput(methods.MethodChainID, nil); !errors.Is(err, errCallReservation) {
		t.Fatalf("zero credential did not fail cleanly: %v", err)
	}
	foreign := callMemoryRuntime(t, 1, &policy)
	forged := *scope
	forged.owner = foreign
	if _, err := forged.CheckInput(methods.MethodChainID, nil); !errors.Is(err, errCallReservation) {
		t.Fatalf("foreign credential reached input check: %v", err)
	}
}

func TestWorkloadMemoryEveryConfiguredClassRequiresCompleteLimits(t *testing.T) {
	for _, class := range []string{"small", "dynamic", "heavy"} {
		t.Run(class, func(t *testing.T) {
			policy := workloadMemoryPolicy()
			work := map[string]*Workset{"small": &policy.Small, "dynamic": &policy.Dynamic, "heavy": &policy.Heavy}[class]
			work.Limits.Request = adjudication.RequestLimits{}
			r, err := Compose(callMemoryComposition(1, &policy))
			if r != nil {
				r.Close()
			}
			if !errors.Is(err, rpc.ErrInvalidRequest) {
				t.Fatalf("incomplete %s workload bypassed validation: %v", class, err)
			}
		})
	}
}
