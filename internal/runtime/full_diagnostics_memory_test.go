package runtime

import (
	"errors"
	"math"
	"testing"
	"time"

	"github.com/codermaybe/ethguard/internal/jsonsafe"
	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/internal/rpccall/methods"
	"github.com/codermaybe/ethguard/internal/sources/pool"
	sub "github.com/codermaybe/ethguard/internal/subscription"
	"github.com/codermaybe/ethguard/rpc"
)

func fullMemoryLimits() adjudication.FieldAggregationLimits {
	return adjudication.FieldAggregationLimits{MaxPathBytes: 64 << 10, MaxLeaves: 256, MaxValueBytes: 64 << 10, MaxSourceRefs: 1024, MaxProjectionBytes: 16 << 10}
}

func fullMemoryAmount(t *testing.T, work Workset, members int) uint64 {
	t.Helper()
	amount, err := worksetBytes(work, members)
	if err != nil {
		t.Fatal(err)
	}
	return amount
}

func fullMemoryPolicy(t *testing.T, members int) CallMemoryPolicy {
	t.Helper()
	policy := workloadMemoryPolicy()
	policy.MaxCalls, policy.MaxWaiters, policy.WaitTimeout = 4, 2, time.Second
	for _, work := range []*Workset{&policy.Small, &policy.Dynamic, &policy.Heavy} {
		work.Limits.MaxRetainedResponseBytes = 16 << 10
		work.Limits.FieldAggregation = fullMemoryLimits()
	}
	policy.CapacityBytes = 4 * fullMemoryAmount(t, policy.Heavy, members)
	return policy
}

func fullMemoryRuntime(t *testing.T, members int, policy *CallMemoryPolicy) *Runtime {
	t.Helper()
	in := callMemoryComposition(members, policy)
	in.FullCoreDiagnostics = true
	r, err := Compose(in)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(r.Close)
	return r
}

func TestFullDiagnosticsMemoryConstructionModeAndDeclaration(t *testing.T) {
	for _, full := range []bool{false, true} {
		in := callMemoryComposition(3, nil)
		in.FullCoreDiagnostics = full
		r, err := Compose(in)
		if err != nil || r == nil || r.CallMemoryEnabled() {
			t.Fatalf("ordinary diagnostic construction changed: full=%v err=%v", full, err)
		}
		r.Close()
	}
	for name, mutate := range map[string]func(*CallMemoryPolicy, *bool){
		"mode off with declaration": func(_ *CallMemoryPolicy, full *bool) { *full = false },
		"missing small": func(p *CallMemoryPolicy, _ *bool) {
			p.Small.Limits.FieldAggregation = adjudication.FieldAggregationLimits{}
		},
		"missing dynamic": func(p *CallMemoryPolicy, _ *bool) {
			p.Dynamic.Limits.FieldAggregation = adjudication.FieldAggregationLimits{}
		},
		"missing heavy": func(p *CallMemoryPolicy, _ *bool) {
			p.Heavy.Limits.FieldAggregation = adjudication.FieldAggregationLimits{}
		},
		"partial": func(p *CallMemoryPolicy, _ *bool) { p.Small.Limits.FieldAggregation.MaxLeaves = 0 },
		"projection above JSON": func(p *CallMemoryPolicy, _ *bool) {
			p.Small.Limits.FieldAggregation.MaxProjectionBytes = uint64(jsonsafe.MaxBodyBytes) + 1
		},
		"path overflow":           func(p *CallMemoryPolicy, _ *bool) { p.Small.Limits.FieldAggregation.MaxPathBytes = math.MaxUint64 },
		"source backing overflow": func(p *CallMemoryPolicy, _ *bool) { p.Heavy.Limits.FieldAggregation.MaxSourceRefs = math.MaxUint64 },
		"legacy quantity":         func(p *CallMemoryPolicy, _ *bool) { p.Small = Workset{}; p.Quantity = callMemoryTestPolicy(3).Quantity },
	} {
		t.Run(name, func(t *testing.T) {
			policy := fullMemoryPolicy(t, 3)
			full := true
			mutate(&policy, &full)
			dialer := &duplexConstructionDialer{limit: 4096, supported: true}
			p := duplexConstructionPool(t, 3, dialer)
			r, err := Build(Inputs{Pool: p, CallMemory: &policy, FullCoreDiagnostics: full})
			if r != nil {
				r.Close()
			}
			if !errors.Is(err, rpc.ErrInvalidRequest) || dialer.dials.Load() != 0 {
				t.Fatalf("invalid declaration reached runtime/network: %v dials=%d", err, dialer.dials.Load())
			}
		})
	}
	// Absent work classes stay unsupported; full mode does not fill defaults.
	policy := fullMemoryPolicy(t, 3)
	policy.Dynamic, policy.Heavy = Workset{}, Workset{}
	r := fullMemoryRuntime(t, 3, &policy)
	if call, _, err := r.BeginCallEntry(t.Context(), CallEntryNativeRead, methods.MethodGetCode); call != nil || !errors.Is(err, rpc.ErrInvalidRequest) {
		t.Fatalf("full mode enabled an undeclared workload: %v", err)
	}
	ordinary := workloadMemoryPolicy()
	plain := callMemoryRuntime(t, 3, &ordinary)
	if plain.callPolicy.Small.Limits.FieldAggregation != (adjudication.FieldAggregationLimits{}) {
		t.Fatal("ordinary controlled construction inferred diagnostics")
	}
}

