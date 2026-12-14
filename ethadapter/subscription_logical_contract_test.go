package ethadapter

import (
	"context"
	"errors"
	"sync"
	"testing"
	"testing/synctest"

	"github.com/codermaybe/ethguard"
	"github.com/codermaybe/ethguard/internal/subscription/bridge"
	ethereum "github.com/ethereum/go-ethereum"
)

// These contracts exercise the real channel pipeline without opening a socket.
// Public SDK wire/owner integration stays in subscription_contract_test.go;
// its endpoint-only constructor cannot inject a bubble-local transport.
func independentLogicalClient(t *testing.T) *Client {
	t.Helper()
	core, err := ethguard.Dial("http://127.0.0.1:1")
	if err != nil {
		t.Fatal(err)
	}
	c := New(core)
	t.Cleanup(c.Close)
	return c
}

func independentBridgeResult[T any](t *testing.T, ch <-chan T) T {
	t.Helper()
	synctest.Wait()
	select {
	case result, ok := <-ch:
		if !ok {
			t.Fatal("controlled operation channel closed without a result")
		}
		return result
	default:
		t.Fatal("controlled bridge operation did not settle")
		var zero T
		return zero
	}
}

func independentBridgePending(t *testing.T, done <-chan struct{}) {
	t.Helper()
	synctest.Wait()
	select {
	case <-done:
		t.Fatal("bridge barrier completed before its owned work exited")
	default:
	}
}

func independentBridgeAsync(fn func()) <-chan struct{} {
	done := make(chan struct{})
	go func() { fn(); close(done) }()
	return done
}

func independentBridgeConvert(value int) ([]int, ConversionReport, error) {
	return []int{value}, ConversionReport{}, nil
}

func TestIndependentBridgeLogicalSetupCancellationJoinsSetup(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := independentLogicalClient(t)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		entered, canceled, release := make(chan struct{}), make(chan struct{}), make(chan struct{})
		releaseSetup := sync.OnceFunc(func() { close(release) })
		defer releaseSetup()
		type result struct {
			sub ethereum.Subscription
			err error
		}
		done := make(chan result, 1)
		go func() {
			sub, err := startChannel(c, ctx, "independent", make(chan int), nil,
				func(setup context.Context) (nativeSubscription[int], error) {
					close(entered)
					<-setup.Done()
					close(canceled)
					<-release
					return nil, setup.Err()
				}, independentBridgeConvert, func(int) *SubscriptionAudit { return &SubscriptionAudit{} })
			done <- result{sub, err}
		}()
		independentBridgeWait(t, entered)
		cancel()
		independentBridgeWait(t, canceled)
		select {
		case got := <-done:
			t.Fatalf("setup escaped its join barrier: %+v", got)
		default:
		}
		releaseSetup()
		got := independentBridgeResult(t, done)
		if got.sub != nil || !errors.Is(got.err, context.Canceled) {
			t.Fatalf("canceled setup=(%v, %v)", got.sub, got.err)
		}
	})
}

func TestIndependentBridgeLogicalSetupLifetimeAndOrderedDelivery(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := independentLogicalClient(t)
		native := newIndependentBridgeNative()
		out := make(chan int)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		subscription, err := startChannel(c, ctx, "independent", out, nil,
			func(context.Context) (nativeSubscription[int], error) { return native, nil },
			independentBridgeConvert, func(int) *SubscriptionAudit { return &SubscriptionAudit{} })
		if err != nil {
			t.Fatal(err)
		}
		sub := subscription.(*channelSubscription[int])
		t.Cleanup(func() { native.unblockClose(); sub.Unsubscribe() })
		cancel()
		for _, want := range []int{7, 11} {
			native.events <- want
			if got := independentBridgeResult(t, out); got != want {
				t.Fatalf("ordered delivery=%d want %d", got, want)
			}
		}
		// Leave another event in the sender, then stop without receiving it.
		native.events <- 13
		synctest.Wait()
		if len(sub.queue) != 0 || native.leases.Load() != 0 {
			t.Fatal("conversion did not settle at the unread caller send")
		}
		stopped := independentBridgeAsync(sub.Unsubscribe)
		independentBridgeWait(t, native.closeEntered)
		independentBridgePending(t, stopped)
		independentBridgePending(t, sub.Done())
		native.unblockClose()
		independentBridgeWait(t, stopped)
		independentBridgeAssertSettled(t, native, sub, nil)
		select {
		case _, ok := <-out:
			t.Fatalf("post-stop caller receive: open=%v", ok)
		default:
		}
	})
}

