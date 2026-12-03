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
		preparationBytes: 4, preparationRequests: 4,
		referenceBytes: 4, referenceExecutions: 2,
		businessBytes: 4, captureBytes: 2, residentBytes: 2, controlBytes: 2,
		businessWaiters: 2, businessWaitTimeout: time.Second,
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

func memoryTestPreparation(t *testing.T, budget *memoryBudget, bytes uint64) *memoryLease {
	t.Helper()
	lease, err := budget.AcquirePreparation(t.Context(), bytes)
	if err != nil {
		t.Fatal(err)
	}
	return lease
}

func memoryAssertIdle(t *testing.T, budget *memoryBudget) {
	t.Helper()
	s := budget.snapshot()
	if s.used != 0 || s.waiters != 0 {
		t.Fatalf("ledger still holds allocations/waiters: %+v", s)
	}
	for _, account := range []memoryAccount{s.preparation, s.reference, s.business, s.capture, s.resident, s.control} {
		if account.used != 0 || account.slots != 0 {
			t.Fatalf("account still holds bytes/slots: %+v", s)
		}
	}
}

func TestMemoryBudgetPreparationTransfersFullBusinessLeaseSequentially(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		limits := memoryTestLimits()
		limits.preparationBytes, limits.preparationRequests = 2, 2
		budget := memoryTestBudget(t, limits)
		first := memoryTestPreparation(t, budget, 1)
		second := memoryTestPreparation(t, budget, 1)
		firstPointer := first
		if err := first.AcquireBusiness(t.Context(), 4); err != nil {
			t.Fatal(err)
		}
		if first != firstPointer {
			t.Fatal("handoff replaced the lease")
		}
		s := budget.snapshot()
		if s.business.used != 4 || s.preparation.used != 1 || s.preparation.slots != 1 || s.used != 5 || s.peak != 6 {
			t.Fatalf("handoff charged a difference or skipped the full reservation overlap: %+v", s)
		}
		done := make(chan error, 1)
		go func() { done <- second.AcquireBusiness(t.Context(), 4) }()
		synctest.Wait()
		s = budget.snapshot()
		if s.waiters != 1 || s.preparation.used != 1 || s.business.used != 4 {
			t.Fatalf("waiting request lost preparation: %+v", s)
		}
		first.Release()
		synctest.Wait()
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		s = budget.snapshot()
		if s.waiters != 0 || s.business.used != 4 || s.preparation.used != 0 || s.preparation.slots != 0 || s.business.peak != 4 || s.peakWaiters != 1 {
			t.Fatalf("second request could not progress using the released business pool: %+v", s)
		}
		second.Release()
		memoryAssertIdle(t, budget)
	})
}

func TestMemoryBudgetOversizeBusinessRejectsBothPreparationsImmediately(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		limits := memoryTestLimits()
		limits.preparationBytes, limits.preparationRequests, limits.businessBytes = 2, 2, 2
		budget := memoryTestBudget(t, limits)
		first := memoryTestPreparation(t, budget, 1)
		second := memoryTestPreparation(t, budget, 1)
		before, start := budget.snapshot(), time.Now()
		for _, lease := range []*memoryLease{first, second} {
			if err := lease.AcquireBusiness(t.Context(), 4); !errors.Is(err, rpc.ErrMemoryBudget) {
				t.Fatalf("oversize lease = %v", err)
			}
		}
		if got := budget.snapshot(); got != before || !time.Now().Equal(start) {
			t.Fatalf("impossible leases entered the queue or changed preparation: before=%+v after=%+v", before, got)
		}
		first.Release()
		second.Release()
		memoryAssertIdle(t, budget)
	})
}

