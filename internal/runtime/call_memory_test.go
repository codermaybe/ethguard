package runtime

import (
	"context"
	"errors"
	"fmt"
	"math"
	"testing"
	"time"

	"github.com/codermaybe/ethguard/config"
	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/internal/rpccall/methods"
	"github.com/codermaybe/ethguard/internal/rpccall/read"
	"github.com/codermaybe/ethguard/internal/sources/pool"
	"github.com/codermaybe/ethguard/internal/sources/transport"
	"github.com/codermaybe/ethguard/rpc"
)

// These deliberately small accounting amounts exercise admission arithmetic;
// they are not calibrated production costs or claims about live heap bytes.
func callMemoryTestPolicy(n int) CallMemoryPolicy {
	return CallMemoryPolicy{
		CapacityBytes: 100 + uint64(n)*200, MaxCalls: 2, ProcessingSlots: 1,
		MaxWaiters: 1, WaitTimeout: time.Second,
		Small: Workset{
			Limits:     read.ReceiveLimits{ResponseLimit: 1024, IdentityResponseLimit: 512, ReferenceResponseLimit: 1024, DependencyResponseLimit: 1024, MaxRetainedResponseBytes: 1024, Request: adjudication.RequestLimits{MaxBytes: 4096, MaxItems: 256, MaxDepth: 16, MaxDependencies: 0}},
			FixedBytes: 100, PerMemberBytes: 200,
		},
	}
}

func callMemoryComposition(n int, policy *CallMemoryPolicy) Composition {
	in := Composition{ChainID: 1, CallMemory: policy}
	for i := range n {
		in.Upstreams = append(in.Upstreams, config.Upstream{ID: fmt.Sprintf("node-%d", i), Endpoint: fmt.Sprintf("http://node-%d.invalid", i)})
	}
	return in
}

func callMemoryRuntime(t *testing.T, n int, policy *CallMemoryPolicy) *Runtime {
	t.Helper()
	r, err := Compose(callMemoryComposition(n, policy))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(r.Close)
	return r
}

func TestCallMemoryPolicyValidation(t *testing.T) {
	cases := map[string]func(*CallMemoryPolicy){
		"zero capacity":        func(p *CallMemoryPolicy) { p.CapacityBytes = 0 },
		"minimum call":         func(p *CallMemoryPolicy) { p.CapacityBytes-- },
		"zero entries":         func(p *CallMemoryPolicy) { p.MaxCalls = 0 },
		"negative queue":       func(p *CallMemoryPolicy) { p.MaxWaiters = -1 },
		"unbounded wait":       func(p *CallMemoryPolicy) { p.WaitTimeout = 0 },
		"negative wait":        func(p *CallMemoryPolicy) { p.WaitTimeout = -1 },
		"missing business cap": func(p *CallMemoryPolicy) { p.Small.Limits.ResponseLimit = 0 },
		"missing identity cap": func(p *CallMemoryPolicy) { p.Small.Limits.IdentityResponseLimit = 0 },
		"excessive cap":        func(p *CallMemoryPolicy) { p.Small.Limits.ResponseLimit = math.MaxInt64 },
		"zero fixed cost":      func(p *CallMemoryPolicy) { p.Small.FixedBytes = 0 },
		"zero member cost":     func(p *CallMemoryPolicy) { p.Small.PerMemberBytes = 0 },
		"multiply overflow":    func(p *CallMemoryPolicy) { p.Small.PerMemberBytes = math.MaxUint64 },
		"add overflow":         func(p *CallMemoryPolicy) { p.Small.FixedBytes = math.MaxUint64 },
	}
	for name, change := range cases {
		t.Run(name, func(t *testing.T) {
			policy := callMemoryTestPolicy(2)
			change(&policy)
			r, err := Compose(callMemoryComposition(2, &policy))
			if r != nil {
				r.Close()
			}
			if !errors.Is(err, rpc.ErrInvalidRequest) {
				t.Fatalf("invalid policy admitted: runtime=%v error=%v", r, err)
			}
		})
	}
	if _, err := baseWorksetBytes(100, 200, 0); !errors.Is(err, rpc.ErrInvalidRequest) {
		t.Fatalf("empty fleet: %v", err)
	}
}