func TestIndependentBridgeLogicalObserversOwnExitAndTerminalOrdering(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		native := newIndependentBridgeNative()
		out := make(chan int)
		eventEntered, terminalEntered := make(chan struct{}), make(chan struct{})
		eventGate, terminalGate := make(chan struct{}), make(chan struct{})
		releaseEvent := sync.OnceFunc(func() { close(eventGate) })
		releaseTerminal := sync.OnceFunc(func() { close(terminalGate) })
		defer releaseEvent()
		defer releaseTerminal()
		_, sub := independentStartBridge(t, native, out, WithAudit(func(_ context.Context, ev AuditEvent) {
			switch ev.Subscription.Phase {
			case "event":
				close(eventEntered)
				<-eventGate
			case "terminal":
				close(terminalEntered)
				<-terminalGate
			}
		}))
		native.events <- 7
		independentBridgeWait(t, eventEntered)
		native.cause = errors.New("failure while observer owns event")
		close(native.terminated)
		synctest.Wait()
		if native.leases.Load() != 1 {
			t.Fatal("blocked event observer lost native payload ownership")
		}
		select {
		case <-terminalEntered:
			t.Fatal("terminal observer overtook event observer")
		case <-out:
			t.Fatal("event delivered before its observer returned")
		default:
		}
		stopped := independentBridgeAsync(sub.Unsubscribe)
		independentBridgePending(t, stopped)
		releaseEvent()
		independentBridgeWait(t, native.closeEntered)
		independentBridgePending(t, stopped)
		native.unblockClose()
		independentBridgeWait(t, terminalEntered)
		independentBridgePending(t, sub.Done())
		independentBridgePending(t, stopped)
		select {
		case err := <-sub.Err():
			t.Fatalf("Err overtook terminal observer: %v", err)
		default:
		}
		releaseTerminal()
		independentBridgeWait(t, stopped)
		independentBridgeAssertSettled(t, native, sub, native.cause)
		select {
		case <-out:
			t.Fatal("terminal failure delivered the observer-held event")
		default:
		}
	})
}

func TestIndependentBridgeLogicalRegistrationAndShutdownJoin(t *testing.T) {
	for _, attached := range []bool{false, true} {
		name := "seal_before_attach"
		if attached {
			name = "seal_during_setup"
		}
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				c := independentLogicalClient(t)
				var registry bridge.Registry
				entered, canceled, gate := make(chan struct{}), make(chan struct{}), make(chan struct{})
				releaseSetup := sync.OnceFunc(func() { close(gate) })
				defer releaseSetup()
				done := make(chan error, 1)
				go func() {
					sub, err := startChannel(c, t.Context(), "independent", make(chan int), nil,
						func(ctx context.Context) (nativeSubscription[int], error) {
							if !attached {
								close(entered)
								<-gate
							}
							// This is the existing native beginSubscription contract:
							// registration precedes native setup and binds its detach.
							setup := bridge.FromContext(ctx)
							detach, ok := registry.Attach(setup.Worker())
							if !ok {
								return nil, ethguard.ErrPoolClosed
							}
							setup.Bind(detach, nil)
							close(entered)
							<-ctx.Done()
							close(canceled)
							<-gate
							return nil, ctx.Err()
						}, independentBridgeConvert, func(int) *SubscriptionAudit { return &SubscriptionAudit{} })
					if sub != nil {
						sub.Unsubscribe()
					}
					done <- err
				}()
				independentBridgeWait(t, entered)
				stop, wait := registry.Seal()
				closed := independentBridgeAsync(func() { stop(); wait() })
				if attached {
					independentBridgeWait(t, canceled)
					independentBridgePending(t, closed)
				} else {
					independentBridgeWait(t, closed)
				}
				releaseSetup()
				if err := independentBridgeResult(t, done); !errors.Is(err, ethguard.ErrPoolClosed) {
					t.Fatalf("sealed registration/setup=%v", err)
				}
				independentBridgeWait(t, closed)
			})
		})
	}
}