func TestFullDiagnosticsMemoryAmountIncludesCompositeAndCheckedSum(t *testing.T) {
	policy := fullMemoryPolicy(t, 3)
	work := policy.Heavy
	base, err := quantityWorksetBytes(QuantityWorkset{FixedBytes: work.FixedBytes, PerMemberBytes: work.PerMemberBytes}, 3)
	if err != nil {
		t.Fatal(err)
	}
	extra, err := adjudication.FieldAggregationWorksetBytes(work.Limits.FieldAggregation, 3, work.Limits.MaxRetainedResponseBytes)
	if err != nil {
		t.Fatal(err)
	}
	wireOnly, err := adjudication.FieldAggregationWorksetBytes(work.Limits.FieldAggregation, 3, work.Limits.ResponseLimit)
	if err != nil {
		t.Fatal(err)
	}
	if got := fullMemoryAmount(t, work, 3); got != base+extra || extra <= wireOnly {
		t.Fatalf("composite raw missing from complete root: got=%d base=%d extra=%d wire=%d", got, base, extra, wireOnly)
	}
	work.Limits.FieldAggregation = adjudication.FieldAggregationLimits{}
	if got := fullMemoryAmount(t, work, 3); got != base {
		t.Fatalf("default amount changed: got=%d base=%d", got, base)
	}
	work = policy.Heavy
	work.FixedBytes = math.MaxUint64 - 3*work.PerMemberBytes - extra + 1
	if _, err := worksetBytes(work, 3); !errors.Is(err, rpc.ErrInvalidRequest) {
		t.Fatalf("base plus diagnostic overflow accepted: %v", err)
	}
	work = policy.Heavy
	work.Limits.MaxRetainedResponseBytes = math.MaxInt64
	if _, err := worksetBytes(work, 3); !errors.Is(err, rpc.ErrInvalidRequest) {
		t.Fatalf("full raw arithmetic overflow accepted: %v", err)
	}
}

