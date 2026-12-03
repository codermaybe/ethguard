package runtime

import (
	"context"
	"errors"
	"math"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/codermaybe/ethguard/rpc"
)

func memoryTestLimits() memoryBudgetLimits {
	return memoryBudgetLimits{
		callBytes: 4, callEntries: 4,
		callWaiters: 2, callWaitTimeout: time.Second,
	}
}

func memoryTestBudget(t *testing.T, limits memoryBudgetLimits) *memoryBudget {
	t.Helper()
	budget, err := newMemoryBudget(limits)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(budget.Close)
	return budget
}

func memoryTestCall(t *testing.T, budget *memoryBudget, bytes uint64) *memoryLease {
	t.Helper()
	lease, err := budget.AcquireCall(t.Context(), bytes)
	if err != nil {
		t.Fatal(err)
	}
	return lease
}

type memoryAcquisition struct {
	lease *memoryLease
	err   error
}

func memoryAcquireAsync(ctx context.Context, budget *memoryBudget, bytes uint64) <-chan memoryAcquisition {
	done := make(chan memoryAcquisition, 1)
	go func() {
		lease, err := budget.AcquireCall(ctx, bytes)
		done <- memoryAcquisition{lease: lease, err: err}
	}()
	return done
}

func memoryAssertIdle(t *testing.T, budget *memoryBudget) {
	t.Helper()
	if s := budget.snapshot(); s.used != 0 || s.entries != 0 || s.waiters != 0 {
		t.Fatalf("ledger still holds reservations or entries: %+v", s)
	}
}

func TestMemoryBudgetWholeCallsProgressWithoutUpgrade(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		budget := memoryTestBudget(t, memoryTestLimits())
		first := memoryTestCall(t, budget, 4)
		done := memoryAcquireAsync(t.Context(), budget, 4)
		synctest.Wait()
		if s := budget.snapshot(); s.used != 4 || s.entries != 2 || s.waiters != 1 || s.peak != 4 {
			t.Fatalf("queued call held bytes before whole-call admission: %+v", s)
		}
		first.Release()
		synctest.Wait()
		second := <-done
		if second.err != nil || second.lease == nil {
			t.Fatalf("second whole call did not progress: %+v", second)
		}
		if s := budget.snapshot(); s.used != 4 || s.entries != 1 || s.waiters != 0 || s.peak != 4 || s.peakEntries != 2 || s.peakWaiters != 1 {
			t.Fatalf("whole reservation handoff = %+v", s)
		}
		second.lease.Release()
		memoryAssertIdle(t, budget)
	})
}

func TestMemoryBudgetImpossibleCallRejectsWithoutWaiting(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		budget := memoryTestBudget(t, memoryTestLimits())
		held := memoryTestCall(t, budget, 4)
		before, start := budget.snapshot(), time.Now()
		for _, amount := range []uint64{0, 5, math.MaxUint64} {
			if lease, err := budget.AcquireCall(t.Context(), amount); lease != nil || !errors.Is(err, rpc.ErrMemoryBudget) {
				t.Fatalf("impossible reservation %d = %p, %v", amount, lease, err)
			}
		}
		if got := budget.snapshot(); got != before || !time.Now().Equal(start) {
			t.Fatalf("impossible call waited or changed accounting: before=%+v after=%+v", before, got)
		}
		held.Release()
		memoryAssertIdle(t, budget)
	})
}

func TestMemoryBudgetEntryLimitCoversAdmittedAndWaitingCalls(t *testing.T) {
	t.Run("admitted-with-spare-bytes", func(t *testing.T) {
		limits := memoryTestLimits()
		limits.callEntries = 1
		budget := memoryTestBudget(t, limits)
		held := memoryTestCall(t, budget, 1)
		before := budget.snapshot()
		if lease, err := budget.AcquireCall(t.Context(), 1); lease != nil || !errors.Is(err, errMemoryEntryFull) || !errors.Is(err, rpc.ErrMemoryBudget) || budget.snapshot() != before {
			t.Fatalf("spare bytes bypassed entry bound: %p, %v, %+v", lease, err, budget.snapshot())
		}
		held.Release()
		memoryAssertIdle(t, budget)
	})
	t.Run("waiting-with-spare-queue", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			limits := memoryTestLimits()
			limits.callEntries = 2
			budget := memoryTestBudget(t, limits)
			held := memoryTestCall(t, budget, 4)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			done := memoryAcquireAsync(ctx, budget, 4)
			synctest.Wait()
			before, start := budget.snapshot(), time.Now()
			if lease, err := budget.AcquireCall(t.Context(), 1); lease != nil || !errors.Is(err, errMemoryEntryFull) || budget.snapshot() != before || !time.Now().Equal(start) {
				t.Fatalf("queue bypassed total entry bound: %p, %v, %+v", lease, err, budget.snapshot())
			}
			cancel()
			synctest.Wait()
			if result := <-done; result.lease != nil || !errors.Is(result.err, context.Canceled) {
				t.Fatalf("queued cancellation = %+v", result)
			}
			if s := budget.snapshot(); s.entries != 1 || s.used != 4 || s.waiters != 0 {
				t.Fatalf("failed admission retained an entry: %+v", s)
			}
			held.Release()
			memoryAssertIdle(t, budget)
		})
	})
}

