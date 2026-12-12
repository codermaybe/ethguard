package runtime

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"

	"github.com/codermaybe/ethguard/internal/rpccall/methods"
	"github.com/codermaybe/ethguard/rpc"
)

func TestProcessingGateSlotsCancellationAndRelease(t *testing.T) {
	for _, slots := range []int{1, 2} {
		t.Run(string(rune('0'+slots)), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				gate := newProcessingGate(slots)
				var held []func()
				for range slots {
					release, err := gate.Acquire(context.Background())
					if err != nil {
						t.Fatal(err)
					}
					held = append(held, release)
				}
				ctx, cancel := context.WithCancel(context.Background())
				canceled := make(chan error, 1)
				go func() {
					release, err := gate.Acquire(ctx)
					if release != nil {
						release()
					}
					canceled <- err
				}()
				synctest.Wait()
				if len(gate.slots) != slots {
					t.Fatal("lost an active permit")
				}
				select {
				case err := <-canceled:
					t.Fatalf("exceeded slots: %v", err)
				default:
				}
				cancel()
				synctest.Wait()
				if err := <-canceled; !errors.Is(err, context.Canceled) {
					t.Fatalf("wait cancellation: %v", err)
				}
				granted := make(chan func(), 1)
				go func() {
					release, err := gate.Acquire(context.Background())
					if err != nil {
						panic(err)
					}
					granted <- release
				}()
				synctest.Wait()
				select {
				case <-granted:
					t.Fatal("exceeded slots")
				default:
				}
				held[0]()
				held[0]()
				synctest.Wait()
				release := <-granted
				if len(gate.slots) != slots {
					t.Fatal("grant lost or double release consumed a peer")
				}
				release()
				release()
				for _, release := range held[1:] {
					release()
				}
				if len(gate.slots) != 0 {
					t.Fatal("processing permits leaked")
				}
				if release, err := gate.Acquire(ctx); !errors.Is(err, context.Canceled) || release != nil || len(gate.slots) != 0 {
					t.Fatalf("canceled acquisition: %v", err)
				}
			})
		})
	}
}

func TestProcessingGatePolicyAndLiveReservation(t *testing.T) {
	for _, slots := range []int{0, -1} {
		p := callMemoryTestPolicy(1)
		p.ProcessingSlots = slots
		if r, err := Compose(callMemoryComposition(1, &p)); err == nil {
			r.Close()
			t.Fatalf("accepted slots=%d", slots)
		}
	}
	p := callMemoryTestPolicy(1)
	p.ProcessingSlots = 2
	r := callMemoryRuntime(t, 1, &p)
	p.ProcessingSlots = 9
	gate, ok := r.processing.(*processingGate)
	if !ok || cap(gate.slots) != 2 {
		t.Fatal("processing policy not owned")
	}
	if r.reference.stage.strict.processing != r.processing {
		t.Fatal("reference uses a different processing gate")
	}
	scope, _, err := r.BeginCall(t.Context(), CallEntryNativeRead, methods.MethodChainID)
	if err != nil {
		t.Fatal(err)
	}
	release, err := scope.AcquireProcessing(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if usage := r.CallMemoryUsage(); usage.ReservedBytes == 0 || len(gate.slots) != 1 {
		t.Fatal("processing changed root ownership")
	}
	if _, err := scope.CheckInput(methods.MethodChainID, nil); err != nil {
		t.Fatal(err)
	}
	release()
	release()
	if _, err := r.consumeCall(t.Context(), rpc.Request{Method: methods.MethodChainID}, scope); err != nil {
		t.Fatal(err)
	}
	release, err = scope.AcquireProcessing(t.Context())
	if err != nil {
		t.Fatalf("typed tail lost a consumed reservation: %v", err)
	}
	release()
	scope.Release()
	if _, err := scope.AcquireProcessing(t.Context()); !errors.Is(err, rpc.ErrInvalidRequest) {
		t.Fatalf("released reservation: %v", err)
	}
	for _, invalid := range []*CallReservation{{}, {owner: r}, {owner: r, lease: &memoryLease{budget: &memoryBudget{}}}} {
		if _, err := invalid.AcquireProcessing(t.Context()); !errors.Is(err, rpc.ErrInvalidRequest) {
			t.Fatalf("invalid reservation: %v", err)
		}
	}
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	var ordinary *CallReservation
	if release, err := ordinary.AcquireProcessing(canceled); err != nil {
		t.Fatal("ordinary helper added cancellation")
	} else {
		release()
	}
	if len(gate.slots) != 0 {
		t.Fatal("permits leaked")
	}
}

type processingGateFunc func(context.Context) (func(), error)

func (f processingGateFunc) Acquire(ctx context.Context) (func(), error) { return f(ctx) }

func TestProcessingGateReservationCancellationAfterGrant(t *testing.T) {
	p := callMemoryTestPolicy(1)
	r := callMemoryRuntime(t, 1, &p)
	gate := r.processing.(*processingGate)
	scope, _, err := r.BeginCall(t.Context(), CallEntryNativeRead, methods.MethodChainID)
	if err != nil {
		t.Fatal(err)
	}
	defer scope.Release()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	r.processing = processingGateFunc(func(ctx context.Context) (func(), error) {
		release, err := gate.Acquire(ctx)
		cancel() // Force cancellation after the actual gate has granted a slot.
		return release, err
	})
	if release, err := scope.AcquireProcessing(ctx); !errors.Is(err, context.Canceled) || release != nil {
		t.Fatalf("grant raced cancellation: %v", err)
	}
	if len(gate.slots) != 0 || r.CallMemoryUsage().ReservedBytes == 0 {
		t.Fatal("canceled grant leaked D or refunded the live root")
	}
}

func TestMustAcquireDeliveryProcessing(t *testing.T) {
	p := callMemoryTestPolicy(1)
	r := callMemoryRuntime(t, 1, &p)
	gate := r.processing.(*processingGate)

	// Ordinary (nil) reservation succeeds even on a canceled context.
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	var ordinary *CallReservation
	ordinary.MustAcquireDeliveryProcessing(canceled)()

	// Live reservation ignores caller cancellation for bounded delivery.
	res, _, err := r.BeginCall(t.Context(), CallEntryNativeRead, methods.MethodChainID)
	if err != nil {
		t.Fatal(err)
	}
	release := res.MustAcquireDeliveryProcessing(canceled)
	if len(gate.slots) != 1 {
		t.Fatal("delivery acquisition did not borrow processing slot")
	}
	release()
	if len(gate.slots) != 0 {
		t.Fatal("delivery release leaked processing slot")
	}

	// Released reservation fails fast with errCallReservation panic.
	res.Release()
	func() {
		defer func() {
			got, ok := recover().(error)
			if !ok || !errors.Is(got, errCallReservation) {
				t.Fatalf("released reservation panic: got=%v want=%v", got, errCallReservation)
			}
		}()
		_ = res.MustAcquireDeliveryProcessing(t.Context())
	}()

	// Corrupted/foreign reservations also fail fast with errCallReservation panic.
	for _, invalid := range []*CallReservation{{}, {owner: r}, {owner: r, lease: &memoryLease{budget: &memoryBudget{}}}} {
		func() {
			defer func() {
				got, ok := recover().(error)
				if !ok || !errors.Is(got, errCallReservation) {
					t.Fatalf("invalid reservation panic: got=%v want=%v", got, errCallReservation)
				}
			}()
			_ = invalid.MustAcquireDeliveryProcessing(t.Context())
		}()
	}
	if len(gate.slots) != 0 {
		t.Fatal("panic paths leaked processing permits")
	}
}
