package runtime

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"

	"github.com/codermaybe/ethguard/internal/rpccall/methods"
	"github.com/codermaybe/ethguard/rpc"
)

func TestTransactionSessionChildReleaseRevokesWithoutRefundingCallback(t *testing.T) {
	for _, consume := range []bool{false, true} {
		name := "before consume"
		if consume {
			name = "after consume"
		}
		t.Run(name, func(t *testing.T) {
			p := transactionSessionPolicy(t)
			r := callMemoryRuntime(t, 1, &p)
			root := transactionSessionRoot(t, r)
			_, err := root.WithTransactionRound(t.Context(), CallEntryBroadcast, func(token *CallReservation) {
				if consume {
					if _, err := r.consumeEntry(t.Context(), rpc.Request{Method: token.method}, token, CallEntryBroadcast); err != nil {
						t.Fatal(err)
					}
				}
				before := r.CallMemoryUsage()
				token.Release()
				token.Release()
				if r.CallMemoryUsage() != before {
					t.Fatal("child Release refunded an active callback")
				}
				if _, err := token.AcquireProcessing(t.Context()); !errors.Is(err, errCallReservation) {
					t.Fatal("released child borrowed D", err)
				}
				if _, err := token.CheckInput(token.method, []any{[]byte{1}}); !errors.Is(err, errCallReservation) {
					t.Fatal("released child inspected input", err)
				}
				if _, err := r.consumeEntry(t.Context(), rpc.Request{Method: token.method}, token, CallEntryBroadcast); !errors.Is(err, errCallReservation) {
					t.Fatal("released child consumed", err)
				}
				if _, err := root.WithTransactionRound(t.Context(), CallEntryBroadcast, func(*CallReservation) { t.Fatal("early release opened a second round") }); !errors.Is(err, errCallReservation) {
					t.Fatal("early release cleared current", err)
				}
			})
			if err != nil {
				t.Fatal(err)
			}
			if root.lease.bytes != 0 || r.CallMemoryUsage().Entries != 1 || root.session.broadcastFinished != consume {
				t.Fatal("finish failed to retire exactly one round")
			}
			waitErr := r.beginTransactionWait(root)
			if consume && waitErr != nil || !consume && !errors.Is(waitErr, errCallReservation) {
				t.Fatal("wait authority did not follow actual broadcast consumption", waitErr)
			}
			root.Release()
			transactionSessionAssertIdle(t, r)
		})
	}
}

func TestTransactionSessionRootReleaseAndCloseRespectActiveCallback(t *testing.T) {
	for _, releaseRoot := range []bool{false, true} {
		name := "close"
		if releaseRoot {
			name = "root release"
		}
		t.Run(name, func(t *testing.T) {
			p := transactionSessionPolicy(t)
			r := callMemoryRuntime(t, 1, &p)
			root := transactionSessionRoot(t, r)
			_, err := root.WithTransactionRound(t.Context(), CallEntryBroadcast, func(token *CallReservation) {
				if _, err := r.consumeEntry(t.Context(), rpc.Request{Method: token.method}, token, CallEntryBroadcast); err != nil {
					t.Fatal(err)
				}
				before := r.CallMemoryUsage()
				if releaseRoot {
					root.Release()
				} else {
					r.Close()
				}
				got := r.CallMemoryUsage()
				if got.ReservedBytes != before.ReservedBytes || got.Entries != before.Entries || got.ResidentReservedBytes != before.ResidentReservedBytes {
					t.Fatal("closing owner refunded live callback")
				}
			})
			if releaseRoot {
				if !errors.Is(err, errCallReservation) {
					t.Fatal("released root appeared live", err)
				}
				transactionSessionAssertIdle(t, r)
			} else {
				if err != nil || root.lease.bytes != 0 || r.CallMemoryUsage().ResidentReservedBytes == 0 || !root.session.broadcastFinished {
					t.Fatal("Close erased formed broadcast ownership", err)
				}
				release, err := root.AcquireProcessing(context.WithoutCancel(t.Context()))
				if err != nil {
					t.Fatal("closed owner lost fact delivery", err)
				}
				release()
				root.Release()
				transactionSessionAssertIdle(t, r)
			}
		})
	}
}