func TestMemoryBudgetPreparationAdmissionIsAtomicAndNonblocking(t *testing.T) {
	for _, requestBound := range []bool{false, true} {
		t.Run(map[bool]string{false: "bytes", true: "request-count"}[requestBound], func(t *testing.T) {
			limits := memoryTestLimits()
			limits.preparationBytes = 2
			if requestBound {
				limits.preparationRequests = 1
			}
			budget := memoryTestBudget(t, limits)
			held := memoryTestPreparation(t, budget, 1)
			amount := uint64(2)
			if requestBound {
				amount = 1
			}
			before := budget.snapshot()
			lease, err := budget.AcquirePreparation(t.Context(), amount)
			if lease != nil || !errors.Is(err, rpc.ErrMemoryBudget) || budget.snapshot() != before {
				t.Fatalf("partial preparation reservation: lease=%p err=%v snapshot=%+v", lease, err, budget.snapshot())
			}
			held.Release()
			memoryAssertIdle(t, budget)
		})
	}
}

func TestMemoryBudgetReferenceBytesAndSlotsReserveAtomically(t *testing.T) {
	for _, slotBound := range []bool{false, true} {
		t.Run(map[bool]string{false: "bytes", true: "execution-slots"}[slotBound], func(t *testing.T) {
			limits := memoryTestLimits()
			if slotBound {
				limits.referenceExecutions = 1
			}
			budget := memoryTestBudget(t, limits)
			first := memoryTestPreparation(t, budget, 1)
			second := memoryTestPreparation(t, budget, 1)
			amount := uint64(3)
			if slotBound {
				amount = 1
			}
			ref, err := first.AcquireReference(t.Context(), amount)
			if err != nil {
				t.Fatal(err)
			}
			before := budget.snapshot()
			rejected, err := second.AcquireReference(t.Context(), 2)
			if rejected != nil || !errors.Is(err, rpc.ErrMemoryBudget) || budget.snapshot() != before {
				t.Fatalf("reference reserved only one dimension: %v, %+v", err, budget.snapshot())
			}
			if err := first.AcquireBusiness(t.Context(), 4); !errors.Is(err, errMemoryLeaseState) {
				t.Fatalf("business waited while holding reference: %v", err)
			}
			ref.Release()
			ref, err = second.AcquireReference(t.Context(), 2)
			if err != nil {
				t.Fatal(err)
			}
			// Reference evidence belongs to still-live preparation after its
			// transient owner is released. No preparation is returned here.
			ref.Release()
			if s := budget.snapshot(); s.preparation.used != 2 || s.reference.used != 0 || s.reference.slots != 0 || s.waiters != 0 {
				t.Fatalf("reference handoff changed preparation: %+v", s)
			}
			first.Release()
			second.Release()
			memoryAssertIdle(t, budget)
		})
	}
}

func TestMemoryBudgetFixedAccountsDoNotBorrow(t *testing.T) {
	budget := memoryTestBudget(t, memoryTestLimits())
	for _, acquire := range []func(context.Context, uint64) (*memoryLease, error){budget.AcquireCapture, budget.AcquireResident, budget.AcquireControl} {
		before := budget.snapshot()
		lease, err := acquire(t.Context(), 3)
		if lease != nil || !errors.Is(err, rpc.ErrMemoryBudget) || budget.snapshot() != before {
			t.Fatalf("account borrowed spare capacity: %v, %+v", err, budget.snapshot())
		}
	}
	capture, err := budget.AcquireCapture(t.Context(), 2)
	if err != nil {
		t.Fatal(err)
	}
	resident, err := budget.AcquireResident(t.Context(), 2)
	if err != nil {
		t.Fatal(err)
	}
	control, err := budget.AcquireControl(t.Context(), 2)
	if err != nil {
		t.Fatal(err)
	}
	// A saturated optional capture account cannot reduce core admission.
	preparation := memoryTestPreparation(t, budget, 1)
	if err := preparation.AcquireBusiness(t.Context(), 4); err != nil {
		t.Fatal(err)
	}
	s := budget.snapshot()
	if s.used != 10 || s.capture.used != 2 || s.resident.used != 2 || s.control.used != 2 || s.business.used != 4 {
		t.Fatalf("account totals = %+v", s)
	}
	for _, lease := range []*memoryLease{capture, resident, control, preparation} {
		lease.Release()
	}
	memoryAssertIdle(t, budget)
}