func TestIndependentBridgeLogicalSetupObserverJoinsRegistryShutdown(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := independentLogicalClient(t)
		native := newIndependentBridgeNative()
		t.Cleanup(native.unblockClose)
		out := make(chan int)
		var registry bridge.Registry
		observing, gate := make(chan struct{}), make(chan struct{})
		releaseObserver := sync.OnceFunc(func() { close(gate) })
		defer releaseObserver()
		WithAudit(func(_ context.Context, ev AuditEvent) {
			if ev.Subscription.Phase == "setup" {
				close(observing)
				<-gate
			}
		})(c)
		type result struct {
			sub ethereum.Subscription
			err error
		}
		done := make(chan result, 1)
		go func() {
			sub, err := startChannel(c, t.Context(), "independent", out, nil,
				func(ctx context.Context) (nativeSubscription[int], error) {
					setup := bridge.FromContext(ctx)
					detach, ok := registry.Attach(setup.Worker())
					if !ok {
						return nil, ethguard.ErrPoolClosed
					}
					setup.Bind(detach, nil)
					return native, nil
				}, independentBridgeConvert, func(int) *SubscriptionAudit { return &SubscriptionAudit{} })
			done <- result{sub, err}
		}()
		independentBridgeWait(t, observing)
		stop, wait := registry.Seal()
		closed := independentBridgeAsync(func() { stop(); wait() })
		independentBridgePending(t, closed)
		select {
		case <-native.closeEntered:
			t.Fatal("native Close overtook setup observer")
		case got := <-done:
			t.Fatalf("setup returned before observer: %+v", got)
		default:
		}
		releaseObserver()
		got := independentBridgeResult(t, done)
		if got.err != nil || got.sub == nil {
			t.Fatalf("registered setup=(%v, %v)", got.sub, got.err)
		}
		sub := got.sub.(*channelSubscription[int])
		t.Cleanup(func() { native.unblockClose(); sub.Unsubscribe() })
		independentBridgeWait(t, native.closeEntered)
		independentBridgePending(t, closed)
		independentBridgePending(t, sub.Done())
		native.unblockClose()
		independentBridgeWait(t, closed)
		independentBridgeAssertSettled(t, native, sub, nil)
	})
}

func TestIndependentBridgeLogicalUnreadDeliveryJoinsRegistryShutdown(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := independentLogicalClient(t)
		native := newIndependentBridgeNative()
		out := make(chan int)
		var registry bridge.Registry
		subscription, err := startChannel(c, t.Context(), "independent", out, nil,
			func(ctx context.Context) (nativeSubscription[int], error) {
				setup := bridge.FromContext(ctx)
				detach, ok := registry.Attach(setup.Worker())
				if !ok {
					return nil, ethguard.ErrPoolClosed
				}
				setup.Bind(detach, nil)
				return native, nil
			}, independentBridgeConvert, func(int) *SubscriptionAudit { return &SubscriptionAudit{} })
		if err != nil {
			t.Fatal(err)
		}
		sub := subscription.(*channelSubscription[int])
		t.Cleanup(func() { native.unblockClose(); sub.Unsubscribe() })
		native.events <- 7
		synctest.Wait()
		if len(sub.queue) != 0 || native.leases.Load() != 0 {
			t.Fatal("pipeline did not reach the unread caller send")
		}
		stop, wait := registry.Seal()
		closed := independentBridgeAsync(func() { stop(); wait() })
		independentBridgeWait(t, native.closeEntered)
		independentBridgePending(t, closed)
		independentBridgePending(t, sub.Done())
		native.unblockClose()
		independentBridgeWait(t, closed)
		independentBridgeAssertSettled(t, native, sub, nil)
		select {
		case _, ok := <-out:
			t.Fatalf("registry shutdown delivered or closed the caller channel: open=%v", ok)
		default:
		}
	})
}
