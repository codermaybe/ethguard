package runtime

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/codermaybe/ethguard/internal/rpccall/methods"
	"github.com/codermaybe/ethguard/internal/sources/pool"
	"github.com/codermaybe/ethguard/rpc"
)

func TestMemoryEntryCannotExecuteBeforeWholeAdmission(t *testing.T) {
	policy := callMemoryTestPolicy(1)
	r := callMemoryRuntime(t, 1, &policy)
	entry, _, err := r.BeginCallEntry(t.Context(), CallEntryNativeQuantity, methods.MethodChainID)
	if err != nil {
		t.Fatal(err)
	}
	defer entry.Release()
	before := r.CallMemoryUsage()
	if before.Entries != 1 || before.Waiters != 0 || before.ReservedBytes != 0 {
		t.Fatalf("entry already acquired working bytes: %+v", before)
	}
	if _, err := entry.CheckInput(methods.MethodChainID, nil); !errors.Is(err, rpc.ErrInvalidRequest) {
		t.Fatalf("entry-only credential inspected input: %v", err)
	}
	if release, err := entry.AcquireProcessing(t.Context()); release != nil || !errors.Is(err, rpc.ErrInvalidRequest) {
		if release != nil {
			release()
		}
		t.Fatalf("entry-only credential acquired processing: %v", err)
	}
	decision, err := r.ReadStrict(t.Context(), rpc.Request{Method: methods.MethodChainID}, entry)
	if !errors.Is(err, rpc.ErrInvalidRequest) || decision.Prepared != nil || decision.Value != nil || len(decision.Sources) != 0 {
		t.Fatalf("entry-only credential reached read preparation: %+v / %v", decision, err)
	}
	if got := r.CallMemoryUsage(); got != before {
		t.Fatalf("rejected use changed ownership: before=%+v after=%+v", before, got)
	}
	if _, err := entry.AwaitAdmission(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := r.CallMemoryUsage(); got.Entries != 1 || got.Waiters != 0 || got.ReservedBytes != policy.CapacityBytes {
		t.Fatalf("whole admission duplicated or lost the entry: %+v", got)
	}
	admitted := r.CallMemoryUsage()
	if _, err := entry.AwaitAdmission(t.Context()); !errors.Is(err, rpc.ErrInvalidRequest) {
		t.Fatalf("already-admitted owner acquired bytes again: %v", err)
	}
	if got := r.CallMemoryUsage(); got != admitted {
		t.Fatalf("duplicate admission changed ownership: before=%+v after=%+v", admitted, got)
	}
	if _, err := entry.CheckInput(methods.MethodChainID, nil); err != nil {
		t.Fatalf("rejected early use consumed the credential: %v", err)
	}
	release, err := entry.AcquireProcessing(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	release()
	entry.Release()
	entry.Release()
	if got := r.CallMemoryUsage(); got.Entries != 0 || got.ReservedBytes != 0 || got.Waiters != 0 {
		t.Fatalf("whole-call owner did not release exactly once: %+v", got)
	}
}

func TestMemoryEntryFailedWaitRetainsOwnershipUntilCleanup(t *testing.T) {
	for _, reason := range []string{"caller cancellation", "queue timeout", "owner close", "queue full"} {
		t.Run(reason, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				policy := callMemoryTestPolicy(1)
				if reason == "queue full" {
					policy.MaxWaiters = 0
				}
				r := callMemoryRuntime(t, 1, &policy)
				// Claim metadata while bytes can still fit. Another root can
				// acquire those bytes before this owner finishes attaching.
				entry, _, err := r.BeginCallEntry(t.Context(), CallEntryNativeQuantity, methods.MethodChainID)
				if err != nil {
					t.Fatal(err)
				}
				defer entry.Release()
				held, _, err := r.BeginCall(t.Context(), CallEntryNativeQuantity, methods.MethodChainID)
				if err != nil {
					t.Fatal(err)
				}
				defer held.Release()
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				done := make(chan error, 1)
				go func() {
					_, err := entry.AwaitAdmission(ctx)
					done <- err
				}()
				synctest.Wait()
				if reason != "queue full" {
					if got := r.CallMemoryUsage(); got.Waiters != 1 || got.Entries != 2 || got.ReservedBytes != policy.CapacityBytes {
						t.Fatalf("waiting entry changed the active root: %+v", got)
					}
				}
				switch reason {
				case "caller cancellation":
					cancel()
				case "queue timeout":
					time.Sleep(policy.WaitTimeout)
				case "owner close":
					r.Close()
				}
				synctest.Wait()
				err = <-done
				switch reason {
				case "caller cancellation":
					if !errors.Is(err, context.Canceled) || errors.Is(err, rpc.ErrMemoryBudget) {
						t.Fatalf("caller cancellation changed category: %v", err)
					}
				case "owner close":
					if !errors.Is(err, pool.ErrClosed) || errors.Is(err, rpc.ErrMemoryBudget) {
						t.Fatalf("close changed category: %v", err)
					}
				default:
					if !errors.Is(err, rpc.ErrMemoryBudget) || errors.Is(err, context.DeadlineExceeded) {
						t.Fatalf("resource rejection changed category: %v", err)
					}
				}
				if got := r.CallMemoryUsage(); got.Entries != 2 || got.Waiters != 0 || got.ReservedBytes != policy.CapacityBytes {
					t.Fatalf("failed wait released the caller's still-owned entry: %+v", got)
				}
				entry.Release()
				entry.Release()
				if got := r.CallMemoryUsage(); got.Entries != 1 || got.ReservedBytes != policy.CapacityBytes {
					t.Fatalf("entry cleanup released another root: %+v", got)
				}
				held.Release()
				if got := r.CallMemoryUsage(); got.Entries != 0 || got.Waiters != 0 || got.ReservedBytes != 0 {
					t.Fatalf("final cleanup leaked ownership: %+v", got)
				}
			})
		})
	}
}

