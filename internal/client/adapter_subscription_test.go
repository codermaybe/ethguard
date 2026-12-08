package client

import (
	"context"
	"errors"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/codermaybe/ethguard/ethapi"
	"github.com/codermaybe/ethguard/internal/client/adapterbridge"
	"github.com/codermaybe/ethguard/internal/runtime"
	sub "github.com/codermaybe/ethguard/internal/subscription"
	"github.com/codermaybe/ethguard/internal/subscription/bridge"
	"github.com/codermaybe/ethguard/rpc"
)

type adapterTestSubscriptionOwner struct {
	stop, done         chan struct{}
	stopOnce, doneOnce sync.Once
}

func newAdapterTestSubscriptionOwner() *adapterTestSubscriptionOwner {
	return &adapterTestSubscriptionOwner{stop: make(chan struct{}), done: make(chan struct{})}
}
func (o *adapterTestSubscriptionOwner) Stop()                 { o.stopOnce.Do(func() { close(o.stop) }) }
func (o *adapterTestSubscriptionOwner) Done() <-chan struct{} { return o.done }
func (o *adapterTestSubscriptionOwner) Complete()             { o.doneOnce.Do(func() { close(o.done) }) }

func adapterSubscriptionClient(t *testing.T, change func(*runtime.CallMemoryPolicy)) *Client {
	t.Helper()
	header, _ := nativeMemoryHeader(t)
	endpoint, _ := clientHeadMemoryPeer(t, "wss", header)
	policy := nativeMemoryPolicy(1)
	policy.CapacityBytes, policy.BaselineBytes, policy.MaxResidents = 8<<30, 1<<20, 8
	policy.MaxCalls, policy.ProcessingSlots = 1, 1
	plan, err := runtime.DefaultMemoryPlan(runtime.MemoryTopology{Members: 1, DuplexMembers: 1})
	if err != nil {
		t.Fatal(err)
	}
	policy.Small.Limits = plan.Policy.Small.Limits
	policy.Duplex = runtime.DuplexMemoryPolicy{ReadLimit: 2 << 20, MessageTimeout: time.Second, PendingMessages: 8, PendingBytes: 2 << 20, ResidentBytes: 16 << 20}
	if change != nil {
		change(policy)
	}
	c, err := openWithCallMemory(Config{ChainID: 1, Endpoints: []string{endpoint}}, policy)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)
	return c
}

func prepareAdapterSubscription(scope adapterbridge.SubscriptionScope) error {
	return scope.Prepare(func(adapterbridge.InputLimits) (adapterbridge.InputShape, error) {
		return adapterbridge.InputShape{}, nil
	}, func() error { return nil })
}

func bindAdapterSubscription(t *testing.T, scope adapterbridge.SubscriptionScope, run func(adapterbridge.SubscriptionOutcome)) (*adapterTestSubscriptionOwner, adapterbridge.LocalReservation) {
	t.Helper()
	stream, err := scope.Stream()
	if err != nil {
		t.Fatal(err)
	}
	fixed, err := stream.Reserve(stream.FixedBytes())
	if err != nil {
		t.Fatal(err)
	}
	owner := newAdapterTestSubscriptionOwner()
	if err := scope.Bind(owner, func(out adapterbridge.SubscriptionOutcome) { defer fixed.Release(); run(out) }); err != nil {
		fixed.Release()
		t.Fatal(err)
	}
	return owner, fixed
}