func TestCallMemoryFastPolicyValidation(t *testing.T) {
	base := callMemoryTestPolicy(1)
	base.CapacityBytes, base.MaxCalls, base.MaxWaiters = 1000, 4, 4
	base.FastMaxBytes, base.FastBytes = 300, 300
	base.FastEntries, base.FastWaiters = 2, 2
	for name, change := range map[string]func(*CallMemoryPolicy){
		"missing request threshold": func(p *CallMemoryPolicy) { p.FastMaxBytes = 0 },
		"missing byte reserve":      func(p *CallMemoryPolicy) { p.FastBytes = 0 },
		"request exceeds reserve":   func(p *CallMemoryPolicy) { p.FastMaxBytes = 301 },
		"no ordinary bytes":         func(p *CallMemoryPolicy) { p.FastBytes = p.CapacityBytes },
		"no possible ordinary size": func(p *CallMemoryPolicy) { p.FastBytes = 700 },
		"no fast entries":           func(p *CallMemoryPolicy) { p.FastEntries = 0 },
		"negative fast entries":     func(p *CallMemoryPolicy) { p.FastEntries = -1 },
		"no ordinary entries":       func(p *CallMemoryPolicy) { p.FastEntries = p.MaxCalls },
		"no fast waiters":           func(p *CallMemoryPolicy) { p.FastWaiters = 0 },
		"negative fast waiters":     func(p *CallMemoryPolicy) { p.FastWaiters = -1 },
		"no ordinary waiters":       func(p *CallMemoryPolicy) { p.FastWaiters = p.MaxWaiters },
		"queue share without queue": func(p *CallMemoryPolicy) { p.MaxWaiters = 0 },
	} {
		t.Run(name, func(t *testing.T) {
			policy := base
			change(&policy)
			r, err := Compose(callMemoryComposition(1, &policy))
			if r != nil {
				r.Close()
			}
			if !errors.Is(err, rpc.ErrInvalidRequest) {
				t.Fatalf("invalid class shares admitted: runtime=%v err=%v", r, err)
			}
		})
	}
	for _, queued := range []bool{false, true} {
		policy := base
		if !queued {
			policy.MaxWaiters, policy.FastWaiters, policy.WaitTimeout = 0, 0, 0
		}
		r, err := Compose(callMemoryComposition(1, &policy))
		if err != nil {
			t.Fatalf("valid fast policy (queued=%v): %v", queued, err)
		}
		r.Close()
	}
}

func TestCallMemoryFastPolicyRequiresAWorksetThatActuallyFits(t *testing.T) {
	policy := callMemoryTestPolicy(1)
	policy.CapacityBytes, policy.MaxCalls, policy.MaxWaiters = 1000, 4, 4
	policy.FastMaxBytes, policy.FastBytes = 100, 500
	policy.FastEntries, policy.FastWaiters = 2, 2
	// This one supported workset fits the total but cannot use the fast
	// reserve: admitting the configuration would leave every call impossible.
	policy.Small.FixedBytes, policy.Small.PerMemberBytes = 600, 200
	r, err := Compose(callMemoryComposition(1, &policy))
	if r != nil {
		r.Close()
	}
	if !errors.Is(err, rpc.ErrInvalidRequest) {
		t.Fatalf("configuration has no executable workset: runtime=%v err=%v", r, err)
	}
	policy.Small.FixedBytes = 300 // exactly the ordinary class's 500 bytes
	r, err = Compose(callMemoryComposition(1, &policy))
	if err != nil {
		t.Fatalf("ordinary workset at its real capacity: %v", err)
	}
	r.Close()
}

func TestCallMemoryBaselineConstructionChecks(t *testing.T) {
	base := callMemoryTestPolicy(1)
	base.MaxResidents = 2
	base.EvidenceBytes = 40
	minimum, err := minimumCallMemoryBaseline(base, 1)
	if err != nil {
		t.Fatal(err)
	}
	base.BaselineBytes = minimum
	base.CapacityBytes = minimum + base.EvidenceBytes + 300
	for name, change := range map[string]func(*CallMemoryPolicy){
		"missing baseline":           func(p *CallMemoryPolicy) { p.BaselineBytes = 0 },
		"metadata below minimum":     func(p *CallMemoryPolicy) { p.BaselineBytes-- },
		"baseline exceeds total":     func(p *CallMemoryPolicy) { p.BaselineBytes = p.CapacityBytes + 1 },
		"evidence addition overflow": func(p *CallMemoryPolicy) { p.CapacityBytes, p.EvidenceBytes = math.MaxUint64, math.MaxUint64 },
		"no remaining workset":       func(p *CallMemoryPolicy) { p.CapacityBytes-- },
		"negative residents":         func(p *CallMemoryPolicy) { p.MaxResidents = -1 },
	} {
		t.Run(name, func(t *testing.T) {
			policy := base
			change(&policy)
			r, err := Compose(callMemoryComposition(1, &policy))
			if r != nil {
				r.Close()
			}
			if !errors.Is(err, rpc.ErrInvalidRequest) {
				t.Fatalf("invalid static baseline/evidence accepted: runtime=%v err=%v", r, err)
			}
		})
	}
	r := callMemoryRuntime(t, 1, &base)
	usage := r.CallMemoryUsage()
	if usage.CallCapacityBytes != 300 || usage.TotalReservedBytes != minimum+40 || usage.EvidenceReservedBytes != 0 || usage.ReservedBytes != 0 {
		t.Fatalf("static construction accounting: %+v", usage)
	}
	reservation, _, err := r.BeginCall(t.Context(), CallEntryNativeRead, methods.MethodChainID)
	if err != nil {
		t.Fatalf("exact remaining workset should fit: %v", err)
	}
	reservation.Release()
}

