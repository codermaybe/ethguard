package runtime

import (
	"context"
	"errors"
	"math"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/codermaybe/ethguard/internal/rpccall/methods"
	sub "github.com/codermaybe/ethguard/internal/subscription"
	"github.com/codermaybe/ethguard/rpc"
)

func observationRuntime() *Runtime {
	return &Runtime{callMemory: newObservationBudget(10, 20, false)}
}

func TestMemoryObservationOneLedgerAndEvidenceMaximum(t *testing.T) {
	r := observationRuntime()
	a := r.BeginObservation(ObservationSpec{Class: ObservationActive, Bytes: 11, Root: true})
	resident := r.BeginObservation(ObservationSpec{Class: ObservationResident, Bytes: 13})
	e := r.BeginObservation(ObservationSpec{Class: ObservationEvidence, Bytes: 31})
	activity := r.BeginObservation(ObservationSpec{Class: ObservationActivityOnly, Bytes: math.MaxUint64})
	u := r.MemoryUsage()
	if u.Enforcing || !u.Nominal || u.Incomplete || u.TotalBytes != 65 || u.EvidenceBytes != 31 || u.EvidenceActiveBytes != 31 || u.ObservedRoots != 1 || u.LocalActivities != 1 || u.ResidentOwners != 1 || u.ActiveWorkItems != 1 {
		t.Fatalf("same-ledger accounting: %+v", u)
	}
	legacy := r.CallMemoryUsage()
	if legacy.ReservedBytes != 11 || legacy.ResidentReservedBytes != 13 || legacy.EvidenceReservedBytes != 31 || legacy.TotalReservedBytes != 65 || legacy.CallCapacityBytes != 0 {
		t.Fatalf("legacy snapshot drift: %+v", legacy)
	}
	e.Release()
	if u := r.MemoryUsage(); u.EvidenceBytes != 20 || u.TotalBytes != 54 || u.PeakTotalBytes != 65 {
		t.Fatalf("E max or total peak: %+v", u)
	}
	a.Release()
	resident.Release()
	activity.Release()
	if u := r.MemoryUsage(); u.TotalBytes != 30 || u.ObservedRoots != 0 || u.LocalActivities != 0 || u.PeakActiveBytes != 11 || u.PeakResidentBytes != 13 || u.PeakEvidenceActiveBytes != 31 {
		t.Fatalf("retirement: %+v", u)
	}
}

func TestMemoryObservationBorrowOutlivesCloseAndRoot(t *testing.T) {
	r := observationRuntime()
	root := r.BeginObservation(ObservationSpec{Class: ObservationResident, Bytes: 42, Root: true})
	drop := root.Retain()
	r.callMemory.Close()
	root.Release()
	root.Release()
	if u := r.MemoryUsage(); !u.Closed || u.ResidentBytes != 42 || u.ObservedRoots != 1 {
		t.Fatalf("Close/root refunded live borrow: %+v", u)
	}
	late := root.Retain()
	late()
	if !r.MemoryUsage().Incomplete {
		t.Fatal("late retain not visible")
	}
	drop()
	drop()
	if u := r.MemoryUsage(); u.ResidentBytes != 0 || u.ObservedRoots != 0 || u.TotalBytes != 30 {
		t.Fatalf("last borrow did not retire: %+v", u)
	}
}

func TestMemoryObservationCopiedAndNilHandlesCannotRefund(t *testing.T) {
	var nilRuntime *Runtime
	var nilHandle *MemoryObservation
	nilHandle.Release()
	nilHandle.Retain()()
	if nilRuntime.BeginObservation(ObservationSpec{}) != nil || nilRuntime.MemoryUsage() != (MemorySnapshot{}) {
		t.Fatal("nil owner gained tracking")
	}
	r := observationRuntime()
	root := r.BeginObservation(ObservationSpec{Bytes: 4, Root: true})
	copy := *root
	copy.Release()
	copy.Retain()()
	if r.BeginObservation(ObservationSpec{Class: observationClassCount}) != nil {
		t.Fatal("invalid observation class accepted")
	}
	if u := r.MemoryUsage(); u.ActiveBytes != 4 || u.ObservedRoots != 1 || !u.Incomplete {
		t.Fatalf("copy retired exact owner: %+v", u)
	}
	root.Release()
}