func TestMemoryEntryCloseBeforeAdmissionDoesNotRefundOwner(t *testing.T) {
	policy := callMemoryTestPolicy(1)
	r := callMemoryRuntime(t, 1, &policy)
	entry, _, err := r.BeginCallEntry(t.Context(), CallEntryNativeQuantity, methods.MethodChainID)
	if err != nil {
		t.Fatal(err)
	}
	defer entry.Release()
	r.Close()
	if got := r.CallMemoryUsage(); !got.Closed || got.Entries != 1 || got.ReservedBytes != 0 || got.Waiters != 0 {
		t.Fatalf("close disposed of a pending owner: %+v", got)
	}
	if _, err := entry.AwaitAdmission(t.Context()); !errors.Is(err, pool.ErrClosed) {
		t.Fatalf("pending entry admitted after Close: %v", err)
	}
	entry.Release()
	entry.Release()
	if got := r.CallMemoryUsage(); got.Entries != 0 || got.ReservedBytes != 0 {
		t.Fatalf("pending owner leaked after cleanup: %+v", got)
	}
}

func TestMemoryEntryBeginCallFailureCleansItsOwnEntry(t *testing.T) {
	policy := callMemoryTestPolicy(1)
	policy.MaxWaiters = 0
	r := callMemoryRuntime(t, 1, &policy)
	held, _, err := r.BeginCall(t.Context(), CallEntryNativeQuantity, methods.MethodChainID)
	if err != nil {
		t.Fatal(err)
	}
	defer held.Release()
	before := r.CallMemoryUsage()
	entry, _, err := r.BeginCall(t.Context(), CallEntryNativeQuantity, methods.MethodChainID)
	if entry != nil || !errors.Is(err, rpc.ErrMemoryBudget) {
		t.Fatalf("full queue admitted a second root: %v / %v", entry, err)
	}
	if got := r.CallMemoryUsage(); got != before {
		t.Fatalf("one-step caller left a pending entry behind: before=%+v after=%+v", before, got)
	}
}
