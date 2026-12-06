package client

import (
	"context"
	"errors"
	"math/big"
	"testing"
	"time"

	"github.com/codermaybe/ethguard/ethapi"
	"github.com/codermaybe/ethguard/internal/client/adapterbridge"
	"github.com/codermaybe/ethguard/internal/rpccall/methods"
	"github.com/codermaybe/ethguard/internal/rpccall/sourcecapture"
	"github.com/codermaybe/ethguard/internal/runtime"
	"github.com/codermaybe/ethguard/rpc"
	"github.com/codermaybe/ethguard/rpctest"
)

func adapterTestClient(t *testing.T) (*Client, *rpctest.Node) {
	t.Helper()
	node := rpctest.NewNode(1)
	t.Cleanup(node.Close)
	p := nativeMemoryPolicy(1)
	p.CapacityBytes, p.BaselineBytes, p.MaxCalls = 1<<32, 1<<20, 1
	p.EvidenceBytes, _ = sourcecapture.ControlledWorksetBytesForGenerations(sourcecapture.Config{BudgetBytes: clientEvidenceLimit}, 4)
	c, err := openWithCallMemory(Config{ChainID: 1, Endpoints: []string{node.URL()}}, p)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)
	return c, node
}

func adapterChainIDDeclaration() adapterbridge.Declaration {
	return adapterbridge.Declaration{Kind: adapterbridge.NativeRead, Method: methods.MethodChainID, Output: adapterbridge.Identity}
}

func adapterPrepare(scope adapterbridge.Scope) error {
	return scope.Prepare(func(adapterbridge.InputLimits) error { return nil }, func() error { return nil })
}

func adapterAssertProcessingHeld(t *testing.T, reservation *runtime.CallReservation) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	release, err := reservation.AcquireProcessing(ctx)
	if release != nil {
		release()
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("library callback did not hold sole D: %v", err)
	}
}

func TestAdapterOperationOrdinaryAndPreNativeErrorsDoNotBindCapture(t *testing.T) {
	ordinary, err := Open(Config{ChainID: 1, Endpoints: []string{"http://ordinary.invalid"}})
	if err != nil {
		t.Fatal(err)
	}
	defer ordinary.Close()
	called := false
	out := ordinary.TryAdapterOperation(t.Context(), adapterChainIDDeclaration(), func(context.Context, *Client, adapterbridge.Scope) error { called = true; return nil }, func(context.Context, CallResult, adapterbridge.Outcome) { called = true })
	if out.Handled || called {
		t.Fatal("ordinary bridge performed work")
	}
	for _, phase := range []string{"nil work", "shape", "from", "canceled before native"} {
		t.Run(phase, func(t *testing.T) {
			c, node := adapterTestClient(t)
			ctx, capture := evidenceContext(t, t.Context())
			callCtx, cancel := context.WithCancel(ctx)
			defer cancel()
			failure := errors.New("adapter preparation")
			var work func(context.Context, *Client, adapterbridge.Scope) error
			if phase != "nil work" {
				work = func(ctx context.Context, view *Client, scope adapterbridge.Scope) error {
					err := scope.Prepare(func(limits adapterbridge.InputLimits) error {
						if limits != (adapterbridge.InputLimits{}) {
							t.Fatal("no-param root consumed input allowance")
						}
						if phase == "shape" {
							return failure
						}
						return nil
					}, func() error {
						if phase == "canceled before native" {
							cancel()
							return nil
						}
						return failure
					})
					if err != nil {
						return err
					}
					_, _, err = view.ChainID(ctx)
					return err
				}
			}
			out := c.TryAdapterOperation(callCtx, adapterChainIDDeclaration(), work, nil)
			if !out.Handled || out.NativeStarted || out.CoreErr != nil || out.AdapterErr == nil || len(node.Calls()) != 0 {
				t.Fatalf("pre-native failure changed native state: %+v", out)
			}
			if _, ok, err := capture.Result(); ok || err != nil {
				t.Fatal("pre-native failure bound capture")
			}
			if _, _, err := c.ChainID(ctx); err != nil {
				t.Fatal("capture could not be used after adapter rejection", err)
			}
			if _, ok, err := capture.Result(); !ok || err != nil {
				t.Fatal("capture was consumed by adapter-only failure")
			}
			assertEvidenceIdle(t, c)
		})
	}
}