func TestTransactionSessionPanicAndEscapedProcessingBorrow(t *testing.T) {
	t.Run("panic unwinds processing before A", func(t *testing.T) {
		p := transactionSessionPolicy(t)
		r := callMemoryRuntime(t, 1, &p)
		root := transactionSessionRoot(t, r)
		sentinel := &struct{}{}
		func() {
			defer func() {
				if got := recover(); got != sentinel {
					t.Fatalf("panic changed: %v", got)
				}
			}()
			_, _ = root.WithTransactionRound(t.Context(), CallEntryBroadcast, func(token *CallReservation) {
				release, err := token.AcquireProcessing(t.Context())
				if err != nil {
					t.Fatal(err)
				}
				defer release()
				panic(sentinel)
			})
		}()
		if root.lease.bytes != 0 || root.session.current != nil || len(r.processing.(*processingGate).slots) != 0 {
			t.Fatal("panic leaked round A/current/D")
		}
		root.Release()
		transactionSessionAssertIdle(t, r)
	})
	t.Run("escaped borrow reports without waiting", func(t *testing.T) {
		p := transactionSessionPolicy(t)
		r := callMemoryRuntime(t, 1, &p)
		root := transactionSessionRoot(t, r)
		var release func()
		_, err := root.WithTransactionRound(t.Context(), CallEntryBroadcast, func(token *CallReservation) {
			var err error
			release, err = token.AcquireProcessing(t.Context())
			if err != nil {
				t.Fatal(err)
			}
		})
		// This direct return, before release, is the nonblocking contract. No
		// timeout or goroutine hides a finish waiting for an abandoned borrow.
		if !errors.Is(err, errCallReservation) || release == nil {
			t.Fatal("escaped D was not reported immediately", err)
		}
		got := r.CallMemoryUsage()
		if got.ReservedBytes != root.lease.requested || got.Entries != 1 || got.ResidentReservedBytes == 0 || !root.session.failed || root.session.current == nil {
			t.Fatalf("escaped D became unaccounted: %+v", got)
		}
		if _, err := root.WithTransactionRound(t.Context(), CallEntryNativeRead, func(*CallReservation) { t.Fatal("draining opened next round") }); !errors.Is(err, errCallReservation) {
			t.Fatal("draining root accepted next round", err)
		}
		root.Release()
		if r.CallMemoryUsage() != got {
			t.Fatal("root Release refunded escaped D")
		}
		release()
		release()
		if len(r.processing.(*processingGate).slots) != 0 {
			t.Fatal("escaped D did not actually release")
		}
		transactionSessionAssertIdle(t, r)
	})
}

func TestTransactionSessionIdleRootProcessingOwnsRUntilRealRelease(t *testing.T) {
	p := transactionSessionPolicy(t)
	r := callMemoryRuntime(t, 1, &p)
	root := transactionSessionRoot(t, r)
	transactionSessionBroadcast(t, r, root, t.Context())
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	r.Close()
	release, err := root.AcquireProcessing(context.WithoutCancel(ctx))
	if err != nil {
		t.Fatal("idle cancelled root cannot deliver", err)
	}
	if err := r.beginTransactionWait(root); !errors.Is(err, errCallReservation) {
		t.Fatal("root D allowed overlapping wait/round", err)
	}
	copy := *root
	if _, err := copy.AcquireProcessing(context.WithoutCancel(ctx)); !errors.Is(err, errCallReservation) {
		t.Fatal("copied root could borrow resident D", err)
	}
	root.Release()
	got := r.CallMemoryUsage()
	if got.ReservedBytes != 0 || got.ResidentReservedBytes == 0 || got.Entries != 1 || len(r.processing.(*processingGate).slots) != 1 {
		t.Fatalf("idle D lost R before release: %+v", got)
	}
	release()
	release()
	if len(r.processing.(*processingGate).slots) != 0 {
		t.Fatal("idle root slot leaked")
	}
	transactionSessionAssertIdle(t, r)
	if _, err := root.AcquireProcessing(context.WithoutCancel(ctx)); !errors.Is(err, errCallReservation) {
		t.Fatal("released root regained R processing", err)
	}
}

