package runtime

import (
	"context"
	"errors"
	"math"
	"testing"
	"testing/synctest"
	"time"

	"github.com/codermaybe/ethguard/internal/rpccall/methods"
	"github.com/codermaybe/ethguard/rpc"
)

func memoryFairnessLimits() memoryBudgetLimits {
	return memoryBudgetLimits{
		callBytes: 100, callEntries: 12, callWaiters: 4, callWaitTimeout: time.Second,
		fastMaxBytes: 20, fastBytes: 20, fastEntries: 6, fastWaiters: 2,
	}
}

func memoryFairnessResult(t *testing.T, done <-chan memoryAcquisition) *memoryLease {
	t.Helper()
	select {
	case result := <-done:
		if result.err != nil || result.lease == nil {
			t.Fatalf("waiting call was not admitted: %+v", result)
		}
		return result.lease
	default:
		t.Fatal("eligible waiting call did not progress")
		return nil
	}
}

func TestMemoryFairnessNormalWaitStopsNewSharedBorrowing(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		budget := memoryTestBudget(t, memoryFairnessLimits())
		var borrowed []*memoryLease
		for range 4 {
			lease := memoryTestCall(t, budget, 20)
			defer lease.Release()
			borrowed = append(borrowed, lease)
		}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		normalDone := memoryAcquireAsync(ctx, budget, 80)
		synctest.Wait()
		smallDone := memoryAcquireAsync(ctx, budget, 20)
		synctest.Wait()
		if got := budget.snapshot(); got.waiters != 2 || got.used != 80 {
			t.Fatalf("new small call borrowed shared capacity ahead of the normal waiter: %+v", got)
		}
		for _, lease := range borrowed[:3] {
			lease.Release()
		}
		synctest.Wait()
		normal := memoryFairnessResult(t, normalDone)
		defer normal.Release()
		if got := budget.snapshot(); got.used != 100 || got.waiters != 1 || len(smallDone) != 0 {
			t.Fatalf("normal call did not progress as old shared borrowing drained: %+v", got)
		}
		borrowed[3].Release()
		synctest.Wait()
		small := memoryFairnessResult(t, smallDone)
		defer small.Release()
		// A second ordinary waiter must survive continuous use of the fast
		// allowance. No admission retry is used for this waiting call.
		nextNormalDone := memoryAcquireAsync(ctx, budget, 80)
		synctest.Wait()
		for range 5 {
			small.Release()
			small = memoryTestCall(t, budget, 20)
		}
		defer small.Release()
		normal.Release()
		synctest.Wait()
		nextNormal := memoryFairnessResult(t, nextNormalDone)
		defer nextNormal.Release()
		if got := budget.snapshot(); got.used != 100 || got.waiters != 0 {
			t.Fatalf("continuous fast work blocked ordinary progress: %+v", got)
		}
		small.Release()
		nextNormal.Release()
		memoryAssertIdle(t, budget)
	})
}

func TestMemoryFairnessEachClassKeepsItsEntryAllowance(t *testing.T) {
	limits := memoryFairnessLimits()
	limits.callEntries, limits.fastEntries = 4, 2
	budget := memoryTestBudget(t, limits)
	var entries []*memoryLease
	for _, amount := range []uint64{20, 20, 40, 40} {
		entry, err := budget.AcquireEntry(t.Context(), amount)
		if err != nil {
			t.Fatalf("other class consumed this entry allowance: amount=%d err=%v", amount, err)
		}
		defer entry.Release()
		entries = append(entries, entry)
		if len(entries) == 2 {
			if extra, err := budget.AcquireEntry(t.Context(), 20); extra != nil || !errors.Is(err, errMemoryEntryFull) {
				t.Fatalf("small calls borrowed ordinary entry slots: %v / %v", extra, err)
			}
		}
	}
	if extra, err := budget.AcquireEntry(t.Context(), 40); extra != nil || !errors.Is(err, errMemoryEntryFull) {
		t.Fatalf("ordinary entry ceiling was exceeded: %v / %v", extra, err)
	}
	if got := budget.snapshot(); got.entries != 4 || got.used != 0 || got.waiters != 0 {
		t.Fatalf("metadata admission changed byte ownership: %+v", got)
	}
	for _, entry := range entries {
		entry.Release()
	}
	// Reverse the order to prove that ordinary metadata cannot take the
	// small class's reserved entries either.
	for _, amount := range []uint64{40, 40, 20, 20} {
		entry, err := budget.AcquireEntry(t.Context(), amount)
		if err != nil {
			t.Fatalf("reverse admission lost class allowance: %v", err)
		}
		defer entry.Release()
		entries = append(entries, entry)
	}
	for _, entry := range entries {
		entry.Release()
	}
	memoryAssertIdle(t, budget)
}