func TestAdapterOperationExactViewSingleNativeAndRejectedSideEntrypoints(t *testing.T) {
	c, node := adapterTestClient(t)
	ctx, capture := WithResult(t.Context())
	var saved *Client
	var savedScope adapterbridge.Scope
	out := c.TryAdapterOperation(ctx, adapterChainIDDeclaration(), func(opCtx context.Context, view *Client, scope adapterbridge.Scope) error {
		saved, savedScope = view, scope
		if view.owner != c.owner {
			t.Fatal("view copied lifecycle owner")
		}
		if _, _, err := view.ChainID(opCtx); !errors.Is(err, rpc.ErrInvalidRequest) {
			t.Fatal("native entered before shape")
		}
		if err := scope.Prepare(func(adapterbridge.InputLimits) error {
			adapterAssertProcessingHeld(t, view.adapter.e.reservation)
			if _, _, err := view.ChainID(opCtx); !errors.Is(err, rpc.ErrInvalidRequest) {
				t.Fatal("native reentered preparation")
			}
			return nil
		}, func() error { return nil }); err != nil {
			return err
		}
		copy := *view
		if _, _, err := copy.ChainID(opCtx); !errors.Is(err, rpc.ErrInvalidRequest) {
			t.Fatal("copy consumed view")
		}
		if _, _, err := view.HeaderByNumber(opCtx, nil); !errors.Is(err, rpc.ErrInvalidRequest) {
			t.Fatal("wrong native result type consumed view")
		}
		if _, err := view.Sample(opCtx, "debug_wrong"); !errors.Is(err, rpc.ErrInvalidRequest) {
			t.Fatal("Sample bypassed view")
		}
		if _, err := view.SubscribeNewHead(opCtx); !errors.Is(err, rpc.ErrInvalidRequest) {
			t.Fatal("Head bypassed view")
		}
		if _, err := view.SubscribeFilterLogs(opCtx, ethapi.FilterQuery{}); !errors.Is(err, rpc.ErrInvalidRequest) {
			t.Fatal("Logs bypassed view")
		}
		if _, err := view.SubscribeTransactionReceipts(opCtx, nil); !errors.Is(err, rpc.ErrInvalidRequest) {
			t.Fatal("Receipts bypassed view")
		}
		value, _, err := view.ChainID(opCtx)
		if err != nil || value.Int64() != 1 {
			t.Fatalf("native did not use original entry: %v", err)
		}
		if _, ok, _ := capture.Result(); ok {
			t.Fatal("native published before conversion")
		}
		if _, _, err := view.ChainID(opCtx); !errors.Is(err, rpc.ErrInvalidRequest) {
			t.Fatal("view invoked native twice")
		}
		return scope.Finish(func() error {
			adapterAssertProcessingHeld(t, view.adapter.e.reservation)
			if err := scope.Finish(func() error { return nil }); !errors.Is(err, rpc.ErrInvalidRequest) {
				t.Fatal("Finish reentered")
			}
			return nil
		})
	}, nil)
	if out.CoreErr != nil || out.AdapterErr != nil || !out.NativeStarted {
		t.Fatalf("complete bridge failed: %+v", out)
	}
	if _, ok, err := capture.Result(); !ok || err != nil {
		t.Fatal("native never published")
	}
	before := len(node.Calls())
	if _, _, err := saved.ChainID(ctx); !errors.Is(err, rpc.ErrInvalidRequest) {
		t.Fatal("stale view was revived")
	}
	if err := adapterPrepare(savedScope); !errors.Is(err, rpc.ErrInvalidRequest) || len(node.Calls()) != before {
		t.Fatal("stale scope was revived")
	}
	header := adapterbridge.Declaration{Kind: adapterbridge.NativeRead, Method: methods.MethodGetBlockByNumber, Output: adapterbridge.Header}
	stop := errors.New("same-method output check complete")
	out = c.TryAdapterOperation(t.Context(), header, func(opCtx context.Context, view *Client, scope adapterbridge.Scope) error {
		if err := adapterPrepare(scope); err != nil {
			return err
		}
		if _, _, err := view.BlockByNumber(opCtx, nil); !errors.Is(err, rpc.ErrInvalidRequest) {
			t.Fatal("same RPC with another native output consumed view")
		}
		return stop
	}, nil)
	if out.NativeStarted || !errors.Is(out.AdapterErr, stop) || len(node.Calls()) != before {
		t.Fatal("same-method output rejection started native work")
	}
	assertEvidenceIdle(t, c)
}

