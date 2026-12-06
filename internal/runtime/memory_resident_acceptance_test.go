package runtime

import (
	"context"
	"errors"
	"math"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/codermaybe/ethguard/internal/rpccall/methods"
	"github.com/codermaybe/ethguard/internal/sources/pool"
	"github.com/codermaybe/ethguard/rpc"
)

// This explicit test allowance exceeds the structural floor; it is neither a
// calibrated baseline estimate nor a production default.
const residentTestBaseline = uint64(1 << 20)

func residentMemoryPolicy() CallMemoryPolicy {
	policy := workloadMemoryPolicy()
	policy.BaselineBytes = residentTestBaseline
	policy.CapacityBytes, policy.MaxCalls, policy.MaxWaiters = residentTestBaseline+100*memoryTestUnit, 8, 6
	policy.WaitTimeout, policy.MaxResidents = time.Second, 4
	policy.Small = memoryTestWorkset(policy.Small.Limits, 10*memoryTestUnit, 10*memoryTestUnit)
	policy.Dynamic = memoryTestWorkset(policy.Dynamic.Limits, 25*memoryTestUnit, 25*memoryTestUnit)
	policy.Heavy = memoryTestWorkset(policy.Heavy.Limits, 40*memoryTestUnit, 40*memoryTestUnit)
	return policy
}

func residentAcquire(t *testing.T, r *Runtime, bytes, round uint64) *ResidentReservation {
	t.Helper()
	owner, err := r.TryAcquireResident(t.Context(), bytes, round)
	if err != nil || owner == nil {
		t.Fatalf("resident admission %d/%d: owner=%v err=%v", bytes, round, owner, err)
	}
	t.Cleanup(owner.Release)
	return owner
}

func residentCall(t *testing.T, r *Runtime, method string) *CallReservation {
	t.Helper()
	call, _, err := r.BeginCall(t.Context(), CallEntryNativeRead, method)
	if err != nil || call == nil {
		t.Fatalf("call admission %s: call=%v err=%v", method, call, err)
	}
	t.Cleanup(call.Release)
	return call
}

func residentAssertIdle(t *testing.T, r *Runtime, static uint64) {
	t.Helper()
	u := r.CallMemoryUsage()
	if u.ReservedBytes != 0 || u.ResidentReservedBytes != 0 || u.EvidenceReservedBytes != 0 || u.Entries != 0 || u.Waiters != 0 || u.Residents != 0 || u.TotalReservedBytes != static {
		t.Fatalf("last owners did not release dynamic state: %+v", u)
	}
}

func TestMemoryResidentUsesAllOwnersMaximumRound(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		policy := residentMemoryPolicy()
		r := callMemoryRuntime(t, 1, &policy)
		large := residentAcquire(t, r, 40*memoryTestUnit, 50*memoryTestUnit)
		before, start := r.CallMemoryUsage(), time.Now()
		if owner, err := r.TryAcquireResident(t.Context(), 20*memoryTestUnit, 10*memoryTestUnit); owner != nil || !errors.Is(err, rpc.ErrMemoryBudget) {
			t.Fatalf("new owner's smaller round hid the existing 50-byte requirement: %v / %v", owner, err)
		}
		if after := r.CallMemoryUsage(); after != before || !time.Now().Equal(start) {
			t.Fatalf("failed resident admission waited or changed ownership: before=%+v after=%+v", before, after)
		}
		small := residentAcquire(t, r, 10*memoryTestUnit, 10*memoryTestUnit)
		large.Release()
		// The released maximum must disappear even while another owner lives.
		replacement := residentAcquire(t, r, 70*memoryTestUnit, 0)
		call := residentCall(t, r, methods.MethodChainID)
		if u := r.CallMemoryUsage(); u.ResidentReservedBytes != 80*memoryTestUnit || u.ReservedBytes != 20*memoryTestUnit || u.CallCapacityBytes != 20*memoryTestUnit || u.TotalReservedBytes != residentTestBaseline+100*memoryTestUnit {
			t.Fatalf("basic call lost its remaining progress capacity: %+v", u)
		}
		call.Release()
		small.Release()
		replacement.Release()
		residentAssertIdle(t, r, residentTestBaseline)
	})
}