func TestMemoryFairnessQueueBoundsAreIndependent(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		budget := memoryTestBudget(t, memoryFairnessLimits())
		normal := memoryTestCall(t, budget, 80)
		defer normal.Release()
		small := memoryTestCall(t, budget, 20)
		defer small.Release()
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		var waiting []<-chan memoryAcquisition
		for _, amount := range []uint64{80, 80, 20, 20} {
			waiting = append(waiting, memoryAcquireAsync(ctx, budget, amount))
			synctest.Wait()
			if len(waiting) == 2 || len(waiting) == 4 {
				start := time.Now()
				if extra, err := budget.AcquireCall(ctx, amount); extra != nil || !errors.Is(err, errMemoryWaitQueueFull) || !time.Now().Equal(start) {
					t.Fatalf("class queue overflow was not immediate: amount=%d lease=%v err=%v", amount, extra, err)
				}
			}
		}
		if got := budget.snapshot(); got.waiters != 4 || got.entries != 6 || got.used != 100 {
			t.Fatalf("one full queue consumed the other queue's allowance: %+v", got)
		}
		cancel()
		synctest.Wait()
		for _, done := range waiting {
			result := <-done
			if result.lease != nil || !errors.Is(result.err, context.Canceled) || errors.Is(result.err, rpc.ErrMemoryBudget) {
				t.Fatalf("canceled queue ownership: %+v", result)
			}
		}
		if got := budget.snapshot(); got.waiters != 0 || got.entries != 2 || got.used != 100 {
			t.Fatalf("queue cancellation changed live work: %+v", got)
		}
		normal.Release()
		small.Release()
		memoryAssertIdle(t, budget)
	})
}

func TestMemoryFairnessFIFOAndCanceledHeadWithinEachClass(t *testing.T) {
	for _, fast := range []bool{false, true} {
		name := "normal"
		if fast {
			name = "small"
		}
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				budget := memoryTestBudget(t, memoryFairnessLimits())
				heldAmount, headAmount, nextAmount := uint64(40), uint64(80), uint64(40)
				if fast {
					normal := memoryTestCall(t, budget, 80)
					defer normal.Release()
					heldAmount, headAmount, nextAmount = 10, 20, 10
				}
				held := memoryTestCall(t, budget, heldAmount)
				defer held.Release()
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				head := memoryAcquireAsync(ctx, budget, headAmount)
				synctest.Wait()
				nextCtx, stopNext := context.WithCancel(t.Context())
				defer stopNext()
				next := memoryAcquireAsync(nextCtx, budget, nextAmount)
				synctest.Wait()
				if got := budget.snapshot(); got.waiters != 2 || len(next) != 0 {
					t.Fatalf("smaller same-class follower bypassed its head: %+v", got)
				}
				cancel()
				synctest.Wait()
				if result := <-head; result.lease != nil || !errors.Is(result.err, context.Canceled) {
					t.Fatalf("head cancellation: %+v", result)
				}
				admitted := memoryFairnessResult(t, next)
				admitted.Release()
				held.Release()
			})
		})
	}
}

func TestMemoryFairnessQueueDeadlineAndCloseKeepOwners(t *testing.T) {
	for _, reason := range []string{"caller deadline", "queue deadline", "close"} {
		t.Run(reason, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				limits := memoryFairnessLimits()
				limits.callWaitTimeout = 10 * time.Millisecond
				budget := memoryTestBudget(t, limits)
				normal := memoryTestCall(t, budget, 80)
				defer normal.Release()
				small := memoryTestCall(t, budget, 20)
				defer small.Release()
				ctx := t.Context()
				if reason == "caller deadline" {
					var cancel context.CancelFunc
					ctx, cancel = context.WithTimeout(ctx, limits.callWaitTimeout)
					defer cancel()
				}
				first := memoryAcquireAsync(ctx, budget, 80)
				second := memoryAcquireAsync(ctx, budget, 20)
				synctest.Wait()
				if reason == "close" {
					budget.Close()
				} else {
					time.Sleep(limits.callWaitTimeout)
				}
				synctest.Wait()
				for _, done := range []<-chan memoryAcquisition{first, second} {
					result := <-done
					want := errMemoryWaitTimeout
					if reason == "caller deadline" {
						want = context.DeadlineExceeded
					} else if reason == "close" {
						want = errMemoryBudgetClosed
					}
					if result.lease != nil || !errors.Is(result.err, want) || reason == "caller deadline" && errors.Is(result.err, rpc.ErrMemoryBudget) {
						t.Fatalf("queue exit category: reason=%s result=%+v", reason, result)
					}
				}
				if got := budget.snapshot(); got.used != 100 || got.entries != 2 || got.waiters != 0 {
					t.Fatalf("waiter exit refunded live owners: %+v", got)
				}
				normal.Release()
				small.Release()
				memoryAssertIdle(t, budget)
			})
		})
	}
}