func TestMemoryObservationAmountOverflowRecoversOnlyAtLastOwner(t *testing.T) {
	for _, class := range []ObservationClass{ObservationActive, ObservationResident, ObservationEvidence} {
		r := &Runtime{callMemory: newObservationBudget(0, 0, false)}
		first := r.BeginObservation(ObservationSpec{Class: class, Bytes: math.MaxUint64})
		if u := r.MemoryUsage(); u.TotalBytes != math.MaxUint64 || u.CurrentOverflow || u.EverOverflow || u.Incomplete {
			t.Fatalf("exact maximum was treated as overflow: %+v", u)
		}
		last := r.BeginObservation(ObservationSpec{Class: class, Bytes: 1})
		if u := r.MemoryUsage(); !u.CurrentOverflow || !u.EverOverflow || !u.Incomplete || u.PeakTotalBytes != math.MaxUint64 {
			t.Fatalf("class %d overflow hidden: %+v", class, u)
		}
		first.Release()
		if u := r.MemoryUsage(); u.TotalBytes != math.MaxUint64 || !u.CurrentOverflow {
			t.Fatalf("partial refund invented precision: %+v", u)
		}
		last.Release()
		if u := r.MemoryUsage(); u.TotalBytes != 0 || u.CurrentOverflow || !u.EverOverflow || !u.Incomplete || u.PeakTotalBytes != math.MaxUint64 {
			t.Fatalf("true final retirement lost history: %+v", u)
		}
	}
	// Overflow in the sum does not destroy still-exact individual buckets.
	r := &Runtime{callMemory: newObservationBudget(1, 0, false)}
	x := r.BeginObservation(ObservationSpec{Bytes: math.MaxUint64})
	x.Release()
	if u := r.MemoryUsage(); u.TotalBytes != 1 || u.CurrentOverflow || !u.EverOverflow {
		t.Fatalf("sum overflow recovery: %+v", u)
	}
}

func TestMemoryObservationDeclaredOverflowRetiresOnlyWithLastOwner(t *testing.T) {
	for _, class := range []ObservationClass{ObservationActive, ObservationResident, ObservationEvidence} {
		r := &Runtime{callMemory: newObservationBudget(0, 0, false)}
		unknown := r.BeginObservation(ObservationSpec{Class: class, Bytes: 7, Overflow: true})
		if u := r.MemoryUsage(); u.TotalBytes != math.MaxUint64 || !u.CurrentOverflow || !u.EverOverflow || !u.Incomplete {
			t.Fatalf("unknown declaration looked exact: %+v", u)
		}
		exact := r.BeginObservation(ObservationSpec{Class: class, Bytes: 1})
		unknown.Release()
		if u := r.MemoryUsage(); u.TotalBytes != math.MaxUint64 || !u.CurrentOverflow {
			t.Fatalf("unknown bucket refunded before last owner: %+v", u)
		}
		exact.Release()
		if u := r.MemoryUsage(); u.TotalBytes != 0 || u.CurrentOverflow || !u.EverOverflow || !u.Incomplete || u.PeakTotalBytes != math.MaxUint64 {
			t.Fatalf("last owner failed to restore current precision: %+v", u)
		}
	}
	r := observationRuntime()
	activity := r.BeginObservation(ObservationSpec{Class: ObservationActivityOnly, Bytes: math.MaxUint64, Overflow: true})
	if u := r.MemoryUsage(); u.LocalActivities != 1 || u.TotalBytes != 30 || u.CurrentOverflow || u.EverOverflow || u.Incomplete {
		t.Fatalf("activity-only metadata introduced an amount: %+v", u)
	}
	activity.Release()
}

func TestMemoryObservationCounterAndReferenceOverflowStayConservative(t *testing.T) {
	r := observationRuntime()
	b := r.callMemory
	b.metrics.buckets[ObservationActive].live.value = math.MaxUint64
	x := r.BeginObservation(ObservationSpec{Bytes: 1})
	x.Release()
	if u := r.MemoryUsage(); u.ActiveWorkItems != math.MaxUint64 || u.ActiveBytes != math.MaxUint64 || !u.CurrentOverflow || !u.EverOverflow {
		t.Fatalf("count overflow falsely retired: %+v", u)
	}
	r = observationRuntime()
	x = r.BeginObservation(ObservationSpec{Bytes: 7, Root: true})
	x.refs = math.MaxUint64 // unreachable normal count, deterministic overflow cut
	drop := x.Retain()
	x.Release()
	drop()
	if u := r.MemoryUsage(); u.ActiveBytes != 7 || u.ObservedRoots != 1 || !u.CurrentOverflow || !u.EverOverflow {
		t.Fatalf("reference overflow retired real owner: %+v", u)
	}
}