func TestMemoryResidentResizeIsAtomicAndCannotLowerRound(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		policy := residentMemoryPolicy()
		r := callMemoryRuntime(t, 1, &policy)
		owner := residentAcquire(t, r, 30*memoryTestUnit, 50*memoryTestUnit)
		other := residentAcquire(t, r, 10*memoryTestUnit, 10*memoryTestUnit)
		for _, candidate := range [][2]uint64{{50 * memoryTestUnit, 50 * memoryTestUnit}, {30 * memoryTestUnit, 70 * memoryTestUnit}, {math.MaxUint64, math.MaxUint64}} {
			before, start := r.CallMemoryUsage(), time.Now()
			if err := owner.Resize(t.Context(), candidate[0], candidate[1]); !errors.Is(err, rpc.ErrMemoryBudget) {
				t.Fatalf("impossible resize %v: %v", candidate, err)
			}
			if after := r.CallMemoryUsage(); after != before || !time.Now().Equal(start) {
				t.Fatalf("failed resize changed the old reservation: before=%+v after=%+v", before, after)
			}
		}
		// A failed increase to 70 must not poison the maximum of live owners.
		third := residentAcquire(t, r, 10*memoryTestUnit, 10*memoryTestUnit)
		before := r.CallMemoryUsage()
		if err := owner.Resize(t.Context(), 20*memoryTestUnit, 40*memoryTestUnit); !errors.Is(err, rpc.ErrInvalidRequest) || r.CallMemoryUsage() != before {
			t.Fatalf("round requirement fell while the same owner remained live: %v", err)
		}
		if err := owner.Resize(t.Context(), 20*memoryTestUnit, 50*memoryTestUnit); err != nil {
			t.Fatalf("valid resident shrink: %v", err)
		}
		before = r.CallMemoryUsage()
		if extra, err := r.TryAcquireResident(t.Context(), 11*memoryTestUnit, 0); extra != nil || !errors.Is(err, rpc.ErrMemoryBudget) || r.CallMemoryUsage() != before {
			t.Fatalf("shrinking bytes also shrank the owner's declared round: %v / %v", extra, err)
		}
		owner.Release()
		replacement := residentAcquire(t, r, 60*memoryTestUnit, 0)
		other.Release()
		third.Release()
		replacement.Release()
		residentAssertIdle(t, r, residentTestBaseline)
	})
}