func TestMemoryBudgetQueueIsBoundedAndReusesCanceledEntry(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		limits := memoryTestLimits()
		limits.businessWaiters = 1
		budget := memoryTestBudget(t, limits)
		held := memoryTestPreparation(t, budget, 1)
		if err := held.AcquireBusiness(t.Context(), 4); err != nil {
			t.Fatal(err)
		}
		waiting := memoryTestPreparation(t, budget, 1)
		next := memoryTestPreparation(t, budget, 1)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		done := make(chan error, 1)
		go func() { done <- waiting.AcquireBusiness(ctx, 4) }()
		synctest.Wait()
		before := budget.snapshot()
		if err := next.AcquireBusiness(t.Context(), 4); !errors.Is(err, errMemoryWaitQueueFull) || !errors.Is(err, rpc.ErrMemoryBudget) || budget.snapshot() != before {
			t.Fatalf("queue did not reject before allocation: %v, %+v", err, budget.snapshot())
		}
		cancel()
		synctest.Wait()
		if err := <-done; !errors.Is(err, context.Canceled) || errors.Is(err, rpc.ErrMemoryBudget) {
			t.Fatalf("cancel = %v", err)
		}
		if s := budget.snapshot(); s.waiters != 0 || s.preparation.used != 2 {
			t.Fatalf("cancellation released delivery storage: %+v", s)
		}
		go func() { done <- next.AcquireBusiness(t.Context(), 4) }()
		synctest.Wait()
		if budget.snapshot().waiters != 1 {
			t.Fatal("canceled queue entry was not reusable")
		}
		held.Release()
		synctest.Wait()
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		next.Release()
		waiting.Release()
		memoryAssertIdle(t, budget)
	})
}

func TestMemoryBudgetQueueFIFOAndHeadCancellation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		budget := memoryTestBudget(t, memoryTestLimits())
		held := memoryTestPreparation(t, budget, 1)
		if err := held.AcquireBusiness(t.Context(), 4); err != nil {
			t.Fatal(err)
		}
		first := memoryTestPreparation(t, budget, 1)
		second := memoryTestPreparation(t, budget, 1)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		firstDone, secondDone := make(chan error, 1), make(chan error, 1)
		go func() { firstDone <- first.AcquireBusiness(ctx, 4) }()
		synctest.Wait()
		go func() { secondDone <- second.AcquireBusiness(t.Context(), 2) }()
		synctest.Wait()
		if err := held.Shrink(2); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if s := budget.snapshot(); s.waiters != 2 || s.business.used != 2 {
			t.Fatalf("smaller follower bypassed the queue head: %+v", s)
		}
		cancel()
		synctest.Wait()
		if err := <-firstDone; !errors.Is(err, context.Canceled) {
			t.Fatalf("head cancel = %v", err)
		}
		if err := <-secondDone; err != nil {
			t.Fatal(err)
		}
		if s := budget.snapshot(); s.waiters != 0 || s.business.used != 4 || s.preparation.used != 1 {
			t.Fatalf("head removal did not wake follower: %+v", s)
		}
		held.Release()
		first.Release()
		second.Release()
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
				limits.businessWaitTimeout = 10 * time.Millisecond
				budget := memoryTestBudget(t, limits)
				held := memoryTestPreparation(t, budget, 1)
				if err := held.AcquireBusiness(t.Context(), 4); err != nil {
					t.Fatal(err)
				}
				waiting := memoryTestPreparation(t, budget, 1)
				ctx, cancel := context.WithTimeout(t.Context(), test.callerDeadline)
				defer cancel()
				err := waiting.AcquireBusiness(ctx, 4)
				if test.callerWins {
					if !errors.Is(err, context.DeadlineExceeded) || errors.Is(err, rpc.ErrMemoryBudget) {
						t.Fatalf("caller deadline = %v", err)
					}
				} else {
					if !errors.Is(err, errMemoryWaitTimeout) || !errors.Is(err, rpc.ErrMemoryBudget) || errors.Is(err, context.DeadlineExceeded) {
						t.Fatalf("internal wait timeout = %v", err)
					}
					// A committed resource timeout is not rewritten by a later
					// caller deadline at an outer delivery stage.
					time.Sleep(10 * time.Millisecond)
					if !errors.Is(err, errMemoryWaitTimeout) {
						t.Fatalf("timeout cause changed: %v", err)
					}
				}
				if s := budget.snapshot(); s.waiters != 0 || s.preparation.used != 1 || s.business.used != 4 {
					t.Fatalf("timeout released live storage: %+v", s)
				}
				held.Release()
				waiting.Release()
				memoryAssertIdle(t, budget)
			})
		})
	}
}