func TestMemoryBudgetQueueIsBoundedAndReusesCanceledEntry(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		limits := memoryTestLimits()
		limits.callWaiters = 1
		budget := memoryTestBudget(t, limits)
		held := memoryTestCall(t, budget, 4)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		done := memoryAcquireAsync(ctx, budget, 4)
		synctest.Wait()
		before := budget.snapshot()
		if lease, err := budget.AcquireCall(t.Context(), 4); lease != nil || !errors.Is(err, errMemoryWaitQueueFull) || !errors.Is(err, rpc.ErrMemoryBudget) || budget.snapshot() != before {
			t.Fatalf("full queue admitted another caller: %p, %v, %+v", lease, err, budget.snapshot())
		}
		cancel()
		synctest.Wait()
		if result := <-done; result.lease != nil || !errors.Is(result.err, context.Canceled) || errors.Is(result.err, rpc.ErrMemoryBudget) {
			t.Fatalf("cancel = %+v", result)
		}
		if s := budget.snapshot(); s.waiters != 0 || s.entries != 1 || s.used != 4 {
			t.Fatalf("waiting cancellation changed admitted storage: %+v", s)
		}
		done = memoryAcquireAsync(t.Context(), budget, 4)
		synctest.Wait()
		if budget.snapshot().waiters != 1 {
			t.Fatal("canceled queue entry was not reusable")
		}
		held.Release()
		synctest.Wait()
		next := <-done
		if next.err != nil || next.lease == nil {
			t.Fatalf("replacement admission = %+v", next)
		}
		next.lease.Release()
		memoryAssertIdle(t, budget)
	})
}

func TestMemoryBudgetQueueFIFOAndHeadCancellation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		budget := memoryTestBudget(t, memoryTestLimits())
		firstHeld := memoryTestCall(t, budget, 2)
		secondHeld := memoryTestCall(t, budget, 2)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		firstDone := memoryAcquireAsync(ctx, budget, 4)
		synctest.Wait()
		secondDone := memoryAcquireAsync(t.Context(), budget, 2)
		synctest.Wait()
		firstHeld.Release()
		synctest.Wait()
		if s := budget.snapshot(); s.waiters != 2 || s.used != 2 || s.entries != 3 {
			t.Fatalf("smaller follower bypassed queue head: %+v", s)
		}
		cancel()
		synctest.Wait()
		if result := <-firstDone; result.lease != nil || !errors.Is(result.err, context.Canceled) {
			t.Fatalf("head cancel = %+v", result)
		}
		second := <-secondDone
		if second.err != nil || second.lease == nil {
			t.Fatalf("follower admission = %+v", second)
		}
		if s := budget.snapshot(); s.waiters != 0 || s.used != 4 || s.entries != 2 {
			t.Fatalf("head removal did not wake follower: %+v", s)
		}
		secondHeld.Release()
		second.lease.Release()
		memoryAssertIdle(t, budget)
	})
}

func TestMemoryBudgetCallerDeadlineAndInternalWaitTimeoutDiffer(t *testing.T) {
	for _, test := range []struct {
		name           string
		callerDeadline time.Duration
		callerWins     bool
	}{
		{"queue-timeout", 20 * time.Millisecond, false},
		{"caller-deadline", 5 * time.Millisecond, true},
		{"same-deadline-caller-priority", 10 * time.Millisecond, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				limits := memoryTestLimits()
				limits.callWaitTimeout = 10 * time.Millisecond
				budget := memoryTestBudget(t, limits)
				held := memoryTestCall(t, budget, 4)
				ctx, cancel := context.WithTimeout(t.Context(), test.callerDeadline)
				defer cancel()
				lease, err := budget.AcquireCall(ctx, 4)
				if lease != nil {
					t.Fatal("timed out call acquired a reservation")
				}
				if test.callerWins {
					if !errors.Is(err, context.DeadlineExceeded) || errors.Is(err, rpc.ErrMemoryBudget) {
						t.Fatalf("caller deadline = %v", err)
					}
				} else {
					if !errors.Is(err, errMemoryWaitTimeout) || !errors.Is(err, rpc.ErrMemoryBudget) || errors.Is(err, context.DeadlineExceeded) {
						t.Fatalf("internal wait timeout = %v", err)
					}
					// A committed queue timeout remains a resource cause when
					// the caller's later deadline becomes visible.
					time.Sleep(10 * time.Millisecond)
					if !errors.Is(err, errMemoryWaitTimeout) {
						t.Fatalf("timeout cause changed: %v", err)
					}
				}
				if s := budget.snapshot(); s.waiters != 0 || s.entries != 1 || s.used != 4 {
					t.Fatalf("timeout changed admitted storage: %+v", s)
				}
				held.Release()
				memoryAssertIdle(t, budget)
			})
		})
	}
}