func TestMemoryResidentLimitCancellationAndRelease(t *testing.T) {
	policy := residentMemoryPolicy()
	policy.MaxResidents = 2
	r := callMemoryRuntime(t, 1, &policy)
	first, second := residentAcquire(t, r, 10*memoryTestUnit, 0), residentAcquire(t, r, 10*memoryTestUnit, 0)
	before := r.CallMemoryUsage()
	if extra, err := r.TryAcquireResident(t.Context(), 1, 0); extra != nil || !errors.Is(err, rpc.ErrMemoryBudget) || r.CallMemoryUsage() != before {
		t.Fatalf("resident metadata ceiling ignored: %v / %v", extra, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if extra, err := r.TryAcquireResident(ctx, 1, 0); extra != nil || !errors.Is(err, context.Canceled) || errors.Is(err, rpc.ErrMemoryBudget) {
		t.Fatalf("caller cancellation lost to resource refusal: %v / %v", extra, err)
	}
	if err := first.Resize(ctx, 20*memoryTestUnit, 0); !errors.Is(err, context.Canceled) || r.CallMemoryUsage() != before {
		t.Fatalf("canceled resize changed ownership: %v", err)
	}
	var releases sync.WaitGroup
	for range 8 {
		releases.Go(first.Release)
	}
	releases.Wait()
	replacement := residentAcquire(t, r, 10*memoryTestUnit, 0)
	if err := first.Resize(t.Context(), 10*memoryTestUnit, 0); !errors.Is(err, rpc.ErrInvalidRequest) {
		t.Fatalf("released resident could resize: %v", err)
	}
	second.Release()
	replacement.Release()
	residentAssertIdle(t, r, residentTestBaseline)
}

func TestMemoryResidentNeverReclaimsLiveCallBytes(t *testing.T) {
	policy := residentMemoryPolicy()
	r := callMemoryRuntime(t, 1, &policy)
	call := residentCall(t, r, methods.MethodGetBlockByNumber)
	before := r.CallMemoryUsage()
	if owner, err := r.TryAcquireResident(t.Context(), 30*memoryTestUnit, 0); owner != nil || !errors.Is(err, rpc.ErrMemoryBudget) || r.CallMemoryUsage() != before {
		t.Fatalf("resident displaced a live 80-byte root: %v / %v", owner, err)
	}
	owner := residentAcquire(t, r, 10*memoryTestUnit, 0)
	before = r.CallMemoryUsage()
	if err := owner.Resize(t.Context(), 30*memoryTestUnit, 0); !errors.Is(err, rpc.ErrMemoryBudget) || r.CallMemoryUsage() != before {
		t.Fatalf("resident growth displaced a live root: %v", err)
	}
	call.Release()
	if err := owner.Resize(t.Context(), 30*memoryTestUnit, 0); err != nil {
		t.Fatalf("released call capacity did not become reusable: %v", err)
	}
	owner.Release()
	residentAssertIdle(t, r, residentTestBaseline)
}

func TestMemoryResidentKeepsFastReserveAndLiveOrdinaryCapacity(t *testing.T) {
	policy := residentMemoryPolicy()
	policy.FastMaxBytes, policy.FastBytes, policy.FastEntries, policy.FastWaiters = 20*memoryTestUnit, 20*memoryTestUnit, 4, 3
	r := callMemoryRuntime(t, 1, &policy)
	ordinary := residentCall(t, r, methods.MethodGetCode)
	before := r.CallMemoryUsage()
	if owner, err := r.TryAcquireResident(t.Context(), 40*memoryTestUnit, 0); owner != nil || !errors.Is(err, rpc.ErrMemoryBudget) || r.CallMemoryUsage() != before {
		t.Fatalf("resident preserved total bytes but erased the fast reserve: %v / %v", owner, err)
	}
	owner := residentAcquire(t, r, 30*memoryTestUnit, 50*memoryTestUnit)
	fast := residentCall(t, r, methods.MethodChainID)
	if u := r.CallMemoryUsage(); u.TotalReservedBytes != residentTestBaseline+100*memoryTestUnit || u.CallCapacityBytes != 70*memoryTestUnit || u.ReservedBytes != 70*memoryTestUnit {
		t.Fatalf("ordinary round and fast allowance cannot coexist: %+v", u)
	}
	ordinary.Release()
	fast.Release()
	before = r.CallMemoryUsage()
	if err := owner.Resize(t.Context(), 31*memoryTestUnit, 50*memoryTestUnit); !errors.Is(err, rpc.ErrMemoryBudget) || r.CallMemoryUsage() != before {
		t.Fatalf("future ordinary round consumed fast allowance: %v", err)
	}
	owner.Release()
	residentAssertIdle(t, r, residentTestBaseline)
}

type residentCallResult struct {
	call     *CallReservation
	decision rpc.Decision
	err      error
}

func residentCallAsync(ctx context.Context, r *Runtime, method string) <-chan residentCallResult {
	done := make(chan residentCallResult, 1)
	go func() {
		call, decision, err := r.BeginCall(ctx, CallEntryNativeRead, method)
		done <- residentCallResult{call: call, decision: decision, err: err}
	}()
	return done
}

func residentResult(t *testing.T, done <-chan residentCallResult) residentCallResult {
	t.Helper()
	select {
	case result := <-done:
		return result
	default:
		t.Fatal("eligible queue transition did not finish")
		return residentCallResult{}
	}
}

func TestMemoryResidentImpossibleQueueHeadExitsAndFollowerProgresses(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		policy := residentMemoryPolicy()
		r := callMemoryRuntime(t, 1, &policy)
		first, second := residentCall(t, r, methods.MethodChainID), residentCall(t, r, methods.MethodChainID)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		head := residentCallAsync(ctx, r, methods.MethodGetBlockByNumber)
		synctest.Wait()
		next := residentCallAsync(ctx, r, methods.MethodGetCode)
		synctest.Wait()
		if u := r.CallMemoryUsage(); u.Waiters != 2 || u.ReservedBytes != 40*memoryTestUnit {
			t.Fatalf("same-class FIFO was not established: %+v", u)
		}
		start := time.Now()
		owner := residentAcquire(t, r, 30*memoryTestUnit, 0)
		synctest.Wait()
		rejected := residentResult(t, head)
		if rejected.call != nil || !errors.Is(rejected.err, rpc.ErrMemoryBudget) || rejected.decision.Adjudication.Reason != rpc.ReasonResourceLimit || rejected.decision.Adjudication.Basis != 1 || rejected.decision.Prepared != nil || !time.Now().Equal(start) {
			t.Fatalf("newly impossible head waited for the queue timer: %+v", rejected)
		}
		if u := r.CallMemoryUsage(); u.Waiters != 1 || u.Entries != 3 || u.ReservedBytes != 40*memoryTestUnit || len(next) != 0 {
			t.Fatalf("head exit reclaimed unrelated owners: %+v", u)
		}
		first.Release()
		synctest.Wait()
		admitted := residentResult(t, next)
		if admitted.err != nil || admitted.call == nil {
			t.Fatalf("still-possible follower failed to progress: %+v", admitted)
		}
		if u := r.CallMemoryUsage(); u.TotalReservedBytes != residentTestBaseline+100*memoryTestUnit || u.ReservedBytes != 70*memoryTestUnit || u.Waiters != 0 {
			t.Fatalf("follower used the wrong remaining capacity: %+v", u)
		}
		admitted.call.Release()
		second.Release()
		owner.Release()
		residentAssertIdle(t, r, residentTestBaseline)
	})
}