func TestAdapterSubscriptionOrdinaryAndPreflightFailures(t *testing.T) {
	ordinary, err := Open(Config{Endpoints: []string{"http://ordinary.invalid"}})
	if err != nil {
		t.Fatal(err)
	}
	defer ordinary.Close()
	called := false
	out := ordinary.TryAdapterSubscription(t.Context(), adapterbridge.SubscriptionDeclaration{Kind: adapterbridge.SubscriptionHeads}, func(context.Context, *Client, adapterbridge.SubscriptionScope) error { called = true; return nil })
	if out.Handled || called {
		t.Fatal("ordinary path performed work")
	}
	for _, stage := range []string{"shape", "from", "whole resident"} {
		t.Run(stage, func(t *testing.T) {
			c := adapterSubscriptionClient(t, func(p *runtime.CallMemoryPolicy) {
				if stage == "whole resident" {
					p.MaxResidents = 1
				}
			})
			before := c.runtime.CallMemoryUsage()
			failure := errors.New(stage)
			called = false
			out := c.TryAdapterSubscription(t.Context(), adapterbridge.SubscriptionDeclaration{Kind: adapterbridge.SubscriptionHeads}, func(ctx context.Context, view *Client, scope adapterbridge.SubscriptionScope) error {
				called = true
				return scope.Prepare(func(adapterbridge.InputLimits) (adapterbridge.InputShape, error) {
					if stage == "shape" {
						return adapterbridge.InputShape{}, failure
					}
					return adapterbridge.InputShape{}, nil
				}, func() error { return failure })
			})
			if !out.Handled || out.NativeStarted || out.Committed || out.AdapterErr == nil {
				t.Fatalf("wrong outcome %+v", out)
			}
			if stage == "whole resident" && called {
				t.Fatal("From ran before resident admission")
			}
			after := c.runtime.CallMemoryUsage()
			if after.Entries != 0 || after.ReservedBytes != 0 || after.ResidentReservedBytes != before.ResidentReservedBytes {
				t.Fatal("failed setup leaked")
			}
		})
	}
}

func TestAdapterSubscriptionExactViewRejectsBypassAndPolicy(t *testing.T) {
	c := adapterSubscriptionClient(t, nil)
	failure := errors.New("stop after protocol checks")
	var stale *Client
	out := c.TryAdapterSubscription(t.Context(), adapterbridge.SubscriptionDeclaration{Kind: adapterbridge.SubscriptionHeads}, func(ctx context.Context, view *Client, scope adapterbridge.SubscriptionScope) error {
		stale = view
		if err := prepareAdapterSubscription(scope); err != nil {
			return err
		}
		owner, _ := bindAdapterSubscription(t, scope, func(out adapterbridge.SubscriptionOutcome) {
			if out.Committed {
				t.Error("failed setup committed")
			}
		})
		marked, _ := bridge.WithSetup(ctx, owner)
		copyView := *view
		if _, err := copyView.SubscribeNewHead(marked); !errors.Is(err, rpc.ErrInvalidRequest) {
			t.Fatal("copied view accepted", err)
		}
		if _, err := view.SubscribeFilterLogs(marked, ethapi.FilterQuery{}); !errors.Is(err, rpc.ErrInvalidRequest) {
			t.Fatal("wrong kind accepted", err)
		}
		policy := sub.DefaultHeadSubscriptionPolicy()
		policy.Gate.Estimate = func(sub.HeadCommittedSample) time.Duration { return 0 }
		if _, err := view.SubscribeNewHead(marked, policy); !errors.Is(err, rpc.ErrInvalidRequest) {
			t.Fatal("nondefault policy accepted", err)
		}
		if _, _, err := view.ChainID(ctx); !errors.Is(err, rpc.ErrInvalidRequest) {
			t.Fatal("unary bypass accepted", err)
		}
		if got := view.TryAdapterOperation(ctx, adapterChainIDDeclaration(), func(context.Context, *Client, adapterbridge.Scope) error {
			t.Fatal("nested unary work ran")
			return nil
		}, nil); !errors.Is(got.AdapterErr, rpc.ErrInvalidRequest) {
			t.Fatal("c1 bypass accepted")
		}
		if err := scope.Bind(owner, func(adapterbridge.SubscriptionOutcome) {}); !errors.Is(err, rpc.ErrInvalidRequest) {
			t.Fatal("second Bind accepted")
		}
		if err := scope.Commit(); !errors.Is(err, rpc.ErrInvalidRequest) {
			t.Fatal("Commit before native accepted")
		}
		return failure
	})
	if !errors.Is(out.AdapterErr, failure) || out.NativeStarted || out.Committed {
		t.Fatalf("wrong outcome %+v", out)
	}
	if _, err := stale.SubscribeNewHead(t.Context()); !errors.Is(err, rpc.ErrInvalidRequest) {
		t.Fatal("stale view accepted", err)
	}
}