func TestMemoryFairnessClassificationUsesCompleteFleetAmount(t *testing.T) {
	for _, members := range []int{1, 2} {
		policy := callMemoryTestPolicy(members)
		policy.CapacityBytes, policy.MaxCalls, policy.MaxWaiters = 2000*memoryTestUnit, 3, 0
		policy.FastMaxBytes, policy.FastBytes = 450*memoryTestUnit, 450*memoryTestUnit
		policy.FastEntries = 1
		r := callMemoryRuntime(t, members, &policy)
		first, _, err := r.BeginCall(t.Context(), CallEntryNativeRead, methods.MethodChainID)
		if err != nil {
			t.Fatal(err)
		}
		second, _, err := r.BeginCall(t.Context(), CallEntryNativeRead, methods.MethodChainID)
		if members == 1 {
			if second != nil || !errors.Is(err, rpc.ErrMemoryBudget) {
				t.Fatalf("300-byte call borrowed ordinary metadata: %v / %v", second, err)
			}
		} else {
			if err != nil || second == nil {
				t.Fatalf("same method's 500-byte call stayed in the small class: %v", err)
			}
			if got := r.CallMemoryUsage(); got.Entries != 2 || got.ReservedBytes != 1000*memoryTestUnit {
				t.Fatalf("fleet amount was not included in classification: %+v", got)
			}
			second.Release()
		}
		first.Release()
	}
}

func TestMemoryFairnessImpossibleNormalRejectsBeforeEntry(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		policy := workloadMemoryPolicy()
		policy.CapacityBytes, policy.MaxCalls, policy.MaxWaiters = 100*memoryTestUnit, 4, 2
		policy.WaitTimeout = time.Second
		policy.FastMaxBytes, policy.FastBytes, policy.FastEntries, policy.FastWaiters = 20*memoryTestUnit, 20*memoryTestUnit, 2, 1
		policy.Small = memoryTestWorkset(policy.Small.Limits, 10*memoryTestUnit, 10*memoryTestUnit)
		policy.Dynamic = memoryTestWorkset(policy.Dynamic.Limits, 40*memoryTestUnit, 40*memoryTestUnit)
		policy.Heavy = memoryTestWorkset(policy.Heavy.Limits, 45*memoryTestUnit, 45*memoryTestUnit)
		r := callMemoryRuntime(t, 1, &policy)
		start := time.Now()
		entry, decision, err := r.BeginCallEntry(t.Context(), CallEntryNativeRead, methods.MethodGetBlockByNumber)
		if entry != nil || !errors.Is(err, rpc.ErrMemoryBudget) || decision.Adjudication.Reason != rpc.ReasonResourceLimit || decision.Adjudication.Basis != 1 || decision.Prepared != nil || !time.Now().Equal(start) {
			t.Fatalf("90-byte ordinary call waited for impossible shared capacity: %+v / %v", decision, err)
		}
		if got := r.CallMemoryUsage(); got.Entries != 0 || got.Waiters != 0 || got.ReservedBytes != 0 {
			t.Fatalf("impossible ordinary call retained admission state: %+v", got)
		}
	})
}

func TestMemoryFairnessUint64CapacityAccounting(t *testing.T) {
	limits := memoryFairnessLimits()
	limits.callBytes, limits.fastBytes, limits.fastMaxBytes = math.MaxUint64, 1, 1
	budget := memoryTestBudget(t, limits)
	normal := memoryTestCall(t, budget, math.MaxUint64-1)
	defer normal.Release()
	small := memoryTestCall(t, budget, 1)
	defer small.Release()
	if got := budget.snapshot(); got.used != math.MaxUint64 || got.entries != 2 {
		t.Fatalf("class accounting overflowed: %+v", got)
	}
	normal.Release()
	small.Release()
	memoryAssertIdle(t, budget)
}