func TestMemoryResidentRechecksEntryBeforeByteAdmission(t *testing.T) {
	policy := residentMemoryPolicy()
	r := callMemoryRuntime(t, 1, &policy)
	entry, _, err := r.BeginCallEntry(t.Context(), CallEntryNativeRead, methods.MethodGetBlockByNumber)
	if err != nil {
		t.Fatal(err)
	}
	defer entry.Release()
	owner := residentAcquire(t, r, 30*memoryTestUnit, 0)
	decision, err := entry.AwaitAdmission(t.Context())
	if !errors.Is(err, rpc.ErrMemoryBudget) || decision.Adjudication.Reason != rpc.ReasonResourceLimit {
		t.Fatalf("entry acquired before resident growth admitted impossible bytes: %+v / %v", decision, err)
	}
	if u := r.CallMemoryUsage(); u.Entries != 1 || u.ReservedBytes != 0 || u.Waiters != 0 || u.ResidentReservedBytes != 30*memoryTestUnit {
		t.Fatalf("failed byte admission changed lifecycle ownership: %+v", u)
	}
	entry.Release()
	owner.Release()
	residentAssertIdle(t, r, residentTestBaseline)
}

func TestMemoryResidentCloseRetainsActualOwnersAndStaticBudget(t *testing.T) {
	policy := residentMemoryPolicy()
	policy.CapacityBytes, policy.EvidenceBytes = residentTestBaseline+110*memoryTestUnit, 10*memoryTestUnit
	r := callMemoryRuntime(t, 1, &policy)
	owner := residentAcquire(t, r, 30*memoryTestUnit, 40*memoryTestUnit)
	call := residentCall(t, r, methods.MethodChainID)
	if ok, err := call.TryReserveEvidence(10 * memoryTestUnit); !ok || err != nil {
		t.Fatalf("evidence reservation: %v / %v", ok, err)
	}
	before := r.CallMemoryUsage()
	if before.CapacityBytes != residentTestBaseline+110*memoryTestUnit || before.BaselineBytes != residentTestBaseline || before.EvidenceCapacityBytes != 10*memoryTestUnit || before.TotalReservedBytes != residentTestBaseline+60*memoryTestUnit || before.CallCapacityBytes != 70*memoryTestUnit || before.EvidenceReservedBytes != 10*memoryTestUnit {
		t.Fatalf("static and dynamic amounts were double-counted: %+v", before)
	}
	r.Close()
	before.Closed = true
	if after := r.CallMemoryUsage(); after != before {
		t.Fatalf("Close refunded a still-live owner: before=%+v after=%+v", before, after)
	}
	if extra, err := r.TryAcquireResident(t.Context(), 1, 0); extra != nil || !errors.Is(err, pool.ErrClosed) {
		t.Fatalf("closed resident acquisition: %v / %v", extra, err)
	}
	if err := owner.Resize(t.Context(), 20*memoryTestUnit, 40*memoryTestUnit); !errors.Is(err, pool.ErrClosed) {
		t.Fatalf("closed resident resize: %v", err)
	}
	call.Release()
	if u := r.CallMemoryUsage(); u.ReservedBytes != 0 || u.EvidenceReservedBytes != 0 || u.ResidentReservedBytes != 30*memoryTestUnit || u.TotalReservedBytes != residentTestBaseline+40*memoryTestUnit {
		t.Fatalf("root release changed another owner's reservation: %+v", u)
	}
	owner.Release()
	residentAssertIdle(t, r, residentTestBaseline+10*memoryTestUnit)
}