func TestTransactionSessionRefundFollowsUnderlyingSlotRelease(t *testing.T) {
	p := transactionSessionPolicy(t)
	r := callMemoryRuntime(t, 1, &p)
	root := transactionSessionRoot(t, r)
	returned := false
	r.processing = processingGateFunc(func(context.Context) (func(), error) {
		return func() {
			got := r.CallMemoryUsage()
			if got.Entries != 1 || got.ReservedBytes == 0 || got.ResidentReservedBytes == 0 {
				t.Fatal("ledger refunded before underlying slot release")
			}
			returned = true
		}, nil
	})
	var release func()
	_, err := root.WithTransactionRound(t.Context(), CallEntryBroadcast, func(token *CallReservation) {
		var err error
		release, err = token.AcquireProcessing(t.Context())
		if err != nil {
			t.Fatal(err)
		}
	})
	if !errors.Is(err, errCallReservation) {
		t.Fatal(err)
	}
	root.Release()
	release()
	if !returned {
		t.Fatal("underlying release was skipped")
	}
	transactionSessionAssertIdle(t, r)
}

func TestTransactionSessionStaleProcessingWaiterCannotEnterNextRound(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := transactionSessionPolicy(t)
		r := callMemoryRuntime(t, 1, &p)
		root := transactionSessionRoot(t, r)
		gate := r.processing.(*processingGate)
		held, err := gate.Acquire(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		defer held()
		done := make(chan error, 1)
		var stale *CallReservation
		_, err = root.WithTransactionRound(t.Context(), CallEntryBroadcast, func(token *CallReservation) {
			stale = token
			if _, err := r.consumeEntry(t.Context(), rpc.Request{Method: token.method}, token, CallEntryBroadcast); err != nil {
				t.Fatal(err)
			}
			go func() {
				release, err := token.AcquireProcessing(t.Context())
				if release != nil {
					release()
				}
				done <- err
			}()
			synctest.Wait()
		})
		if err != nil || root.lease.bytes != 0 {
			t.Fatal("pure gate waiter was treated as an issued borrow", err)
		}
		if err := r.beginTransactionWait(root); err != nil {
			t.Fatal(err)
		}
		_, err = root.WithTransactionRound(t.Context(), CallEntryNativeRead, func(token *CallReservation) {
			held()
			synctest.Wait()
			if err := <-done; !errors.Is(err, errCallReservation) {
				t.Fatal("stale gate waiter acquired new round authority", err)
			}
			if len(gate.slots) != 0 {
				t.Fatal("stale waiter failed to return its transient slot")
			}
			before := r.CallMemoryUsage()
			stale.Release()
			if r.CallMemoryUsage() != before {
				t.Fatal("stale waiter token refunded current A")
			}
			transactionSessionConsumeReceipt(t, r, token, t.Context())
		})
		if err != nil {
			t.Fatal(err)
		}
		root.Release()
		transactionSessionAssertIdle(t, r)
	})
}

func TestTransactionSessionInitialDWaitKeepsActualOwnership(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := transactionSessionPolicy(t)
		r := callMemoryRuntime(t, 1, &p)
		gate := r.processing.(*processingGate)
		held, err := gate.Acquire(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		defer held()
		root, _, err := r.BeginCallEntry(t.Context(), CallEntryTransactionSync, methods.MethodSendRawTransaction)
		if err != nil {
			t.Fatal(err)
		}
		defer root.Release()
		done := make(chan error, 1)
		go func() { _, err := root.AwaitAdmission(t.Context()); done <- err }()
		synctest.Wait()
		before := r.CallMemoryUsage()
		if before.ReservedBytes != root.lease.requested || before.ResidentReservedBytes == 0 || !root.session.initialActive {
			t.Fatal("initial D wait lacks full root ownership")
		}
		root.Release()
		if r.CallMemoryUsage() != before {
			t.Fatal("initial Release refunded a live phase")
		}
		held()
		synctest.Wait()
		if err := <-done; !errors.Is(err, errCallReservation) {
			t.Fatal("released initial phase appeared admitted", err)
		}
		transactionSessionAssertIdle(t, r)
		if len(gate.slots) != 0 {
			t.Fatal("initial probe leaked its slot")
		}
	})
}