func TestMemoryObservationRootAndRoundCountsAreIndependent(t *testing.T) {
	r := observationRuntime()
	session := r.BeginObservation(ObservationSpec{Class: ObservationResident, Bytes: 70, Root: true})
	for range 3 {
		round := r.BeginObservation(ObservationSpec{Class: ObservationActive, Bytes: 5})
		drop := round.Retain()
		round.Release()
		if u := r.MemoryUsage(); u.ObservedRoots != 1 || u.ActiveWorkItems != 1 || u.ResidentOwners != 1 {
			t.Fatalf("round duplicated root: %+v", u)
		}
		drop()
	}
	session.Release()
	if u := r.MemoryUsage(); u.PeakObservedRoots != 1 || u.PeakActiveWorkItems != 1 || u.TotalBytes != 30 {
		t.Fatalf("session history: %+v", u)
	}
}

func TestMemoryObservationConcurrentBorrowsRefundOnce(t *testing.T) {
	r := observationRuntime()
	x := r.BeginObservation(ObservationSpec{Bytes: 15, Root: true})
	var group sync.WaitGroup
	for range 24 {
		drop := x.Retain()
		group.Go(func() { drop(); drop() })
	}
	x.Release()
	group.Wait()
	if u := r.MemoryUsage(); u.ActiveBytes != 0 || u.ObservedRoots != 0 || u.ActiveWorkItems != 0 || u.Incomplete {
		t.Fatalf("concurrent borrow leak/duplicate: %+v", u)
	}
}