func TestAdapterOperationToErrorFinalCancellationAndIndependentAudit(t *testing.T) {
	for _, cancelAtFinish := range []bool{false, true} {
		t.Run(map[bool]string{false: "conversion", true: "cancellation"}[cancelAtFinish], func(t *testing.T) {
			c, _ := adapterTestClient(t)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			ctx, capture := evidenceContext(t, ctx)
			conversion := errors.New("ToGeth failed")
			var native CallResult
			observed := false
			out := c.TryAdapterOperation(ctx, adapterChainIDDeclaration(), func(opCtx context.Context, view *Client, scope adapterbridge.Scope) error {
				if err := adapterPrepare(scope); err != nil {
					return err
				}
				var err error
				_, native, err = view.ChainID(opCtx)
				if err != nil {
					return err
				}
				return scope.Finish(func() error {
					if cancelAtFinish {
						cancel()
					}
					return conversion
				})
			}, func(_ context.Context, audit CallResult, outcome adapterbridge.Outcome) {
				observed = true
				if c.runtime.CallMemoryUsage().Entries != 1 || c.runtime.CallMemoryUsage().EvidenceReservedBytes == 0 {
					t.Fatal("audit ran after ownership release")
				}
				captured := evidenceCapture(t, capture)
				if !errors.Is(outcome.AdapterErr, conversion) || !errors.Is(audit.Err, outcome.CoreErr) || !errors.Is(captured.Err, outcome.CoreErr) {
					t.Fatal("adapter error replaced native conclusion")
				}
				if audit.Decision == nil || audit.Decision == native.Decision || audit.SourceEvidence == nil || audit.SourceEvidence == captured.SourceEvidence {
					t.Fatal("audit snapshot aliases native")
				}
				audit.SourceEvidence.Raw[0].Value[0] = '!'
				if evidenceCapture(t, capture).SourceEvidence.Raw[0].Value[0] == '!' {
					t.Fatal("audit corrupts capture material")
				}
			})
			if !observed || !errors.Is(out.AdapterErr, conversion) || cancelAtFinish != errors.Is(out.CoreErr, context.Canceled) {
				t.Fatalf("final outcome: %+v", out)
			}
			if !cancelAtFinish && native.Err != nil {
				t.Fatal("conversion rewrote native")
			}
			assertEvidenceIdle(t, c)
		})
	}
}

