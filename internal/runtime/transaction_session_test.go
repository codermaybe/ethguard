package runtime

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"
	"unsafe"

	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/internal/rpccall/methods"
	"github.com/codermaybe/ethguard/internal/sources/pool"
	"github.com/codermaybe/ethguard/rpc"
)

func transactionSessionPolicy(t *testing.T) CallMemoryPolicy {
	t.Helper()
	p := writeMemoryPolicy(t, 1)
	p.MaxCalls, p.MaxResidents, p.MaxWaiters, p.WaitTimeout = 4, 2, 4, time.Second
	transactionSessionReprice(t, &p)
	return p
}

func transactionSessionReprice(t *testing.T, p *CallMemoryPolicy) {
	t.Helper()
	baseline, err := minimumCallMemoryBaseline(*p, 1)
	if err != nil {
		t.Fatal(err)
	}
	write, err := worksetBytes(p.Heavy, 1)
	if err != nil {
		t.Fatal(err)
	}
	receipt, err := worksetBytes(p.Dynamic, 1)
	if err != nil {
		t.Fatal(err)
	}
	retained, err := transactionSyncRetainedBytes(write, receipt)
	if err != nil {
		t.Fatal(err)
	}
	p.BaselineBytes = baseline
	p.CapacityBytes = baseline + p.EvidenceBytes + retained + max(write, receipt) + p.FastBytes
}

func transactionSessionRoot(t *testing.T, r *Runtime) *CallReservation {
	t.Helper()
	root, decision, err := r.BeginCall(t.Context(), CallEntryTransactionSync, methods.MethodSendRawTransaction)
	if err != nil {
		t.Fatalf("session admission: %+v / %v", decision, err)
	}
	t.Cleanup(root.Release)
	return root
}

func transactionSessionAssertIdle(t *testing.T, r *Runtime) {
	t.Helper()
	residentAssertIdle(t, r, r.callPolicy.BaselineBytes+r.callPolicy.EvidenceBytes)
}