func TestMemoryObservationDoesNotGrantExecutionCapabilities(t *testing.T) {
	r := callMemoryRuntime(t, 1, nil)
	r.callMemory = newObservationBudget(10, 20, false)
	if r.CallMemoryEnabled() || r.processing != nil || r.SubscriptionResources() != nil {
		t.Fatal("observation enabled controlled behavior")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if reservation, _, err := r.BeginCallEntry(ctx, CallEntryNativeRead, methods.MethodChainID); reservation != nil || err != nil {
		t.Fatalf("observation added call admission: %v", err)
	}
	if resident, err := r.TryAcquireResident(ctx, math.MaxUint64, math.MaxUint64); resident != nil || err != nil {
		t.Fatalf("observation added resident admission: %v", err)
	}
	if resources, finish, err := r.BeginSubscriptionSetup(ctx, sub.HeadSubscriptionPolicy{}); resources != nil || err != nil || finish == nil {
		t.Fatalf("observation added setup limits: %v", err)
	}
	if resources, finish, err := r.BeginContentSubscriptionSetup(ctx, sub.HeadSubscriptionPolicy{}, math.MaxUint64); resources != nil || err != nil || finish == nil {
		t.Fatalf("observation added content limits: %v", err)
	}
	if setup, err := r.BeginAdapterSubscriptionEntry(ctx, AdapterSubscriptionHeads); setup != nil || err == nil {
		t.Fatalf("observation granted adapter setup: %v", err)
	}
	if lease, err := r.callMemory.AcquireEntry(context.Background(), 1); lease != nil || !errors.Is(err, rpc.ErrInvalidRequest) {
		t.Fatalf("ledger observer bypass granted entry: %v", err)
	}
	if u := r.MemoryUsage(); u.Entries != 0 || u.Waiters != 0 || u.RejectedCapacity != 0 || u.RejectedResident != 0 {
		t.Fatalf("observation manufactured admissions: %+v", u)
	}
}

func TestMemoryEnforcementPeaksAndResidentResize(t *testing.T) {
	b, err := newMemoryBudget(memoryBudgetLimits{callBytes: 200, callEntries: 4, baselineBytes: 10, evidenceBytes: 20, maxResidents: 2})
	if err != nil {
		t.Fatal(err)
	}
	b.basicCallBytes = 1
	r := &Runtime{callMemory: b}
	if r.BeginObservation(ObservationSpec{Bytes: 1000}) != nil {
		t.Fatal("enforcement duplicated observation")
	}
	x, err := b.AcquireCall(t.Context(), 40)
	if err != nil {
		t.Fatal(err)
	}
	resident, err := r.TryAcquireResident(t.Context(), 30, 1)
	if err != nil {
		t.Fatal(err)
	}
	if err := resident.Resize(t.Context(), 50, 1); err != nil {
		t.Fatal(err)
	}
	call := &CallReservation{owner: r, lease: x}
	if ok, err := call.TryReserveEvidence(15); !ok || err != nil {
		t.Fatalf("evidence: %v %v", ok, err)
	}
	if u := r.MemoryUsage(); u.TotalBytes != 120 || u.PeakTotalBytes != 120 || u.ResidentOwners != 1 || u.PeakResidentOwners != 1 || u.EvidenceBytes != 20 || u.EvidenceActiveBytes != 15 {
		t.Fatalf("enforcement totals: %+v", u)
	}
	if err := resident.Resize(t.Context(), 10, 1); err != nil {
		t.Fatal(err)
	}
	b.Close()
	if u := r.MemoryUsage(); u.TotalBytes != 80 || u.PeakTotalBytes != 120 || !u.Closed {
		t.Fatalf("Close/resizing peak: %+v", u)
	}
	x.Release()
	resident.Release()
	if u := r.MemoryUsage(); u.TotalBytes != 30 || u.ActiveWorkItems != 0 || u.ResidentOwners != 0 || u.EvidenceOwners != 0 || u.CurrentOverflow {
		t.Fatalf("enforcement final retirement: %+v", u)
	}
}

func TestMemoryEnforcementWaitAndRejectionScalars(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b, err := newMemoryBudget(memoryBudgetLimits{callBytes: 10, callEntries: 4, callWaiters: 1, callWaitTimeout: time.Second})
		if err != nil {
			t.Fatal(err)
		}
		r := &Runtime{callMemory: b}
		held, _ := b.AcquireCall(t.Context(), 10)
		if _, err := b.AcquireCall(t.Context(), 11); !errors.Is(err, rpc.ErrMemoryBudget) {
			t.Fatal("oversize accepted")
		}
		done := make(chan error, 1)
		go func() { _, err := b.AcquireCall(context.Background(), 1); done <- err }()
		synctest.Wait()
		if _, err := b.AcquireCall(t.Context(), 1); !errors.Is(err, errMemoryWaitQueueFull) {
			t.Fatal("full queue accepted")
		}
		time.Sleep(time.Second)
		if err := <-done; !errors.Is(err, errMemoryWaitTimeout) {
			t.Fatalf("wait result: %v", err)
		}
		u := r.MemoryUsage()
		if u.RejectedCapacity != 1 || u.RejectedQueue != 1 || u.RejectedWaitTimeout != 1 || u.WaitCount != 1 || u.WaitNanosecondsTotal != uint64(time.Second) || u.WaitNanosecondsMax != uint64(time.Second) {
			t.Fatalf("wait/rejection counters: %+v", u)
		}
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		_, _ = b.AcquireCall(ctx, 11)
		if r.MemoryUsage() != u {
			t.Fatal("caller cancellation counted as resource rejection")
		}
		held.Release()
	})
}

func TestMemoryEnforcementWaitSuccessCancellationAndClose(t *testing.T) {
	for _, outcome := range []string{"admitted", "canceled", "closed"} {
		t.Run(outcome, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				b, err := newMemoryBudget(memoryBudgetLimits{callBytes: 10, callEntries: 2, callWaiters: 1, callWaitTimeout: time.Second})
				if err != nil {
					t.Fatal(err)
				}
				r := &Runtime{callMemory: b}
				held, err := b.AcquireCall(t.Context(), 10)
				if err != nil {
					t.Fatal(err)
				}
				defer held.Release()
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				done := make(chan error, 1)
				go func() {
					lease, err := b.AcquireCall(ctx, 1)
					if lease != nil {
						lease.Release()
					}
					done <- err
				}()
				synctest.Wait()
				if u := r.MemoryUsage(); u.Waiters != 1 || u.WaitCount != 1 || u.WaitNanosecondsTotal != 0 {
					t.Fatalf("pending wait count/duration: %+v", u)
				}
				time.Sleep(25 * time.Millisecond)
				var want error
				switch outcome {
				case "admitted":
					held.Release()
				case "canceled":
					want = context.Canceled
					cancel()
				case "closed":
					want = errMemoryBudgetClosed
					b.Close()
				}
				if err := <-done; !errors.Is(err, want) {
					t.Fatalf("wait outcome: %v, want %v", err, want)
				}
				u := r.MemoryUsage()
				if u.Waiters != 0 || u.WaitCount != 1 || u.WaitNanosecondsTotal != uint64(25*time.Millisecond) || u.WaitNanosecondsMax != uint64(25*time.Millisecond) {
					t.Fatalf("completed wait duration: %+v", u)
				}
				if u.RejectedCapacity != 0 || u.RejectedEntries != 0 || u.RejectedQueue != 0 || u.RejectedWaitTimeout != 0 || u.RejectedResident != 0 || u.RejectedShape != 0 {
					t.Fatalf("non-resource wait counted as rejection: %+v", u)
				}
			})
		})
	}
}