func TestMemoryResidentEvidenceIsStaticOptionalAndRootOwned(t *testing.T) {
	policy := residentMemoryPolicy()
	policy.CapacityBytes, policy.EvidenceBytes = residentTestBaseline+120*memoryTestUnit, 20*memoryTestUnit
	r := callMemoryRuntime(t, 1, &policy)
	first, second := residentCall(t, r, methods.MethodGetCode), residentCall(t, r, methods.MethodGetCode)
	if u := r.CallMemoryUsage(); u.ReservedBytes != 100*memoryTestUnit || u.TotalReservedBytes != residentTestBaseline+120*memoryTestUnit || u.EvidenceReservedBytes != 0 {
		t.Fatalf("unused optional evidence was lent to required calls: %+v", u)
	}
	if ok, err := first.TryReserveEvidence(15 * memoryTestUnit); !ok || err != nil {
		t.Fatalf("first optional evidence: %v / %v", ok, err)
	}
	if ok, err := second.TryReserveEvidence(15 * memoryTestUnit); ok || err != nil {
		t.Fatalf("evidence exhaustion became business failure: %v / %v", ok, err)
	}
	for _, call := range []*CallReservation{first, second} {
		if ok, err := call.TryReserveEvidence(1); ok || !errors.Is(err, rpc.ErrInvalidRequest) {
			t.Fatalf("optional evidence was attempted twice: %v / %v", ok, err)
		}
	}
	if u := r.CallMemoryUsage(); u.ReservedBytes != 100*memoryTestUnit || u.TotalReservedBytes != residentTestBaseline+120*memoryTestUnit || u.EvidenceReservedBytes != 15*memoryTestUnit || u.Entries != 2 {
		t.Fatalf("optional admission changed required business ownership: %+v", u)
	}
	first.Release()
	third := residentCall(t, r, methods.MethodGetCode)
	if ok, err := third.TryReserveEvidence(20 * memoryTestUnit); !ok || err != nil {
		t.Fatalf("root exit did not return all optional evidence: %v / %v", ok, err)
	}
	second.Release()
	third.Release()
	residentAssertIdle(t, r, residentTestBaseline+20*memoryTestUnit)
}

func TestMemoryResidentEvidenceRejectsInvalidOwnerStages(t *testing.T) {
	policy := residentMemoryPolicy()
	policy.EvidenceBytes, policy.CapacityBytes = 20*memoryTestUnit, residentTestBaseline+120*memoryTestUnit
	r := callMemoryRuntime(t, 1, &policy)
	entry, _, err := r.BeginCallEntry(t.Context(), CallEntryNativeRead, methods.MethodChainID)
	if err != nil {
		t.Fatal(err)
	}
	defer entry.Release()
	for _, call := range []*CallReservation{nil, {}, entry} {
		if ok, err := call.TryReserveEvidence(1); ok || !errors.Is(err, rpc.ErrInvalidRequest) {
			t.Fatalf("non-admitted owner reserved optional evidence: %v / %v", ok, err)
		}
	}
	if _, err := entry.AwaitAdmission(t.Context()); err != nil {
		t.Fatal(err)
	}
	if ok, err := entry.TryReserveEvidence(0); ok || !errors.Is(err, rpc.ErrInvalidRequest) {
		t.Fatalf("zero evidence was a valid attempt: %v / %v", ok, err)
	}
	entry.Release()
	if ok, err := entry.TryReserveEvidence(1); ok || !errors.Is(err, rpc.ErrInvalidRequest) {
		t.Fatalf("released root acquired evidence: %v / %v", ok, err)
	}
	policy.EvidenceBytes = 0
	disabled := callMemoryRuntime(t, 1, &policy)
	call := residentCall(t, disabled, methods.MethodChainID)
	if ok, err := call.TryReserveEvidence(1); ok || err != nil {
		t.Fatalf("disabled optional evidence became business failure: %v / %v", ok, err)
	}
	if ok, err := call.TryReserveEvidence(1); ok || !errors.Is(err, rpc.ErrInvalidRequest) {
		t.Fatalf("disabled evidence could be retried: %v / %v", ok, err)
	}
	call.Release()
	residentAssertIdle(t, r, residentTestBaseline+20*memoryTestUnit)
	residentAssertIdle(t, disabled, residentTestBaseline)
}