func TestAdapterOperationObserverCloseAfterPublicationOutsideD(t *testing.T) {
	c, _ := adapterTestClient(t)
	ctx, capture := WithResult(t.Context())
	var view *Client
	out := c.TryAdapterOperation(ctx, adapterChainIDDeclaration(), func(opCtx context.Context, scoped *Client, scope adapterbridge.Scope) error {
		view = scoped
		if err := adapterPrepare(scope); err != nil {
			return err
		}
		if _, _, err := scoped.ChainID(opCtx); err != nil {
			return err
		}
		return scope.Finish(func() error { return nil })
	}, func(context.Context, CallResult, adapterbridge.Outcome) {
		release, err := view.adapter.e.reservation.AcquireProcessing(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		release()
		if _, ok, _ := capture.Result(); !ok {
			t.Fatal("observer before publication")
		}
		c.Close()
		if c.runtime.CallMemoryUsage().Entries != 1 {
			t.Fatal("Close refunded active observer")
		}
		panic("isolated observer")
	})
	if out.CoreErr != nil || out.AdapterErr != nil {
		t.Fatalf("observer Close changed committed outcome: %+v", out)
	}
	assertEvidenceIdle(t, c)
}

func TestAdapterOperationEscapedProcessingAndPanicDoNotRefundEarly(t *testing.T) {
	c, _ := adapterTestClient(t)
	entered, finish, exited := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	out := c.TryAdapterOperation(t.Context(), adapterChainIDDeclaration(), func(_ context.Context, _ *Client, scope adapterbridge.Scope) error {
		go func() {
			exited <- scope.Prepare(func(adapterbridge.InputLimits) error { close(entered); <-finish; return nil }, func() error { return nil })
		}()
		<-entered
		return nil // invalid escaped callback: sealing must not refund its actual work
	}, nil)
	if !errors.Is(out.AdapterErr, rpc.ErrInvalidRequest) || c.runtime.CallMemoryUsage().Entries != 1 {
		t.Fatal("escaped work refunded before exit")
	}
	close(finish)
	if err := <-exited; !errors.Is(err, rpc.ErrInvalidRequest) {
		t.Fatal("sealed preparation became ready", err)
	}
	assertEvidenceIdle(t, c)
	ctx, capture := WithResult(t.Context())
	func() {
		defer func() {
			if recover() == nil {
				t.Error("native panic did not propagate")
			}
		}()
		c.TryAdapterOperation(ctx, adapterChainIDDeclaration(), func(opCtx context.Context, view *Client, scope adapterbridge.Scope) error {
			if err := adapterPrepare(scope); err != nil {
				return err
			}
			_, _, _ = executeOperation(view, opCtx, runtime.CallEntryNativeRead, methods.MethodChainID, func(*execution) (*big.Int, CallResult, error) { panic("native") })
			return nil
		}, nil)
	}()
	if _, ok, err := capture.Result(); ok || !errors.Is(err, ErrCaptureAborted) {
		t.Fatal("panic left capture running", err)
	}
	assertEvidenceIdle(t, c)
}

func TestAdapterOperationSyncLibraryTokenFirstRoundAndRetainedTail(t *testing.T) {
	for _, holdOtherRoot := range []bool{false, true} {
		t.Run(map[bool]string{false: "single entry", true: "shared processing gate"}[holdOtherRoot], func(t *testing.T) {
			raw, hash := clientWriteTransaction(t)
			nodes := clientRawNodes(t, 3)
			clientSyncScript(t, nodes, hash, 1)
			p, _, _ := clientSyncMemoryPolicy(t, 3, false)
			p.CapacityBytes = 1 << 38
			if holdOtherRoot {
				p.MaxCalls = 2
			}
			c := clientRawOpen(t, nodes, p, nil)
			var other *runtime.CallReservation
			if holdOtherRoot {
				var err error
				other, _, err = c.runtime.BeginCallEntry(t.Context(), runtime.CallEntryNativeRead, methods.MethodChainID)
				if err != nil {
					t.Fatal(err)
				}
				defer other.Release()
				if _, err := other.AwaitAdmission(t.Context()); err != nil {
					t.Fatal(err)
				}
			}
			decl := adapterbridge.Declaration{Kind: adapterbridge.TransactionSync, Method: methods.MethodSendRawTransaction, Output: adapterbridge.Receipt, LibraryBinary: true}
			encodes := 0
			var token adapterbridge.BinaryTransaction
			var view *Client
			out := c.TryAdapterOperation(t.Context(), decl, func(opCtx context.Context, scoped *Client, scope adapterbridge.Scope) error {
				view = scoped
				if err := scope.Prepare(func(adapterbridge.InputLimits) error { return nil }, func() error {
					var err error
					token, err = scope.LibraryBinary(func() ([]byte, error) {
						encodes++
						wantEntries := 1
						if other != nil {
							wantEntries++
							adapterAssertProcessingHeld(t, other)
						}
						if got := c.runtime.CallMemoryUsage(); got.ReservedBytes == 0 || got.ResidentReservedBytes == 0 || got.Entries != wantEntries {
							t.Fatal("encoding outside first child ownership")
						}
						copied := *token.(*adapterBinary)
						if _, err := view.adapter.e.encodeTransaction(&copied, nil); !errors.Is(err, rpc.ErrInvalidRequest) {
							t.Fatal("copied library token encoded")
						}
						foreign := &execution{client: c}
						if _, err := foreign.encodeTransaction(token, nil); !errors.Is(err, rpc.ErrInvalidRequest) {
							t.Fatal("foreign owner encoded library token")
						}
						if _, err := view.adapter.e.encodeTransaction(token, nil); !errors.Is(err, rpc.ErrInvalidRequest) {
							t.Fatal("library token replayed during encoding")
						}
						if other != nil {
							other.Release()
						}
						return raw, nil
					})
					return err
				}); err != nil {
					return err
				}
				if _, err := token.MarshalBinary(); !errors.Is(err, rpc.ErrInvalidRequest) {
					t.Fatal("token allowed direct library execution")
				}
				receipt, result, err := scoped.SendTransactionSync(opCtx, token, nil)
				if err != nil || receipt == nil || result.ReceiptWait.LastAttempt.Sequence != 2 {
					t.Fatalf("Sync bridge did not poll: %v", err)
				}
				if view.adapter.binary.encode != nil || encodes != 1 {
					t.Fatal("first round retained encoder or invoked twice")
				}
				return scope.Finish(func() error {
					if usage := c.runtime.CallMemoryUsage(); usage.ReservedBytes != 0 || usage.ResidentReservedBytes == 0 || usage.Entries != 1 {
						t.Fatal("tail did not use retained root")
					}
					adapterAssertProcessingHeld(t, view.adapter.e.reservation)
					return nil
				})
			}, nil)
			if out.CoreErr != nil || out.AdapterErr != nil || encodes != 1 {
				t.Fatalf("Sync outcome: %+v", out)
			}
			if _, err := token.MarshalBinary(); !errors.Is(err, rpc.ErrInvalidRequest) {
				t.Fatal("stale token revived")
			}
			assertEvidenceIdle(t, c)
		})
	}
}