func TestMemoryBudgetExpiredWaitDoesNotTakeReadyCapacity(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		limits := memoryTestLimits()
		limits.businessWaitTimeout = 10 * time.Millisecond
		budget := memoryTestBudget(t, limits)
		held := memoryTestPreparation(t, budget, 1)
		if err := held.AcquireBusiness(t.Context(), 4); err != nil {
			t.Fatal(err)
		}
		waiting := memoryTestPreparation(t, budget, 1)
		go func() { time.Sleep(limits.businessWaitTimeout); held.Release() }()
		err := waiting.AcquireBusiness(t.Context(), 4)
		synctest.Wait()
		if !errors.Is(err, errMemoryWaitTimeout) {
			t.Fatalf("ready capacity bypassed the queue deadline: %v", err)
		}
		if s := budget.snapshot(); s.business.used != 0 || s.preparation.used != 1 || s.waiters != 0 {
			t.Fatalf("expired request acquired capacity: %+v", s)
		}
		waiting.Release()
		memoryAssertIdle(t, budget)
	})
}

func TestMemoryBudgetCancellationWinsAlreadyReadyGrantAndClosure(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		budget := memoryTestBudget(t, memoryTestLimits())
		held := memoryTestPreparation(t, budget, 1)
		if err := held.AcquireBusiness(t.Context(), 4); err != nil {
			t.Fatal(err)
		}
		waiting := memoryTestPreparation(t, budget, 1)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		done := make(chan error, 1)
		go func() { done <- waiting.AcquireBusiness(ctx, 4) }()
		synctest.Wait()
		cancel()
		held.Release()
		budget.Close()
		synctest.Wait()
		if err := <-done; !errors.Is(err, context.Canceled) || errors.Is(err, rpc.ErrMemoryBudget) {
			t.Fatalf("caller did not take precedence: %v", err)
		}
		before := budget.snapshot()
		if _, err := budget.AcquirePreparation(ctx, math.MaxUint64); !errors.Is(err, context.Canceled) {
			t.Fatalf("closed/oversize bypassed context: %v", err)
		}
		if err := waiting.AcquireBusiness(ctx, math.MaxUint64); !errors.Is(err, context.Canceled) {
			t.Fatalf("business ignored context: %v", err)
		}
		if _, err := waiting.AcquireReference(ctx, math.MaxUint64); !errors.Is(err, context.Canceled) {
			t.Fatalf("reference ignored context: %v", err)
		}
		if budget.snapshot() != before {
			t.Fatal("canceled rejection changed the ledger")
		}
		waiting.Release()
		memoryAssertIdle(t, budget)
	})
}