func TestMemoryBudgetExpiredWaitDoesNotTakeReadyCapacity(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		limits := memoryTestLimits()
		limits.callWaitTimeout = 10 * time.Millisecond
		budget := memoryTestBudget(t, limits)
		held := memoryTestCall(t, budget, 4)
		go func() { time.Sleep(limits.callWaitTimeout); held.Release() }()
		lease, err := budget.AcquireCall(t.Context(), 4)
		synctest.Wait()
		if lease != nil || !errors.Is(err, errMemoryWaitTimeout) {
			t.Fatalf("ready capacity bypassed queue deadline: %p, %v", lease, err)
		}
		memoryAssertIdle(t, budget)
	})
}

func TestMemoryBudgetCancellationWinsReadyCapacityAndClosure(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		budget := memoryTestBudget(t, memoryTestLimits())
		held := memoryTestCall(t, budget, 4)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		done := memoryAcquireAsync(ctx, budget, 4)
		synctest.Wait()
		cancel()
		held.Release()
		budget.Close()
		synctest.Wait()
		if result := <-done; result.lease != nil || !errors.Is(result.err, context.Canceled) || errors.Is(result.err, rpc.ErrMemoryBudget) {
			t.Fatalf("caller did not take precedence: %+v", result)
		}
		before := budget.snapshot()
		if lease, err := budget.AcquireCall(ctx, math.MaxUint64); lease != nil || !errors.Is(err, context.Canceled) || budget.snapshot() != before {
			t.Fatalf("closed or oversize admission bypassed cancellation: %p, %v", lease, err)
		}
		memoryAssertIdle(t, budget)
	})
}

func TestMemoryBudgetCancellationGrantRaceDoesNotLeak(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		budget := memoryTestBudget(t, memoryTestLimits())
		for range 64 {
			held := memoryTestCall(t, budget, 4)
			ctx, cancel := context.WithCancel(t.Context())
			done := memoryAcquireAsync(ctx, budget, 4)
			synctest.Wait()
			start := make(chan struct{})
			var workers sync.WaitGroup
			workers.Add(2)
			go func() { defer workers.Done(); <-start; cancel() }()
			go func() { defer workers.Done(); <-start; held.Release() }()
			close(start)
			workers.Wait()
			synctest.Wait()
			result := <-done
			s := budget.snapshot()
			if result.err == nil {
				if result.lease == nil || s.used != 4 || s.entries != 1 || s.waiters != 0 {
					t.Fatalf("cancellation refunded granted call: result=%+v ledger=%+v", result, s)
				}
				result.lease.Release()
				result.lease.Release()
			} else if result.lease != nil || !errors.Is(result.err, context.Canceled) {
				t.Fatalf("grant/cancel race = %+v", result)
			}
			memoryAssertIdle(t, budget)
		}
	})
}

func TestMemoryBudgetCloseDoesNotReleaseLiveCall(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		budget := memoryTestBudget(t, memoryTestLimits())
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		held, err := budget.AcquireCall(ctx, 4)
		if err != nil {
			t.Fatal(err)
		}
		waiting := memoryAcquireAsync(t.Context(), budget, 4)
		synctest.Wait()
		before := budget.snapshot()
		// Result formation and cancellation occur while the owner still
		// retains charged objects. Only its actual cleanup may release them.
		ready, canceled := make(chan struct{}), make(chan struct{})
		allowCleanup, cleaned := make(chan struct{}), make(chan struct{})
		go func() {
			close(ready)
			<-ctx.Done()
			close(canceled)
			<-allowCleanup
			held.Release()
			close(cleaned)
		}()
		<-ready
		if budget.snapshot() != before {
			t.Fatal("result formation returned capacity before cleanup")
		}
		cancel()
		<-canceled
		if budget.snapshot() != before {
			t.Fatal("cancellation returned capacity before cleanup")
		}
		budget.Close()
		budget.Close()
		synctest.Wait()
		if result := <-waiting; result.lease != nil || !errors.Is(result.err, errMemoryBudgetClosed) {
			t.Fatalf("close did not wake admission wait: %+v", result)
		}
		after := budget.snapshot()
		if !after.closed || after.waiters != 0 || after.used != 4 || after.entries != 1 || after.peak != before.peak {
			t.Fatalf("close reclaimed live reservation: before=%+v after=%+v", before, after)
		}
		if lease, err := budget.AcquireCall(t.Context(), 1); lease != nil || !errors.Is(err, errMemoryBudgetClosed) {
			t.Fatalf("closed admission = %p, %v", lease, err)
		}
		close(allowCleanup)
		<-cleaned
		memoryAssertIdle(t, budget)
	})
}