func TestAdapterSubscriptionCommitDetachesCallerCancellationAndRefundsBeforeDone(t *testing.T) {
	c := adapterSubscriptionClient(t, nil)
	before := c.runtime.CallMemoryUsage().ResidentReservedBytes
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var owner *adapterTestSubscriptionOwner
	var native *sub.HeadSubscription
	var retained *Client
	running := make(chan struct{})
	out := c.TryAdapterSubscription(ctx, adapterbridge.SubscriptionDeclaration{Kind: adapterbridge.SubscriptionHeads}, func(ctx context.Context, view *Client, scope adapterbridge.SubscriptionScope) error {
		retained = view
		if err := prepareAdapterSubscription(scope); err != nil {
			return err
		}
		owner, _ = bindAdapterSubscription(t, scope, func(out adapterbridge.SubscriptionOutcome) {
			if !out.Committed {
				t.Error("expected commit")
				return
			}
			close(running)
			<-owner.stop
			_ = native.Close()
			native = nil
		})
		marked, _ := bridge.WithSetup(ctx, owner)
		var err error
		native, err = view.SubscribeNewHead(marked)
		if err != nil {
			return err
		}
		if !scope.(*adapterSubscription).setup.HandedOff() {
			t.Fatal("MaxCalls=1 entry not transferred before producers")
		}
		if _, err := view.SubscribeNewHead(marked); !errors.Is(err, rpc.ErrInvalidRequest) {
			t.Fatal("second native admitted")
		}
		return scope.Commit()
	})
	if !out.Committed || out.AdapterErr != nil || out.CoreErr != nil || !out.NativeStarted {
		t.Fatalf("setup: %+v", out)
	}
	<-running
	cancel()
	select {
	case <-owner.stop:
		t.Fatal("caller cancellation stopped established owner")
	case <-time.After(10 * time.Millisecond):
	}
	if _, err := retained.SubscribeNewHead(t.Context()); !errors.Is(err, rpc.ErrInvalidRequest) {
		t.Fatal("stale view reused")
	}
	owner.Stop()
	<-owner.Done()
	if got := c.runtime.CallMemoryUsage(); got.ResidentReservedBytes != before || got.Entries != 0 || got.ReservedBytes != 0 {
		t.Fatalf("Done preceded resident refund: %+v", got)
	}
}

func TestAdapterSubscriptionCommitThenWorkErrorRollsBackBeforeReturn(t *testing.T) {
	c := adapterSubscriptionClient(t, nil)
	before := c.runtime.CallMemoryUsage().ResidentReservedBytes
	failure := errors.New("after commit")
	var owner *adapterTestSubscriptionOwner
	out := c.TryAdapterSubscription(t.Context(), adapterbridge.SubscriptionDeclaration{Kind: adapterbridge.SubscriptionHeads}, func(ctx context.Context, view *Client, scope adapterbridge.SubscriptionScope) error {
		if err := prepareAdapterSubscription(scope); err != nil {
			return err
		}
		owner, _ = bindAdapterSubscription(t, scope, func(out adapterbridge.SubscriptionOutcome) {
			if out.Committed {
				t.Error("work failure committed")
			}
		})
		marked, _ := bridge.WithSetup(ctx, owner)
		if _, err := view.SubscribeNewHead(marked); err != nil {
			return err
		}
		if err := scope.Commit(); err != nil {
			return err
		}
		return failure
	})
	if out.Committed || !out.NativeStarted || !errors.Is(out.AdapterErr, failure) {
		t.Fatalf("rollback outcome %+v", out)
	}
	select {
	case <-owner.Done():
	default:
		t.Fatal("failure returned before Done")
	}
	if got := c.runtime.CallMemoryUsage(); got.ResidentReservedBytes != before || got.Entries != 0 {
		t.Fatal("rollback leaked")
	}
}