func TestMemoryBudgetCancellationGrantRaceDoesNotLeak(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		budget := memoryTestBudget(t, memoryTestLimits())
		for range 64 {
			held := memoryTestPreparation(t, budget, 1)
			if err := held.AcquireBusiness(t.Context(), 4); err != nil {
				t.Fatal(err)
			}
			waiting := memoryTestPreparation(t, budget, 1)
			ctx, cancel := context.WithCancel(t.Context())
			result := make(chan error, 1)
			go func() { result <- waiting.AcquireBusiness(ctx, 4) }()
			synctest.Wait()
			start := make(chan struct{})
			var workers sync.WaitGroup
			workers.Add(2)
			go func() { defer workers.Done(); <-start; cancel() }()
			go func() { defer workers.Done(); <-start; held.Release() }()
			close(start)
			workers.Wait()
			synctest.Wait()
			err := <-result
			if err != nil && !errors.Is(err, context.Canceled) {
				t.Fatalf("grant/cancel race = %v", err)
			}
			// Whichever event linearized first, exactly this handle still
			// owns either preparation or business until its explicit cleanup.
			s := budget.snapshot()
			if err == nil {
				if s.business.used != 4 || s.preparation.used != 0 {
					t.Fatalf("granted lease was released by cancellation: %+v", s)
				}
			} else if s.business.used != 0 || s.preparation.used != 1 {
				t.Fatalf("canceled acquisition lost preparation: %+v", s)
			}
			waiting.Release()
			waiting.Release()
			memoryAssertIdle(t, budget)
		}
	})
}

func TestMemoryBudgetShrinkRejectsGrowthAndPreservesSlots(t *testing.T) {
	budget := memoryTestBudget(t, memoryTestLimits())
	preparation := memoryTestPreparation(t, budget, 2)
	ref, err := preparation.AcquireReference(t.Context(), 3)
	if err != nil {
		t.Fatal(err)
	}
	for _, lease := range []*memoryLease{preparation, ref} {
		before := budget.snapshot()
		if err := lease.Shrink(math.MaxUint64); !errors.Is(err, errMemoryLeaseGrowth) || budget.snapshot() != before {
			t.Fatalf("growth modified ledger: %v, %+v", err, budget.snapshot())
		}
		if err := lease.Shrink(0); err != nil {
			t.Fatal(err)
		}
	}
	s := budget.snapshot()
	if s.used != 0 || s.preparation.slots != 1 || s.reference.slots != 1 || s.preparation.peak != 2 || s.reference.peak != 3 {
		t.Fatalf("shrink released slots or erased peaks: %+v", s)
	}
	ref.Release()
	ref.Release()
	preparation.Release()
	before := budget.snapshot()
	if err := preparation.Shrink(0); !errors.Is(err, errMemoryLeaseState) || budget.snapshot() != before {
		t.Fatalf("released lease changed accounting: %v", err)
	}
	memoryAssertIdle(t, budget)
}