func TestMemoryResidentConcurrentOwnersAndEvidenceShareOneLimit(t *testing.T) {
	policy := residentMemoryPolicy()
	policy.CapacityBytes, policy.EvidenceBytes = residentTestBaseline+110*memoryTestUnit, 10*memoryTestUnit
	r := callMemoryRuntime(t, 1, &policy)
	type acquisition struct {
		owner *ResidentReservation
		err   error
	}
	start := make(chan struct{})
	results := make(chan acquisition, 2)
	for range 2 {
		go func() {
			<-start
			owner, err := r.TryAcquireResident(t.Context(), 40*memoryTestUnit, 50*memoryTestUnit)
			results <- acquisition{owner: owner, err: err}
		}()
	}
	close(start)
	var winner *ResidentReservation
	for range 2 {
		result := <-results
		if result.err == nil && result.owner != nil && winner == nil {
			winner = result.owner
			defer winner.Release()
		} else if result.owner != nil || !errors.Is(result.err, rpc.ErrMemoryBudget) {
			t.Fatalf("concurrent owners bypassed global progress capacity: %+v", result)
		}
	}
	if winner == nil || r.CallMemoryUsage().ResidentReservedBytes != 40*memoryTestUnit {
		t.Fatal("concurrent resident admission produced no unique owner")
	}
	first, second := residentCall(t, r, methods.MethodChainID), residentCall(t, r, methods.MethodChainID)
	type evidenceResult struct {
		reserved bool
		err      error
	}
	evidenceStart := make(chan struct{})
	evidenceResults := make(chan evidenceResult, 2)
	for _, call := range []*CallReservation{first, second} {
		go func() {
			<-evidenceStart
			reserved, err := call.TryReserveEvidence(10 * memoryTestUnit)
			evidenceResults <- evidenceResult{reserved: reserved, err: err}
		}()
	}
	close(evidenceStart)
	reserved := 0
	for range 2 {
		result := <-evidenceResults
		if result.err != nil {
			t.Fatalf("optional contention caused business failure: %v", result.err)
		}
		if result.reserved {
			reserved++
		}
	}
	if u := r.CallMemoryUsage(); reserved != 1 || u.EvidenceReservedBytes != 10*memoryTestUnit || u.ReservedBytes != 40*memoryTestUnit || u.ResidentReservedBytes != 40*memoryTestUnit || u.TotalReservedBytes != residentTestBaseline+90*memoryTestUnit {
		t.Fatalf("concurrent evidence bypassed its static cap: successes=%d usage=%+v", reserved, u)
	}
	first.Release()
	second.Release()
	winner.Release()
	residentAssertIdle(t, r, residentTestBaseline+10*memoryTestUnit)
}

func TestMemoryResidentUint64AmountsNeverWrap(t *testing.T) {
	policy := residentMemoryPolicy()
	policy.CapacityBytes = math.MaxUint64
	policy.EvidenceBytes = 10 * memoryTestUnit
	r := callMemoryRuntime(t, 1, &policy)
	owner := residentAcquire(t, r, math.MaxUint64-residentTestBaseline-30*memoryTestUnit, 0)
	call := residentCall(t, r, methods.MethodChainID)
	if u := r.CallMemoryUsage(); u.TotalReservedBytes != math.MaxUint64 || u.CallCapacityBytes != 20*memoryTestUnit {
		t.Fatalf("total accounting wrapped near MaxUint64: %+v", u)
	}
	before := r.CallMemoryUsage()
	if extra, err := r.TryAcquireResident(t.Context(), math.MaxUint64, math.MaxUint64); extra != nil || !errors.Is(err, rpc.ErrMemoryBudget) || r.CallMemoryUsage() != before {
		t.Fatalf("overflowing resident admission changed the ledger: %v / %v", extra, err)
	}
	if err := owner.Resize(t.Context(), math.MaxUint64, 0); !errors.Is(err, rpc.ErrMemoryBudget) || r.CallMemoryUsage() != before {
		t.Fatalf("overflowing resize changed the ledger: %v", err)
	}
	if ok, err := call.TryReserveEvidence(math.MaxUint64); ok || err != nil {
		t.Fatalf("overflowing optional evidence became required work: %v / %v", ok, err)
	}
	call.Release()
	owner.Release()
	residentAssertIdle(t, r, residentTestBaseline+10*memoryTestUnit)
	for _, amounts := range [][2]uint64{{math.MaxUint64, 1}, {math.MaxUint64 - 1, 1}} {
		invalid := policy
		invalid.BaselineBytes, invalid.EvidenceBytes = amounts[0], amounts[1]
		constructed, err := Compose(callMemoryComposition(1, &invalid))
		if constructed != nil {
			constructed.Close()
		}
		if constructed != nil || !errors.Is(err, rpc.ErrInvalidRequest) {
			t.Fatalf("static overflow or no progress capacity passed construction: %v / %v", constructed, err)
		}
	}
}