func TestMemoryBudgetRejectsZeroOrInvalidPolicy(t *testing.T) {
	for _, limits := range []memoryBudgetLimits{
		{},
		{callEntries: 1},
		{callBytes: 1},
		{callBytes: 1, callEntries: -1},
		{callBytes: 1, callEntries: 1, callWaiters: -1},
		{callBytes: 1, callEntries: 1, callWaiters: 1},
		{callBytes: 1, callEntries: 1, callWaitTimeout: -time.Nanosecond},
	} {
		if budget, err := newMemoryBudget(limits); budget != nil || err == nil {
			t.Fatalf("invalid policy = %+v: %p, %v", limits, budget, err)
		}
	}
}

func TestMemoryBudgetDisabledQueueFailsImmediately(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		limits := memoryTestLimits()
		limits.callWaiters, limits.callWaitTimeout = 0, 0
		budget := memoryTestBudget(t, limits)
		held := memoryTestCall(t, budget, 4)
		before, start := budget.snapshot(), time.Now()
		if lease, err := budget.AcquireCall(t.Context(), 1); lease != nil || !errors.Is(err, errMemoryWaitQueueFull) || budget.snapshot() != before || !time.Now().Equal(start) {
			t.Fatalf("disabled queue waited or changed ledger: %p, %v, %+v", lease, err, budget.snapshot())
		}
		held.Release()
		memoryAssertIdle(t, budget)
	})
}

func TestMemoryBudgetUint64CapacityDoesNotOverflow(t *testing.T) {
	// These are accounting limits, not allocations of payload bytes or entries.
	budget := memoryTestBudget(t, memoryBudgetLimits{
		callBytes: math.MaxUint64, callEntries: int(^uint(0) >> 1),
	})
	first := memoryTestCall(t, budget, math.MaxUint64-1)
	second := memoryTestCall(t, budget, 1)
	before := budget.snapshot()
	if before.used != math.MaxUint64 || before.peak != math.MaxUint64 || before.entries != 2 {
		t.Fatalf("edge admission overflowed: %+v", before)
	}
	if lease, err := budget.AcquireCall(t.Context(), 1); lease != nil || !errors.Is(err, rpc.ErrMemoryBudget) || budget.snapshot() != before {
		t.Fatalf("saturated capacity overflowed: %p, %v, %+v", lease, err, budget.snapshot())
	}
	first.Release()
	first.Release()
	second.Release()
	memoryAssertIdle(t, budget)
	whole := memoryTestCall(t, budget, math.MaxUint64)
	whole.Release()
	memoryAssertIdle(t, budget)
}

func TestMemoryBudgetConcurrentCallsStayWithinLimits(t *testing.T) {
	limits := memoryTestLimits()
	limits.callBytes, limits.callEntries = 8, 4
	limits.callWaiters, limits.callWaitTimeout = 0, 0
	budget := memoryTestBudget(t, limits)
	start := make(chan struct{})
	var workers sync.WaitGroup
	for worker := range 16 {
		workers.Add(1)
		go func() {
			defer workers.Done()
			<-start
			for range 64 {
				lease, err := budget.AcquireCall(t.Context(), uint64(worker%3+1))
				if err != nil && !errors.Is(err, rpc.ErrMemoryBudget) {
					t.Errorf("concurrent admission = %v", err)
				}
				if s := budget.snapshot(); s.used > limits.callBytes || s.entries > limits.callEntries || s.entries < 0 || s.waiters != 0 {
					t.Errorf("concurrent limits exceeded: %+v", s)
				}
				if lease != nil {
					lease.Release()
				}
			}
		}()
	}
	close(start)
	workers.Wait()
	memoryAssertIdle(t, budget)
	if s := budget.snapshot(); s.peak == 0 || s.peak > limits.callBytes || s.peakEntries > limits.callEntries {
		t.Fatalf("concurrent peaks = %+v", s)
	}
}

func TestMemoryBudgetConcurrentReleaseIsIdempotent(t *testing.T) {
	budget := memoryTestBudget(t, memoryTestLimits())
	lease := memoryTestCall(t, budget, 4)
	var workers sync.WaitGroup
	for range 8 {
		workers.Add(1)
		go func() {
			defer workers.Done()
			lease.Release()
			lease.Release()
		}()
	}
	workers.Wait()
	memoryAssertIdle(t, budget)
}