func TestMemoryBudgetCloseDoesNotReleaseInFlightOrPendingDelivery(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		budget := memoryTestBudget(t, memoryTestLimits())
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		business := memoryTestPreparation(t, budget, 1)
		if err := business.AcquireBusiness(ctx, 4); err != nil {
			t.Fatal(err)
		}
		preparation := memoryTestPreparation(t, budget, 1)
		reference, err := preparation.AcquireReference(ctx, 2)
		if err != nil {
			t.Fatal(err)
		}
		waiting := memoryTestPreparation(t, budget, 1)
		result := make(chan error, 1)
		go func() { result <- waiting.AcquireBusiness(t.Context(), 4) }()
		synctest.Wait()
		before := budget.snapshot()
		// The task reports a result, observes source cancellation, and then
		// remains blocked in cleanup with its charged references still live.
		// Close must leave those bytes to this last owner, not return them
		// when either of the first two events becomes visible.
		ready, canceled := make(chan struct{}), make(chan struct{})
		allowCleanup, cleaned := make(chan struct{}), make(chan struct{})
		go func() {
			close(ready)
			<-ctx.Done()
			close(canceled)
			<-allowCleanup
			reference.Release()
			business.Release()
			close(cleaned)
		}()
		<-ready
		if budget.snapshot() != before {
			t.Fatal("result formation returned capacity before task cleanup")
		}
		cancel()
		<-canceled
		if budget.snapshot() != before {
			t.Fatal("source cancellation returned capacity before task cleanup")
		}
		budget.Close()
		budget.Close()
		synctest.Wait()
		if err := <-result; !errors.Is(err, errMemoryBudgetClosed) {
			t.Fatalf("close did not wake business wait: %v", err)
		}
		after := budget.snapshot()
		if !after.closed || after.waiters != 0 || after.used != before.used || after.business != before.business || after.preparation != before.preparation || after.reference != before.reference {
			t.Fatalf("close reclaimed live memory: before=%+v after=%+v", before, after)
		}
		if _, err := budget.AcquirePreparation(t.Context(), 1); !errors.Is(err, errMemoryBudgetClosed) {
			t.Fatalf("closed admission = %v", err)
		}
		preparation.Release()
		if s := budget.snapshot(); s.reference.used != 2 || s.reference.slots != 1 {
			t.Fatalf("parent release freed in-flight child: %+v", s)
		}
		// Only the last owner, after actual task cleanup, returns its bytes.
		close(allowCleanup)
		<-cleaned
		if s := budget.snapshot(); s.used != 1 || s.preparation.used != 1 {
			t.Fatalf("task cleanup released pending rejection delivery: %+v", s)
		}
		waiting.Release()
		memoryAssertIdle(t, budget)
	})
}

func TestMemoryBudgetExplicitReleaseWakesItsBusinessWaiter(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		budget := memoryTestBudget(t, memoryTestLimits())
		held := memoryTestPreparation(t, budget, 1)
		if err := held.AcquireBusiness(t.Context(), 4); err != nil {
			t.Fatal(err)
		}
		waiting := memoryTestPreparation(t, budget, 1)
		result := make(chan error, 1)
		go func() { result <- waiting.AcquireBusiness(t.Context(), 4) }()
		synctest.Wait()
		waiting.Release()
		synctest.Wait()
		if err := <-result; !errors.Is(err, errMemoryLeaseState) {
			t.Fatalf("released wait returned %v", err)
		}
		held.Release()
		memoryAssertIdle(t, budget)
	})
}