func TestMemoryEnforcementEntryResidentAndShapeRejections(t *testing.T) {
	b, err := newMemoryBudget(memoryBudgetLimits{callBytes: 100, callEntries: 1, maxResidents: 1})
	if err != nil {
		t.Fatal(err)
	}
	b.basicCallBytes = 1
	r := &Runtime{callMemory: b}
	held, err := b.AcquireCall(t.Context(), 1)
	if err != nil {
		t.Fatal(err)
	}
	defer held.Release()
	if _, err := b.AcquireCall(t.Context(), 1); !errors.Is(err, errMemoryEntryFull) {
		t.Fatalf("entry rejection: %v", err)
	}
	resident, err := r.TryAcquireResident(t.Context(), 30, 1)
	if err != nil {
		t.Fatal(err)
	}
	defer resident.Release()
	if err := resident.Resize(t.Context(), 100, 1); !errors.Is(err, rpc.ErrMemoryBudget) {
		t.Fatalf("resident resize rejection: %v", err)
	}
	if _, err := r.TryAcquireResident(t.Context(), 1, 1); !errors.Is(err, rpc.ErrMemoryBudget) {
		t.Fatalf("resident owner rejection: %v", err)
	}
	if u := r.MemoryUsage(); u.RejectedEntries != 1 || u.RejectedResident != 2 || u.ActiveBytes != 1 || u.ResidentBytes != 30 || u.ResidentOwners != 1 {
		t.Fatalf("entry/resident counters or original ownership changed: %+v", u)
	}
	policy := workloadMemoryPolicy()
	r = callMemoryRuntime(t, 1, &policy)
	call, _, err := r.BeginCall(t.Context(), CallEntryNativeRead, methods.MethodGetCode)
	if err != nil {
		t.Fatal(err)
	}
	defer call.Release()
	before := r.CallMemoryUsage()
	if _, err := call.CheckInput(methods.MethodGetCode, []any{strings.Repeat("x", 8192), "pending"}); !errors.Is(err, rpc.ErrMemoryBudget) {
		t.Fatalf("shape rejection: %v", err)
	}
	if u := r.MemoryUsage(); u.RejectedShape != 1 || u.RejectedCapacity != 0 || r.CallMemoryUsage() != before {
		t.Fatalf("shape counter changed held ownership: %+v", u)
	}
}

func TestMemoryObservationFactoryRetainsOnlyLedger(t *testing.T) {
	r := observationRuntime()
	factory := r.ObservationFactory()
	budget := r.callMemory
	r.callMemory = nil
	first := factory(ObservationSpec{Class: ObservationResident, Bytes: 11})
	if first == nil || first.budget != budget || first.spec.Bytes != 11 {
		t.Fatal("factory did not snapshot the ledger")
	}
	budget.Close()
	second := factory(ObservationSpec{Class: ObservationActivityOnly})
	if second == nil || second.budget != budget {
		t.Fatal("Close disabled remaining local observation")
	}
	second.Release()
	first.Release()
	if budget.residentUsed != 0 {
		t.Fatal("factory lifetime did not retire")
	}
	if r.ObservationFactory() != nil {
		t.Fatal("missing ledger acquired factory")
	}
	var absent *Runtime
	if absent.ObservationFactory() != nil {
		t.Fatal("nil runtime acquired factory")
	}
	enforced := &Runtime{callMemory: &memoryBudget{mode: memoryEnforce}}
	if enforced.ObservationFactory() != nil {
		t.Fatal("factory leaked enforcing capability")
	}
}