func transactionSessionBroadcast(t *testing.T, r *Runtime, root *CallReservation, ctx context.Context) *CallReservation {
	t.Helper()
	var child *CallReservation
	_, err := root.WithTransactionRound(ctx, CallEntryBroadcast, func(token *CallReservation) {
		child = token
		if _, err := r.consumeEntry(ctx, rpc.Request{Method: methods.MethodSendRawTransaction}, token, CallEntryBroadcast); err != nil {
			t.Fatal(err)
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	return child
}

func transactionSessionWait(t *testing.T, r *Runtime, root *CallReservation, ctx context.Context) {
	t.Helper()
	transactionSessionBroadcast(t, r, root, ctx)
	if err := r.beginTransactionWait(root); err != nil {
		t.Fatal(err)
	}
}

func transactionSessionConsumeReceipt(t *testing.T, r *Runtime, token *CallReservation, ctx context.Context) {
	t.Helper()
	release, err := token.AcquireProcessing(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	params := []any{transactionReceiptProbeHash}
	if _, err := token.CheckInput(methods.MethodGetTransactionReceipt, params); err != nil {
		t.Fatal(err)
	}
	if _, err := r.consumeCall(ctx, rpc.Request{Method: methods.MethodGetTransactionReceipt, Params: params}, token); err != nil {
		t.Fatal(err)
	}
}

func TestTransactionSessionSingleEntryFreshRoundsAndRootBoundary(t *testing.T) {
	p := transactionSessionPolicy(t)
	p.MaxCalls, p.MaxResidents = 1, 1
	transactionSessionReprice(t, &p)
	r := callMemoryRuntime(t, 1, &p)
	root := transactionSessionRoot(t, r)
	amount, retained := root.lease.requested, root.session.retained
	if got := r.CallMemoryUsage(); got.Entries != 1 || got.ReservedBytes != amount || got.ResidentReservedBytes != retained || got.TotalReservedBytes != p.CapacityBytes {
		t.Fatalf("primed exact accounting: %+v", got)
	}
	if _, err := root.CheckInput(methods.MethodSendRawTransaction, []any{[]byte{1}}); !errors.Is(err, errCallReservation) {
		t.Fatal("root became an input credential", err)
	}
	for _, kind := range []CallEntry{CallEntryBroadcast, CallEntryNativeRead} {
		if _, err := r.consumeEntry(t.Context(), rpc.Request{Method: root.method}, root, kind); !errors.Is(err, errCallReservation) {
			t.Fatal("root became a network credential", err)
		}
	}
	if err := r.beginTransactionWait(root); !errors.Is(err, errCallReservation) {
		t.Fatal("wait started before broadcast", err)
	}
	first := transactionSessionBroadcast(t, r, root, t.Context())
	if _, err := root.AwaitAdmission(t.Context()); !errors.Is(err, errCallReservation) {
		t.Fatal("root admission replay", err)
	}
	if err := r.beginTransactionWait(root); err != nil {
		t.Fatal(err)
	}
	if err := r.beginTransactionWait(root); !errors.Is(err, errCallReservation) {
		t.Fatal("wait replay", err)
	}
	var previous = first
	for range 3 {
		if got := r.CallMemoryUsage(); got.Entries != 1 || got.ReservedBytes != 0 || got.ResidentReservedBytes != retained {
			t.Fatalf("round interval lost root: %+v", got)
		}
		_, err := root.WithTransactionRound(t.Context(), CallEntryNativeRead, func(token *CallReservation) {
			if token == previous || token.lease != root.lease || token.lease.requested != amount || token.consumed || token.checked || token.entry != CallEntryNativeRead {
				t.Fatal("receipt reused an old ticket or changed its class")
			}
			if got := r.CallMemoryUsage(); got.Entries != 1 || got.ReservedBytes != amount {
				t.Fatalf("round added an entry or shortened A: %+v", got)
			}
			before := r.CallMemoryUsage()
			previous.Release()
			if after := r.CallMemoryUsage(); after != before {
				t.Fatal("stale Release changed the new round")
			}
			if _, err := previous.AcquireProcessing(t.Context()); !errors.Is(err, errCallReservation) {
				t.Fatal("stale processing token", err)
			}
			if _, err := previous.AwaitAdmission(t.Context()); !errors.Is(err, errCallReservation) {
				t.Fatal("stale admission token", err)
			}
			if _, err := previous.CheckInput(previous.method, []any{transactionReceiptProbeHash}); !errors.Is(err, errCallReservation) {
				t.Fatal("stale CheckInput revived token", err)
			}
			if _, err := r.consumeEntry(t.Context(), rpc.Request{Method: previous.method}, previous, previous.entry); !errors.Is(err, errCallReservation) {
				t.Fatal("stale network token", err)
			}
			copy := *token
			if _, err := copy.CheckInput(copy.method, []any{transactionReceiptProbeHash}); !errors.Is(err, errCallReservation) {
				t.Fatal("copied child acquired input authority", err)
			}
			copy.Release()
			if _, err := token.AwaitAdmission(t.Context()); !errors.Is(err, errCallReservation) {
				t.Fatal("child can reenter queue directly", err)
			}
			if _, err := root.WithTransactionRound(t.Context(), CallEntryNativeRead, func(*CallReservation) { t.Fatal("nested round ran") }); !errors.Is(err, errCallReservation) {
				t.Fatal("nested round admitted", err)
			}
			transactionSessionConsumeReceipt(t, r, token, t.Context())
			previous = token
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if _, err := root.WithTransactionRound(t.Context(), CallEntryBroadcast, func(*CallReservation) { t.Fatal("broadcast repeated") }); !errors.Is(err, errCallReservation) {
		t.Fatal("root rebroadcast", err)
	}
	root.Release()
	root.Release()
	transactionSessionAssertIdle(t, r)
}

func TestTransactionSessionDeclarationAndFixedReceiptProbe(t *testing.T) {
	for _, name := range []string{"exact", "capacity short", "no resident", "request short", "no items", "no dependency"} {
		t.Run(name, func(t *testing.T) {
			p := transactionSessionPolicy(t)
			p.Dynamic.Limits.Request.MaxBytes = 71
			p.Dynamic.Limits.Request.MaxItems = 1
			p.Dynamic.Limits.Request.MaxDepth = 1
			p.Dynamic.Limits.Request.MaxDependencies = 1
			switch name {
			case "no resident":
				p.MaxResidents = 0
			case "request short":
				p.Dynamic.Limits.Request.MaxBytes--
			case "no items":
				p.Dynamic.Limits.Request.MaxItems = 0
			case "no dependency":
				p.Dynamic.Limits.Request.MaxDependencies = 0
			}
			transactionSessionReprice(t, &p)
			if name == "capacity short" {
				p.CapacityBytes--
			}
			r := callMemoryRuntime(t, 1, &p)
			root, _, err := r.BeginCallEntry(t.Context(), CallEntryTransactionSync, methods.MethodSendRawTransaction)
			if err != nil {
				t.Fatal(err)
			}
			defer root.Release()
			if got := r.CallMemoryUsage(); got.ReservedBytes != 0 || got.ResidentReservedBytes != 0 || got.Entries != 1 {
				t.Fatalf("entry performed processing: %+v", got)
			}
			decision, err := root.AwaitAdmission(t.Context())
			if name == "exact" {
				if err != nil {
					t.Fatal("exact shared checker boundary", err)
				}
			} else if !errors.Is(err, rpc.ErrMemoryBudget) || decision.Adjudication.Reason != rpc.ReasonResourceLimit || root.session.ready {
				t.Fatalf("invalid fixed receipt shape/capacity passed: %+v / %v", decision, err)
			}
			if len(r.processing.(*processingGate).slots) != 0 {
				t.Fatal("fixed probe leaked D")
			}
			root.Release()
			transactionSessionAssertIdle(t, r)
		})
	}
}

func TestTransactionSessionUsesRegisteredReceiptWorksetAndCountsShells(t *testing.T) {
	p := transactionSessionPolicy(t)
	write, _ := worksetBytes(p.Heavy, 1)
	p.Small.FixedBytes = 2 * write
	p.Small.Limits.ResponseLimit++
	p.CapacityBytes += 30 * write
	r := callMemoryRuntime(t, 1, &p)
	plan := r.plans[methods.MethodGetTransactionReceipt]
	plan.Workload = adjudication.WorkloadSmall
	r.plans[methods.MethodGetTransactionReceipt] = plan
	root := transactionSessionRoot(t, r)
	read, _ := worksetBytes(p.Small, 1)
	retained, _ := transactionSyncRetainedBytes(write, read)
	if root.lease.requested != read || root.session.retained != retained || root.session.receiptLimits != p.Small.Limits {
		t.Fatal("session hardcoded Dynamic instead of the registered plan")
	}
	before, err := minimumCallMemoryBaseline(p, 1)
	if err != nil {
		t.Fatal(err)
	}
	p.MaxCalls++
	after, err := minimumCallMemoryBaseline(p, 1)
	want := uint64(unsafe.Sizeof(CallReservation{}) + unsafe.Sizeof(memoryLease{}) + unsafe.Sizeof(transactionSession{}) +
		unsafe.Sizeof(subscriptionResources{}) + unsafe.Sizeof(subscriptionSetup{}) + unsafe.Sizeof(AdapterSubscriptionSetup{}))
	if err != nil || after-before != want {
		t.Fatalf("pre-R call/session/subscription shells differ from B: delta=%d want=%d err=%v", after-before, want, err)
	}
	fixed := unsafe.Sizeof(CallReservation{}) + unsafe.Sizeof(transactionRound{}) + unsafe.Sizeof(ReceiptWait{}) + 3*unsafe.Sizeof(ReceiptAttempt{})
	if fixed >= 64<<10 {
		t.Fatalf("R fixed shell allowance no longer covers known sizes: %d", fixed)
	}
}

func TestTransactionSessionForeignCopiesAndUnconsumedBroadcast(t *testing.T) {
	p := transactionSessionPolicy(t)
	r := callMemoryRuntime(t, 1, &p)
	other := callMemoryRuntime(t, 1, &p)
	ordinary := callMemoryRuntime(t, 1, nil)
	root := transactionSessionRoot(t, r)
	copy := *root
	if _, err := copy.AwaitAdmission(t.Context()); !errors.Is(err, errCallReservation) {
		t.Fatal("copied root admitted", err)
	}
	if _, err := copy.WithTransactionRound(t.Context(), CallEntryBroadcast, func(*CallReservation) { t.Fatal("copied root callback") }); !errors.Is(err, errCallReservation) {
		t.Fatal("copied root gained round authority", err)
	}
	copy.Release()
	if root.lease.released || root.session.closing {
		t.Fatal("copied root release affected exact owner")
	}
	if _, err := root.WithTransactionRound(t.Context(), CallEntryBroadcast, func(token *CallReservation) {
		if _, err := other.consumeEntry(t.Context(), rpc.Request{Method: token.method}, token, CallEntryBroadcast); !errors.Is(err, errCallReservation) {
			t.Fatal("foreign runtime consumed child", err)
		}
		if _, err := token.WithTransactionRound(t.Context(), CallEntryNativeRead, func(*CallReservation) { t.Fatal("child opened round") }); !errors.Is(err, errCallReservation) {
			t.Fatal("child promoted to root", err)
		}
	}); err != nil {
		t.Fatal(err)
	}
	for _, target := range []*Runtime{r, other, ordinary} {
		if err := target.beginTransactionWait(root); !errors.Is(err, errCallReservation) {
			t.Fatal("unconsumed/foreign root entered wait", err)
		}
	}
	if err := r.beginTransactionWait(nil); !errors.Is(err, errCallReservation) {
		t.Fatal("controlled nil wait", err)
	}
	if err := ordinary.beginTransactionWait(nil); err != nil {
		t.Fatal("ordinary wait changed", err)
	}
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	called := false
	var nilRoot *CallReservation
	if _, err := nilRoot.WithTransactionRound(canceled, CallEntryNativeRead, func(token *CallReservation) {
		called = true
		if token != nil {
			t.Fatal("ordinary callback gained controlled token")
		}
	}); err != nil || !called {
		t.Fatal("ordinary round added cancellation/admission", err)
	}
	if _, err := root.WithTransactionRound(t.Context(), CallEntryNativeRead, nil); !errors.Is(err, errCallReservation) {
		t.Fatal("nil callback accepted", err)
	}
}

func TestTransactionSessionLaterRoundSharesFIFO(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := transactionSessionPolicy(t)
		r := callMemoryRuntime(t, 1, &p)
		root := transactionSessionRoot(t, r)
		transactionSessionWait(t, r, root, t.Context())
		amount := root.lease.requested
		held := memoryTestCall(t, r.callMemory, amount)
		defer held.Release()
		head := memoryAcquireAsync(t.Context(), r.callMemory, amount)
		synctest.Wait()
		entered, exit := make(chan struct{}, 1), make(chan struct{})
		done := make(chan error, 1)
		go func() {
			_, err := root.WithTransactionRound(t.Context(), CallEntryNativeRead, func(*CallReservation) { entered <- struct{}{}; <-exit })
			done <- err
		}()
		synctest.Wait()
		if got := r.CallMemoryUsage(); got.Waiters != 2 || got.Entries != 3 || root.lease.bytes != 0 || len(entered) != 0 {
			t.Fatalf("round did not share ordinary queue: %+v", got)
		}
		if _, err := root.WithTransactionRound(t.Context(), CallEntryNativeRead, func(*CallReservation) { t.Fatal("parallel round ran") }); !errors.Is(err, errCallReservation) {
			t.Fatal("pending round overwritten", err)
		}
		held.Release()
		synctest.Wait()
		first := memoryFairnessResult(t, head)
		if len(entered) != 0 || r.CallMemoryUsage().Waiters != 1 {
			t.Fatal("receipt round overtook existing FIFO head")
		}
		first.Release()
		synctest.Wait()
		if len(entered) != 1 || r.CallMemoryUsage().Entries != 1 || r.CallMemoryUsage().ReservedBytes != amount {
			t.Fatal("receipt round failed to advance on its original entry")
		}
		close(exit)
		synctest.Wait()
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		root.Release()
		transactionSessionAssertIdle(t, r)
	})
}

func TestTransactionSessionRoundFailureKeepsRetainedDelivery(t *testing.T) {
	for _, reason := range []string{"timeout", "deadline", "cancel", "close", "release"} {
		t.Run(reason, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				p := transactionSessionPolicy(t)
				p.WaitTimeout = 10 * time.Millisecond
				r := callMemoryRuntime(t, 1, &p)
				root := transactionSessionRoot(t, r)
				transactionSessionWait(t, r, root, t.Context())
				held := memoryTestCall(t, r.callMemory, root.lease.requested)
				defer held.Release()
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				if reason == "deadline" {
					var stop context.CancelFunc
					ctx, stop = context.WithTimeout(ctx, p.WaitTimeout)
					defer stop()
				}
				done := make(chan error, 1)
				go func() {
					_, err := root.WithTransactionRound(ctx, CallEntryNativeRead, func(*CallReservation) { panic("failed admission ran callback") })
					done <- err
				}()
				synctest.Wait()
				if r.CallMemoryUsage().Waiters != 1 {
					t.Fatal("round did not queue")
				}
				want := error(errMemoryWaitTimeout)
				switch reason {
				case "deadline", "timeout":
					time.Sleep(p.WaitTimeout)
					if reason == "deadline" {
						want = context.DeadlineExceeded
					}
				case "cancel":
					cancel()
					want = context.Canceled
				case "close":
					r.Close()
					want = pool.ErrClosed
				case "release":
					root.Release()
					want = errCallReservation
				}
				synctest.Wait()
				if err := <-done; !errors.Is(err, want) {
					t.Fatalf("wrong queued exit: %v, want %v", err, want)
				}
				got := r.CallMemoryUsage()
				if got.Waiters != 0 || root.session.current != nil || root.lease.bytes != 0 || got.ReservedBytes != held.bytes {
					t.Fatalf("failed round retained A/queue or refunded another owner: %+v", got)
				}
				if reason != "release" {
					if got.Entries != 2 || got.ResidentReservedBytes != root.session.retained || root.session.failed {
						t.Fatal("ordinary admission failure poisoned the retained root")
					}
					release, err := root.AcquireProcessing(context.WithoutCancel(ctx))
					if err != nil {
						t.Fatal("failed round cannot retain LastAttempt", err)
					}
					release()
				} else if got.Entries != 1 || got.ResidentReservedBytes != 0 {
					t.Fatal("released queued root did not finish cleanup")
				}
				held.Release()
				root.Release()
				transactionSessionAssertIdle(t, r)
			})
		})
	}
}

func TestTransactionSessionQueueFullAndInitialRelease(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := transactionSessionPolicy(t)
		p.MaxWaiters = 1
		transactionSessionReprice(t, &p)
		r := callMemoryRuntime(t, 1, &p)
		root := transactionSessionRoot(t, r)
		transactionSessionWait(t, r, root, t.Context())
		held := memoryTestCall(t, r.callMemory, root.lease.requested)
		defer held.Release()
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		head := memoryAcquireAsync(ctx, r.callMemory, root.lease.requested)
		synctest.Wait()
		if _, err := root.WithTransactionRound(t.Context(), CallEntryNativeRead, func(*CallReservation) { t.Fatal("full queue callback") }); !errors.Is(err, errMemoryWaitQueueFull) {
			t.Fatal("round ignored shared queue bound", err)
		}
		if root.session.current != nil || root.session.failed || root.lease.bytes != 0 {
			t.Fatal("full queue left a pending ticket")
		}
		cancel()
		synctest.Wait()
		if result := <-head; !errors.Is(result.err, context.Canceled) {
			t.Fatal(result.err)
		}
		root.Release()
		// Retain the other call while a new root acquires R and queues for A.
		root, _, err := r.BeginCallEntry(t.Context(), CallEntryTransactionSync, methods.MethodSendRawTransaction)
		if err != nil {
			t.Fatal(err)
		}
		defer root.Release()
		done := make(chan error, 1)
		go func() { _, err := root.AwaitAdmission(t.Context()); done <- err }()
		synctest.Wait()
		if got := r.CallMemoryUsage(); got.Waiters != 1 || got.ResidentReservedBytes == 0 || root.lease.bytes != 0 {
			t.Fatalf("initial owner did not retain R through A queue: %+v", got)
		}
		root.Release()
		synctest.Wait()
		if err := <-done; !errors.Is(err, errCallReservation) {
			t.Fatal("initial root release did not revoke pending admission", err)
		}
		if got := r.CallMemoryUsage(); got.Entries != 1 || got.ResidentReservedBytes != 0 || got.ReservedBytes != held.bytes || got.Waiters != 0 {
			t.Fatalf("initial cleanup refunded a different owner: %+v", got)
		}
		held.Release()
		transactionSessionAssertIdle(t, r)
	})
}