func TestMemoryBudgetRejectsOverflowAndInvalidQueueLimits(t *testing.T) {
	for _, limits := range []memoryBudgetLimits{
		{preparationBytes: math.MaxUint64, businessBytes: 1},
		{referenceBytes: math.MaxUint64, controlBytes: 1},
		{captureBytes: math.MaxUint64, residentBytes: 1},
	} {
		if budget, err := newMemoryBudget(limits); budget != nil || !errors.Is(err, errMemoryBudgetOverflow) {
			t.Fatalf("overflow = %p, %v", budget, err)
		}
	}
	for _, limits := range []memoryBudgetLimits{
		{businessWaiters: -1, businessWaitTimeout: time.Second},
		{businessWaiters: 1},
		{businessWaitTimeout: -time.Nanosecond},
	} {
		if budget, err := newMemoryBudget(limits); budget != nil || err == nil {
			t.Fatalf("invalid wait configuration = %p, %v", budget, err)
		}
	}
	// Large limits are accounting values, never preallocation sizes. This
	// covers the uint64 edge without allocating a payload or an enormous queue.
	budget := memoryTestBudget(t, memoryBudgetLimits{
		preparationBytes: 1, preparationRequests: math.MaxUint64,
		businessBytes:   math.MaxUint64 - 1,
		businessWaiters: int(^uint(0) >> 1), businessWaitTimeout: time.Duration(math.MaxInt64),
	})
	lease := memoryTestPreparation(t, budget, 1)
	if err := lease.AcquireBusiness(t.Context(), math.MaxUint64-1); err != nil {
		t.Fatal(err)
	}
	s := budget.snapshot()
	if s.used != math.MaxUint64-1 || s.peak != math.MaxUint64 || s.business.used != math.MaxUint64-1 {
		t.Fatalf("edge transfer overflowed: %+v", s)
	}
	before := s
	if err := lease.Shrink(math.MaxUint64); !errors.Is(err, errMemoryLeaseGrowth) || budget.snapshot() != before {
		t.Fatalf("edge growth changed balance: %v", err)
	}
	if err := lease.Shrink(1); err != nil {
		t.Fatal(err)
	}
	lease.Release()
	lease.Release()
	memoryAssertIdle(t, budget)

	budget = memoryTestBudget(t, memoryBudgetLimits{captureBytes: math.MaxUint64})
	capture, err := budget.AcquireCapture(t.Context(), math.MaxUint64)
	if err != nil {
		t.Fatal(err)
	}
	before = budget.snapshot()
	if extra, err := budget.AcquireCapture(t.Context(), 1); extra != nil || !errors.Is(err, rpc.ErrMemoryBudget) || budget.snapshot() != before {
		t.Fatalf("saturated account overflowed: %v, %+v", err, budget.snapshot())
	}
	if err := capture.Shrink(math.MaxUint64 - 1); err != nil {
		t.Fatal(err)
	}
	extra, err := budget.AcquireCapture(t.Context(), 1)
	if err != nil {
		t.Fatal(err)
	}
	if s := budget.snapshot(); s.used != math.MaxUint64 || s.capture.peak != math.MaxUint64 {
		t.Fatalf("edge reuse overflowed: %+v", s)
	}
	capture.Release()
	extra.Release()
	memoryAssertIdle(t, budget)
}

func TestMemoryBudgetZeroAccountsAndDisabledWaitQueue(t *testing.T) {
	budget := memoryTestBudget(t, memoryBudgetLimits{})
	for _, acquire := range []func(context.Context, uint64) (*memoryLease, error){budget.AcquirePreparation, budget.AcquireCapture, budget.AcquireResident, budget.AcquireControl} {
		for _, amount := range []uint64{0, 1, math.MaxUint64} {
			if lease, err := acquire(t.Context(), amount); lease != nil || !errors.Is(err, rpc.ErrMemoryBudget) {
				t.Fatalf("disabled/zero reservation = %p, %v", lease, err)
			}
		}
	}
	memoryAssertIdle(t, budget)
	limits := memoryTestLimits()
	limits.businessWaiters, limits.businessWaitTimeout = 0, 0
	budget = memoryTestBudget(t, limits)
	held := memoryTestPreparation(t, budget, 1)
	if err := held.AcquireBusiness(t.Context(), 4); err != nil {
		t.Fatal(err)
	}
	waiting := memoryTestPreparation(t, budget, 1)
	if err := waiting.AcquireBusiness(t.Context(), 4); !errors.Is(err, errMemoryWaitQueueFull) || budget.snapshot().peakWaiters != 0 {
		t.Fatalf("disabled queue waited: %v", err)
	}
	held.Release()
	waiting.Release()
	memoryAssertIdle(t, budget)
}

func TestMemoryBudgetConcurrentReleaseAndShrinkAreIdempotent(t *testing.T) {
	budget := memoryTestBudget(t, memoryTestLimits())
	lease := memoryTestPreparation(t, budget, 1)
	if err := lease.AcquireBusiness(t.Context(), 4); err != nil {
		t.Fatal(err)
	}
	var workers sync.WaitGroup
	for range 8 {
		workers.Add(1)
		go func() {
			defer workers.Done()
			if err := lease.Shrink(1); err != nil && !errors.Is(err, errMemoryLeaseState) {
				t.Errorf("concurrent shrink = %v", err)
			}
			lease.Release()
		}()
	}
	workers.Wait()
	memoryAssertIdle(t, budget)
}