func TestFullDiagnosticsMemoryRootOwnsCopiedCompleteDeclaration(t *testing.T) {
	policy := fullMemoryPolicy(t, 3)
	want, limits := fullMemoryAmount(t, policy.Small, 3), policy.Small.Limits.FieldAggregation
	r := fullMemoryRuntime(t, 3, &policy)
	policy.Small.Limits.FieldAggregation.MaxPathBytes = 1
	policy.Small.Limits.MaxRetainedResponseBytes = 1
	entry, _, err := r.BeginCallEntry(t.Context(), CallEntryNativeRead, methods.MethodChainID)
	if err != nil {
		t.Fatal(err)
	}
	defer entry.Release()
	if usage := r.CallMemoryUsage(); usage.Entries != 1 || usage.ReservedBytes != 0 || entry.lease.requested != want || entry.limits.FieldAggregation != limits || r.callMemory.basicCallBytes != want {
		t.Fatalf("entry copied a late or incomplete amount: %+v requested=%d", usage, entry.lease.requested)
	}
	if _, err := entry.AwaitAdmission(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := entry.CheckInput(methods.MethodChainID, nil); err != nil {
		t.Fatal(err)
	}
	received, err := r.consumeCall(t.Context(), rpc.Request{Method: methods.MethodChainID}, entry)
	if err != nil || received.FieldAggregation != limits || r.CallMemoryUsage().ReservedBytes != want {
		t.Fatalf("consume upgraded or lost declaration: %+v / %v", received, err)
	}
	entry.Release()
	residentAssertIdle(t, r, 0)
}

func TestFullDiagnosticsMemoryRejectsOneByteShortBeforeRootWork(t *testing.T) {
	policy := fullMemoryPolicy(t, 3)
	policy.Heavy.FixedBytes += 1 << 20
	want := fullMemoryAmount(t, policy.Heavy, 3)
	policy.CapacityBytes = want - 1
	r := fullMemoryRuntime(t, 3, &policy)
	entry, decision, err := r.BeginCallEntry(t.Context(), CallEntryNativeRead, methods.MethodGetBlockByHash)
	if entry != nil || !errors.Is(err, rpc.ErrMemoryBudget) || decision.Status != rpc.Unknown || decision.Prepared != nil || decision.Adjudication.Basis != 3 || decision.Adjudication.Required != 2 || decision.Adjudication.Reason != rpc.ReasonResourceLimit {
		t.Fatalf("one byte short root reached work: %+v / %v", decision, err)
	}
	if usage := r.CallMemoryUsage(); usage.Entries != 0 || usage.PeakReservedBytes != 0 {
		t.Fatalf("impossible root claimed ownership: %+v", usage)
	}
	policy.CapacityBytes++
	exact := fullMemoryRuntime(t, 3, &policy)
	call, _, err := exact.BeginCall(t.Context(), CallEntryNativeRead, methods.MethodGetBlockByHash)
	if err != nil || exact.CallMemoryUsage().ReservedBytes != want {
		t.Fatalf("exact complete amount failed: %v", err)
	}
	call.Release()
	residentAssertIdle(t, exact, 0)
	// With no smaller class, the same shortage is a construction error.
	policy.Small, policy.Dynamic, policy.CapacityBytes = Workset{}, Workset{}, want-1
	in := callMemoryComposition(3, &policy)
	in.FullCoreDiagnostics = true
	if built, err := Compose(in); built != nil || !errors.Is(err, rpc.ErrInvalidRequest) {
		if built != nil {
			built.Close()
		}
		t.Fatalf("construction accepted no executable class: %v", err)
	}
}

func TestFullDiagnosticsMemoryFastClassUsesWholeAmount(t *testing.T) {
	policy := fullMemoryPolicy(t, 1)
	policy.Dynamic.Limits.FieldAggregation.MaxLeaves *= 4
	small, dynamic := fullMemoryAmount(t, policy.Small, 1), fullMemoryAmount(t, policy.Dynamic, 1)
	policy.FastMaxBytes, policy.FastBytes, policy.FastEntries, policy.FastWaiters = small, small, 2, 1
	policy.CapacityBytes = 4*dynamic + small
	r := fullMemoryRuntime(t, 1, &policy)
	base := policy.Dynamic.FixedBytes + policy.Dynamic.PerMemberBytes
	if base > small || dynamic <= small {
		t.Fatal("fixture does not cross the complete-amount fast threshold")
	}
	normal, _, err := r.BeginCallEntry(t.Context(), CallEntryNativeRead, methods.MethodGetCode)
	if err != nil {
		t.Fatal(err)
	}
	defer normal.Release()
	if r.callMemory.fastEntries != 0 || normal.lease.requested != dynamic {
		t.Fatal("diagnostic root took a base-only fast entry")
	}
	var smallEntries []*CallReservation
	for range 2 {
		entry, _, err := r.BeginCallEntry(t.Context(), CallEntryNativeRead, methods.MethodChainID)
		if err != nil {
			t.Fatal(err)
		}
		defer entry.Release()
		smallEntries = append(smallEntries, entry)
	}
	if extra, _, err := r.BeginCallEntry(t.Context(), CallEntryNativeRead, methods.MethodChainID); extra != nil || !errors.Is(err, rpc.ErrMemoryBudget) {
		t.Fatalf("fast entry share was not bounded: %v", err)
	}
	second, _, err := r.BeginCallEntry(t.Context(), CallEntryNativeRead, methods.MethodGetCode)
	if err != nil {
		t.Fatalf("small entries took ordinary share: %v", err)
	}
	defer second.Release()
	if _, err := normal.AwaitAdmission(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := smallEntries[0].AwaitAdmission(t.Context()); err != nil {
		t.Fatal(err)
	}
	if r.callMemory.fastUsed != small || r.CallMemoryUsage().ReservedBytes != dynamic+small {
		t.Fatal("byte classification ignored diagnostics")
	}
}

func TestFullDiagnosticsMemorySubscriptionUsesCompleteRoundAndProjectionLimit(t *testing.T) {
	policy := duplexMemoryTestPolicy()
	policy.Small.Limits.ResponseLimit = 512
	for _, work := range []*Workset{&policy.Small, &policy.Dynamic, &policy.Heavy} {
		work.Limits.FieldAggregation = fullMemoryLimits()
		work.Limits.MaxRetainedResponseBytes = 16 << 10
	}
	policy.CapacityBytes = policy.BaselineBytes + policy.Duplex.ResidentBytes + 4*fullMemoryAmount(t, policy.Heavy, 1) + 8<<20
	dialer := &subscriptionConstructionDialer{duplexConstructionDialer: duplexConstructionDialer{limit: policy.Duplex.ReadLimit, supported: true}}
	p, err := pool.NewWithMembers(0, []pool.Member{{Name: "full-stream", URL: "ws://full-stream.invalid", Dialer: dialer}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Close)
	r, err := Build(Inputs{Pool: p, CallMemory: &policy, FullCoreDiagnostics: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(r.Close)
	if r.callMemory.basicCallBytes != fullMemoryAmount(t, policy.Small, 1) {
		t.Fatal("duplex progress floor omitted diagnostics")
	}
	resources, finish, err := r.BeginSubscriptionSetup(t.Context(), sub.HeadSubscriptionPolicy{MaxMessageBytes: 1024})
	if err != nil {
		t.Fatal(err)
	}
	defer finish()
	data, err := resources.Prepare(sub.RoundSpec{Kind: sub.RoundHead, ResponseLimit: 1024, WorkingBytes: 256*1024 + 16384})
	if err != nil {
		t.Fatal(err)
	}
	control, err := resources.Prepare(sub.RoundSpec{Kind: sub.RoundControl})
	if err != nil {
		t.Fatal(err)
	}
	wantData := fullMemoryAmount(t, policy.Heavy, 1) + 256*1024 + 16384
	wantControl := fullMemoryAmount(t, policy.Small, 1) + 256*512 + 16384
	if data.Bytes() != wantData || control.Bytes() != wantControl || control.ControlBytes() != wantControl+512 {
		t.Fatal("subscription used a second diagnostic formula or base-only amount")
	}
	prepared := data.(*preparedSubscriptionRound)
	if prepared.limits.ResponseLimit != 1024 || prepared.limits.DependencyResponseLimit != 1024 || prepared.limits.FieldAggregation != policy.Heavy.Limits.FieldAggregation || prepared.limits.MaxRetainedResponseBytes != policy.Heavy.Limits.MaxRetainedResponseBytes {
		t.Fatal("tightened subscription response silently tightened projection declaration")
	}
	largest := max(data.Bytes(), control.Bytes())
	setup := resources.(*subscriptionResources).setup
	if setup.maxRound != largest {
		t.Fatalf("setup maxRound=%d want=%d", setup.maxRound, largest)
	}
	before := r.CallMemoryUsage()
	residentBytes := before.CallCapacityBytes - largest
	if release, err := resources.AcquireResident(t.Context(), residentBytes+1, 0); release != nil || !errors.Is(err, rpc.ErrMemoryBudget) || r.CallMemoryUsage() != before {
		t.Fatalf("resident stole one byte of complete round: %v", err)
	}
	release, err := resources.AcquireResident(t.Context(), residentBytes, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	found := false
	for _, state := range r.callMemory.residents {
		if state.bytes == residentBytes {
			found = true
			if state.maxRound != largest {
				t.Fatal("resident lost setup maxRound")
			}
		}
	}
	if !found {
		t.Fatal("exact resident was not retained")
	}
	round, err := data.BeginEntry(t.Context(), t.Context(), t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer round.Release()
	if err := round.AwaitAdmission(); err != nil {
		t.Fatal(err)
	}
	if usage := r.CallMemoryUsage(); usage.ReservedBytes != data.Bytes() || dialer.dials.Load() != 0 {
		t.Fatalf("real round admission differs from prepared amount: %+v", usage)
	}
	round.Release()
	release()
	if usage := r.CallMemoryUsage(); usage.Entries != 0 || usage.ReservedBytes != 0 || usage.ResidentReservedBytes != policy.Duplex.ResidentBytes {
		t.Fatalf("round cleanup returned another owner: %+v", usage)
	}
}