func TestCallMemoryFastGeometryUsesCapacityAfterBaselineAndEvidence(t *testing.T) {
	policy := callMemoryTestPolicy(1)
	policy.MaxCalls, policy.MaxWaiters = 4, 4
	policy.FastMaxBytes, policy.FastBytes = 300, 300
	policy.FastEntries, policy.FastWaiters = 2, 2
	minimum, err := minimumCallMemoryBaseline(policy, 1)
	if err != nil {
		t.Fatal(err)
	}
	policy.BaselineBytes, policy.EvidenceBytes = minimum, 40
	policy.CapacityBytes = minimum + 40 + 600
	r, err := Compose(callMemoryComposition(1, &policy))
	if r != nil {
		r.Close()
	}
	if !errors.Is(err, rpc.ErrInvalidRequest) {
		t.Fatalf("fast geometry used total instead of shared remaining bytes: %v", err)
	}
	policy.CapacityBytes++
	r = callMemoryRuntime(t, 1, &policy)
	if got := r.CallMemoryUsage().CallCapacityBytes; got != 601 {
		t.Fatalf("remaining class capacity = %d, want 601", got)
	}
}

func TestCallMemoryOwnsPolicyAndCloseDoesNotRefund(t *testing.T) {
	policy := callMemoryTestPolicy(2)
	r := callMemoryRuntime(t, 2, &policy)
	policy.CapacityBytes, policy.Small.PerMemberBytes = 1, 1
	policy.Small.Limits.ResponseLimit = 1
	scope, _, err := r.BeginCall(t.Context(), CallEntryNativeRead, methods.MethodChainID)
	if err != nil {
		t.Fatal(err)
	}
	defer scope.Release()
	if u := r.CallMemoryUsage(); u.ReservedBytes != 500 || u.Entries != 1 || u.Waiters != 0 {
		t.Fatalf("owned policy usage: %+v", u)
	}
	if _, err := scope.CheckInput(methods.MethodChainID, nil); err != nil {
		t.Fatal(err)
	}
	limits, err := r.consumeCall(t.Context(), rpc.Request{Method: methods.MethodChainID}, scope)
	if err != nil || limits.ResponseLimit != 1024 || limits.IdentityResponseLimit != 512 {
		t.Fatalf("owned caps: %+v / %v", limits, err)
	}
	r.Close()
	if u := r.CallMemoryUsage(); !u.Closed || u.ReservedBytes != 500 || u.Entries != 1 {
		t.Fatalf("Close refunded a live root: %+v", u)
	}
	_, decision, err := r.BeginCall(t.Context(), CallEntryNativeRead, methods.MethodChainID)
	if !errors.Is(err, pool.ErrClosed) || errors.Is(err, rpc.ErrMemoryBudget) || decision.Adjudication.Reason != rpc.ReasonUnassessed {
		t.Fatalf("closed admission: %+v / %v", decision, err)
	}
	scope.Release()
	scope.Release()
	if u := r.CallMemoryUsage(); u.ReservedBytes != 0 || u.Entries != 0 || u.PeakReservedBytes != 500 {
		t.Fatalf("last root did not release exactly once: %+v", u)
	}
}

