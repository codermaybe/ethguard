package runtime

import (
	"errors"
	"math"
	"testing"
	"time"

	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/internal/rpccall/methods"
	"github.com/codermaybe/ethguard/internal/rpccall/read"
	"github.com/codermaybe/ethguard/internal/sources/pool"
	sub "github.com/codermaybe/ethguard/internal/subscription"
	"github.com/codermaybe/ethguard/rpc"
)

func completeMemoryAmount(t *testing.T, work Workset, members int) uint64 {
	t.Helper()
	amount, err := worksetBytes(work, members)
	if err != nil {
		t.Fatal(err)
	}
	return amount
}

func extensionMemoryPolicy(t *testing.T, members int) CallMemoryPolicy {
	t.Helper()
	policy := workloadMemoryPolicy()
	policy.MaxCalls, policy.MaxWaiters, policy.WaitTimeout = 4, 2, time.Second
	for _, work := range []*Workset{&policy.Small, &policy.Dynamic, &policy.Heavy} {
		work.Limits.MaxRetainedResponseBytes = 16 << 10
	}
	policy.CapacityBytes = 4 * completeMemoryAmount(t, policy.Heavy, members)
	return policy
}

func completeMemoryRuntime(t *testing.T, members int, policy *CallMemoryPolicy) *Runtime {
	t.Helper()
	in := callMemoryComposition(members, policy)
	r, err := Compose(in)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(r.Close)
	return r
}

func TestExtensionMemoryAmountIncludesCompositeAndCheckedSum(t *testing.T) {
	policy := extensionMemoryPolicy(t, 3)
	work := policy.Heavy
	base, err := baseWorksetBytes(work.FixedBytes, work.PerMemberBytes, 3)
	if err != nil {
		t.Fatal(err)
	}
	extra, err := adjudication.ExtensionWorksetBytes(uint64(work.Limits.MaxRetainedResponseBytes), 3)
	if err != nil {
		t.Fatal(err)
	}
	wire, err := adjudication.ExtensionWorksetBytes(uint64(work.Limits.ResponseLimit), 3)
	if err != nil {
		t.Fatal(err)
	}
	if got := completeMemoryAmount(t, work, 3); got != base+extra || extra <= wire {
		t.Fatalf("complete extension amount: got=%d base=%d extra=%d wire=%d", got, base, extra, wire)
	}
	work.FixedBytes = math.MaxUint64 - 3*work.PerMemberBytes - extra + 1
	if _, err := worksetBytes(work, 3); !errors.Is(err, rpc.ErrInvalidRequest) {
		t.Fatalf("complete sum overflow accepted: %v", err)
	}
	work = policy.Heavy
	work.Limits.MaxRetainedResponseBytes = math.MaxInt64
	if _, err := worksetBytes(work, 3); !errors.Is(err, rpc.ErrInvalidRequest) {
		t.Fatalf("extension arithmetic overflow accepted: %v", err)
	}
}

func TestExtensionMemoryRootOwnsCopiedCompleteDeclaration(t *testing.T) {
	policy := extensionMemoryPolicy(t, 3)
	want, limits := completeMemoryAmount(t, policy.Small, 3), policy.Small.Limits.MaxRetainedResponseBytes
	r := completeMemoryRuntime(t, 3, &policy)
	policy.Small.Limits.MaxRetainedResponseBytes = 1
	entry, _, err := r.BeginCallEntry(t.Context(), CallEntryNativeRead, methods.MethodChainID)
	if err != nil {
		t.Fatal(err)
	}
	defer entry.Release()
	if usage := r.CallMemoryUsage(); usage.Entries != 1 || usage.ReservedBytes != 0 || entry.lease.requested != want || entry.limits.MaxRetainedResponseBytes != limits || r.callMemory.basicCallBytes != want {
		t.Fatalf("entry copied a late or incomplete amount: %+v requested=%d", usage, entry.lease.requested)
	}
	if _, err := entry.AwaitAdmission(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := entry.CheckInput(methods.MethodChainID, nil); err != nil {
		t.Fatal(err)
	}
	received, err := r.consumeCall(t.Context(), rpc.Request{Method: methods.MethodChainID}, entry)
	if err != nil || received.MaxRetainedResponseBytes != limits || r.CallMemoryUsage().ReservedBytes != want {
		t.Fatalf("consume upgraded or lost declaration: %+v / %v", received, err)
	}
	entry.Release()
	residentAssertIdle(t, r, 0)
}

func TestExtensionMemoryRejectsOneByteShortBeforeRootWork(t *testing.T) {
	policy := extensionMemoryPolicy(t, 3)
	policy.Heavy.FixedBytes += 1 << 20
	want := completeMemoryAmount(t, policy.Heavy, 3)
	policy.CapacityBytes = want - 1
	r := completeMemoryRuntime(t, 3, &policy)
	entry, decision, err := r.BeginCallEntry(t.Context(), CallEntryNativeRead, methods.MethodGetBlockByHash)
	if entry != nil || !errors.Is(err, rpc.ErrMemoryBudget) || decision.Status != rpc.Unknown || decision.Prepared != nil || decision.Adjudication.Basis != 3 || decision.Adjudication.Required != 2 || decision.Adjudication.Reason != rpc.ReasonResourceLimit {
		t.Fatalf("one byte short root reached work: %+v / %v", decision, err)
	}
	if usage := r.CallMemoryUsage(); usage.Entries != 0 || usage.PeakReservedBytes != 0 {
		t.Fatalf("impossible root claimed ownership: %+v", usage)
	}
	policy.CapacityBytes++
	exact := completeMemoryRuntime(t, 3, &policy)
	call, _, err := exact.BeginCall(t.Context(), CallEntryNativeRead, methods.MethodGetBlockByHash)
	if err != nil || exact.CallMemoryUsage().ReservedBytes != want {
		t.Fatalf("exact complete amount failed: %v", err)
	}
	call.Release()
	residentAssertIdle(t, exact, 0)
	// With no smaller class, the same shortage is a construction error.
	policy.Small, policy.Dynamic, policy.CapacityBytes = Workset{}, Workset{}, want-1
	in := callMemoryComposition(3, &policy)
	if built, err := Compose(in); built != nil || !errors.Is(err, rpc.ErrInvalidRequest) {
		if built != nil {
			built.Close()
		}
		t.Fatalf("construction accepted no executable class: %v", err)
	}
}

func TestExtensionMemoryFastClassUsesWholeAmount(t *testing.T) {
	policy := extensionMemoryPolicy(t, 1)
	policy.Dynamic.Limits.MaxRetainedResponseBytes *= 4
	small, dynamic := completeMemoryAmount(t, policy.Small, 1), completeMemoryAmount(t, policy.Dynamic, 1)
	policy.FastMaxBytes, policy.FastBytes, policy.FastEntries, policy.FastWaiters = small, small, 2, 1
	policy.CapacityBytes = 4*dynamic + small
	r := completeMemoryRuntime(t, 1, &policy)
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
		t.Fatal("extension root took a base-only fast entry")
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
		t.Fatal("byte classification ignored extensions")
	}
}