func TestTransactionSessionKeepsMaximumFastClassAcrossRounds(t *testing.T) {
	for _, largerReceipt := range []bool{false, true} {
		name := "write is largest"
		if largerReceipt {
			name = "receipt is largest"
		}
		t.Run(name, func(t *testing.T) {
			p := transactionSessionPolicy(t)
			write, _ := worksetBytes(p.Heavy, 1)
			if largerReceipt {
				p.Dynamic.FixedBytes = 2 * write
			}
			receipt, _ := worksetBytes(p.Dynamic, 1)
			fastAmount := min(write, receipt)
			p.FastMaxBytes, p.FastBytes = fastAmount, fastAmount
			p.FastEntries, p.FastWaiters = 2, 2
			transactionSessionReprice(t, &p)
			r := callMemoryRuntime(t, 1, &p)
			root := transactionSessionRoot(t, r)
			amount := root.lease.requested
			if amount <= fastAmount || r.callMemory.fastEntries != 0 {
				t.Fatal("fixture did not straddle the fast threshold")
			}
			transactionSessionWait(t, r, root, t.Context())
			fast := memoryTestCall(t, r.callMemory, fastAmount)
			defer fast.Release()
			for range 3 {
				if _, err := root.WithTransactionRound(t.Context(), CallEntryNativeRead, func(token *CallReservation) {
					if token.lease.requested != amount || token.lease.bytes != amount || r.callMemory.fastEntries != 1 || r.callMemory.fastUsed != fastAmount {
						t.Fatal("round changed root class or consumed fast reserve")
					}
					transactionSessionConsumeReceipt(t, r, token, t.Context())
				}); err != nil {
					t.Fatal(err)
				}
				if r.callMemory.fastEntries != 1 || r.callMemory.fastUsed != fastAmount {
					t.Fatal("round refund changed another class")
				}
			}
			root.Release()
			fast.Release()
			transactionSessionAssertIdle(t, r)
		})
	}
}