func TestCallMemoryReservationIsRequiredAndSingleUse(t *testing.T) {
	policy := callMemoryTestPolicy(1)
	r := callMemoryRuntime(t, 1, &policy)
	other := callMemoryRuntime(t, 1, &policy)
	ordinary := callMemoryRuntime(t, 1, nil)
	scope, _, err := r.BeginCall(t.Context(), CallEntryNativeRead, methods.MethodChainID)
	if err != nil {
		t.Fatal(err)
	}
	defer scope.Release()
	req := rpc.Request{Method: methods.MethodChainID}
	for _, test := range []struct {
		name    string
		r       *Runtime
		request rpc.Request
		scope   *CallReservation
	}{
		{"missing", r, req, nil},
		{"wrong owner", other, req, scope},
		{"unbudgeted owner", ordinary, req, scope},
		{"wrong method", r, rpc.Request{Method: "net_version"}, scope},
	} {
		t.Run(test.name, func(t *testing.T) {
			decision, err := test.r.ReadStrict(t.Context(), test.request, test.scope)
			if !errors.Is(err, rpc.ErrInvalidRequest) || decision.Status != rpc.Unknown || decision.Prepared != nil || decision.Value != nil {
				t.Fatalf("invalid credential reached execution: %+v / %v", decision, err)
			}
		})
	}
	if _, err := scope.CheckInput(methods.MethodChainID, []any{1}); !errors.Is(err, rpc.ErrInvalidRequest) || scope.checked {
		t.Fatalf("invalid chain ID parameters passed input validation: %v", err)
	}
	if _, err := scope.CheckInput(methods.MethodChainID, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := r.consumeCall(t.Context(), req, scope); err != nil {
		t.Fatalf("failed checks consumed the valid scope: %v", err)
	}
	if _, err := r.ReadStrict(t.Context(), req, scope); !errors.Is(err, errCallReservation) {
		t.Fatalf("scope reused: %v", err)
	}
	scope.Release()
	released, _, err := r.BeginCall(t.Context(), CallEntryNativeRead, methods.MethodChainID)
	if err != nil {
		t.Fatal(err)
	}
	released.Release()
	if _, err := r.ReadStrict(t.Context(), req, released); !errors.Is(err, errCallReservation) {
		t.Fatalf("released scope accepted: %v", err)
	}
	if _, err := ordinary.consumeCall(t.Context(), req, nil); err != nil {
		t.Fatalf("ordinary nil scope changed: %v", err)
	}
}

func TestCallMemoryRejectionsRetainFixedBasisWithoutSnapshots(t *testing.T) {
	policy := callMemoryTestPolicy(5)
	policy.MaxCalls, policy.MaxWaiters = 1, 0
	r := callMemoryRuntime(t, 5, &policy)
	scope, _, err := r.BeginCall(t.Context(), CallEntryNativeRead, methods.MethodChainID)
	if err != nil {
		t.Fatal(err)
	}
	defer scope.Release()
	_, decision, err := r.BeginCall(t.Context(), CallEntryNativeRead, methods.MethodChainID)
	if !errors.Is(err, rpc.ErrMemoryBudget) || decision.Status != rpc.Unknown || decision.Adjudication.Reason != rpc.ReasonResourceLimit {
		t.Fatalf("resource rejection: %+v / %v", decision, err)
	}
	if decision.Adjudication.Basis != 5 || decision.Adjudication.Required != 3 || decision.Prepared != nil || len(decision.Sources) != 0 || decision.Value != nil {
		t.Fatalf("rejection invented facts or shrank N/Q: %+v", decision)
	}
	for _, entry := range []struct {
		kind   CallEntry
		method string
	}{
		{CallEntryUnsupported, methods.MethodChainID},
		{CallEntryNativeRead, methods.MethodGetCode},
		{CallEntryNativeRead, "eth_unregistered"},
	} {
		_, decision, err := r.BeginCall(t.Context(), entry.kind, entry.method)
		if !errors.Is(err, rpc.ErrInvalidRequest) || errors.Is(err, rpc.ErrMemoryBudget) || decision.Adjudication.Reason != rpc.ReasonUnassessed {
			t.Fatalf("unsupported shape misclassified: %+v / %v", decision, err)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, _, err := r.BeginCall(ctx, CallEntryNativeRead, methods.MethodChainID); !errors.Is(err, context.Canceled) {
		t.Fatalf("entry fullness hid caller cancellation: %v", err)
	}
}

func TestCallMemoryRejectsUnsupportedFleetBeforeAdmission(t *testing.T) {
	policy := callMemoryTestPolicy(2)
	in := callMemoryComposition(2, &policy)
	in.Upstreams[1].Endpoint = "ws://unsupported.invalid"
	r, err := Compose(in)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(r.Close)
	_, decision, err := r.BeginCall(t.Context(), CallEntryNativeRead, methods.MethodChainID)
	if !errors.Is(err, transport.ErrBoundedReadUnsupported) || errors.Is(err, rpc.ErrMemoryBudget) || decision.Adjudication.Basis != 2 {
		t.Fatalf("fleet capability rejection: %+v / %v", decision, err)
	}
	if u := r.CallMemoryUsage(); u.ReservedBytes != 0 || u.PeakReservedBytes != 0 || u.Entries != 0 {
		t.Fatalf("unsupported fleet acquired bytes: %+v", u)
	}
}