func TestAdapterSubscriptionDefaultPolicyFieldInventory(t *testing.T) {
	for _, entry := range []struct {
		value any
		names []string
	}{
		{sub.HeadSubscriptionPolicy{}, []string{"MemoryBytes", "WireMessages", "WireBytes", "MaxMessageBytes", "RetainedNodes", "MaxConcurrentRequests", "RequestTimeout", "RecoveryTimeout", "AuditTimeout", "TipTTL", "RetryDelay", "MaxRecoveryAttempts", "Gate"}},
		{sub.HeadGatePolicy{}, []string{"Initial", "Min", "Max", "Estimate"}},
		{sub.LogsSubscriptionPolicy{}, []string{"Head", "MemoryBytes", "MaxResponseBytes", "MaxConcurrentRequests", "RequestTimeout", "RecoveryTimeout", "RetryDelay", "MaxRecoveryAttempts"}},
		{sub.ReceiptsSubscriptionPolicy{}, []string{"Head", "MemoryBytes", "MaxResponseBytes", "MaxConcurrentRequests", "RequestTimeout", "RecoveryTimeout", "RetryDelay", "MaxRecoveryAttempts"}},
	} {
		typ := reflect.TypeOf(entry.value)
		if typ.NumField() != len(entry.names) {
			t.Fatalf("%s policy fields changed; audit complete default comparison", typ)
		}
		for i, name := range entry.names {
			if typ.Field(i).Name != name {
				t.Fatalf("%s field %d changed", typ, i)
			}
		}
	}
}

func TestAdapterSubscriptionEscapedCallbacksRetainOwnershipUntilActualExit(t *testing.T) {
	for _, phase := range []string{"prepare", "local"} {
		t.Run(phase, func(t *testing.T) {
			c := adapterSubscriptionClient(t, nil)
			before := c.runtime.CallMemoryUsage().ResidentReservedBytes
			entered, unblock, callbackDone := make(chan struct{}), make(chan struct{}), make(chan struct{})
			var saved *adapterSubscription
			var owner *adapterTestSubscriptionOwner
			out := c.TryAdapterSubscription(t.Context(), adapterbridge.SubscriptionDeclaration{Kind: adapterbridge.SubscriptionHeads}, func(ctx context.Context, view *Client, scope adapterbridge.SubscriptionScope) error {
				saved = scope.(*adapterSubscription)
				if phase == "prepare" {
					go func() {
						defer close(callbackDone)
						_ = scope.Prepare(func(adapterbridge.InputLimits) (adapterbridge.InputShape, error) {
							close(entered)
							<-unblock
							return adapterbridge.InputShape{}, nil
						}, func() error { return nil })
					}()
				} else {
					if err := prepareAdapterSubscription(scope); err != nil {
						return err
					}
					var fixed adapterbridge.LocalReservation
					owner, fixed = bindAdapterSubscription(t, scope, func(out adapterbridge.SubscriptionOutcome) {
						if out.Committed {
							t.Error("escaped local committed")
						}
					})
					go func() {
						defer close(callbackDone)
						_ = fixed.Process(context.Background(), func() error { close(entered); <-unblock; return nil })
					}()
				}
				<-entered
				return nil
			})
			if out.Committed || !errors.Is(out.AdapterErr, rpc.ErrInvalidRequest) {
				t.Fatalf("escaped outcome: %+v", out)
			}
			if got := c.runtime.CallMemoryUsage(); got.ResidentReservedBytes != before+256<<20 || got.ReservedBytes == 0 {
				t.Fatalf("escaped callback refunded early: %+v", got)
			}
			if owner != nil {
				select {
				case <-owner.stop:
				default:
					t.Fatal("escaped bound owner not stopped")
				}
			}
			select {
			case <-saved.finished:
				t.Fatal("cleanup preceded callback exit")
			default:
			}
			close(unblock)
			<-callbackDone
			<-saved.finished
			if got := c.runtime.CallMemoryUsage(); got.ResidentReservedBytes != before || got.Entries != 0 || got.ReservedBytes != 0 {
				t.Fatalf("escaped callback leak: %+v", got)
			}
		})
	}
}

type adapterUncomparableError []byte

func (adapterUncomparableError) Error() string { return "uncomparable" }
func (adapterUncomparableError) Is(error) bool { panic("must not call Is") }

func TestAdapterSubscriptionErrorIdentityDoesNotRunUserMethods(t *testing.T) {
	err := adapterUncomparableError{1}
	if sameSubscriptionError(err, err) {
		t.Fatal("uncomparable error treated as exact identity")
	}
	pointer := errors.New("native")
	if !sameSubscriptionError(pointer, pointer) || sameSubscriptionError(pointer, errors.New("native")) {
		t.Fatal("native identity classification")
	}
}