func TestExtensionMemorySubscriptionUsesCompleteRoundAndProjectionLimit(t *testing.T) {
	policy := duplexMemoryTestPolicy()
	policy.Small.Limits.ResponseLimit = 512
	for _, work := range []*Workset{&policy.Small, &policy.Dynamic, &policy.Heavy} {
		work.Limits.MaxRetainedResponseBytes = 16 << 10
	}
	policy.CapacityBytes = policy.BaselineBytes + policy.Duplex.ResidentBytes + 4*completeMemoryAmount(t, policy.Heavy, 1) + 8<<20
	dialer := &subscriptionConstructionDialer{duplexConstructionDialer: duplexConstructionDialer{limit: policy.Duplex.ReadLimit, supported: true}}
	p, err := pool.NewWithMembers(0, []pool.Member{{Name: "full-stream", URL: "ws://full-stream.invalid", Dialer: dialer}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Close)
	r, err := Build(Inputs{Pool: p, CallMemory: &policy})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(r.Close)
	if r.callMemory.basicCallBytes != completeMemoryAmount(t, policy.Small, 1) {
		t.Fatal("duplex progress floor omitted extensions")
	}
	resources, finish, err := r.BeginSubscriptionSetup(t.Context(), sub.HeadSubscriptionPolicy{MaxMessageBytes: 1024})
	if err != nil {
		t.Fatal(err)
	}
	defer finish()
	data, err := resources.Prepare(sub.RoundSpec{Kind: sub.RoundHead, ResponseLimit: 1024, WorkingBytes: 12*1024 + 16384})
	if err != nil {
		t.Fatal(err)
	}
	control, err := resources.Prepare(sub.RoundSpec{Kind: sub.RoundControl})
	if err != nil {
		t.Fatal(err)
	}
	heavy := policy.Heavy.Limits
	recovery, err := subscriptionRecoveryBytes(uint64(heavy.Request.MaxBytes), heavy.Request.MaxItems, uint64(max(int64(1024), heavy.IdentityResponseLimit, heavy.ReferenceResponseLimit)))
	if err != nil {
		t.Fatal(err)
	}
	wantData := recovery + 12*1024 + 16384
	// Small's affine fixture is a whole business read declaration; the limited
	// control capability uses one complete native declaration under its limits.
	nativeControl, err := read.NativeWorksetBytes(policy.Small.Limits, 1, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	wantControl := nativeControl.TotalBytes + 12*512 + 16384
	if data.Bytes() != wantData || control.Bytes() != wantControl || control.ControlBytes() != wantControl+512 {
		t.Fatal("subscription round omitted single-source recovery, processing or control ownership")
	}
	prepared := data.(*preparedSubscriptionRound)
	if prepared.limits.ResponseLimit != 1024 || prepared.limits.DependencyResponseLimit != 1024 || prepared.limits.MaxRetainedResponseBytes != policy.Heavy.Limits.MaxRetainedResponseBytes {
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
