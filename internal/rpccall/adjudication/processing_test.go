package adjudication

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/codermaybe/ethguard/rpc"
)

type processingTestGate chan struct{}

func (g processingTestGate) Acquire(ctx context.Context) (func(), error) {
	select {
	case g <- struct{}{}:
		var once sync.Once
		return func() { once.Do(func() { <-g }) }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}
func TestProcessingScopeLifecycleAndOrdinaryCancellation(t *testing.T) {
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	scope, err := BeginProcessing(canceled, nil)
	if scope != nil || err != nil || scope.Resume() != nil {
		t.Fatalf("ordinary scope changed cancellation: %v %v", scope, err)
	}
	gate := make(processingTestGate, 1)
	ctx, stop := context.WithTimeout(t.Context(), time.Second)
	defer stop()
	scope, err = BeginProcessing(ctx, gate)
	if err != nil {
		t.Fatal(err)
	}
	scope.Suspend()
	scope.Suspend()
	if err = scope.Outside(func() error {
		release, err := gate.Acquire(ctx)
		if err == nil {
			release()
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	scope.Close()
	scope.Close()
	if !errors.Is(scope.Resume(), rpc.ErrInvalidOutcome) || len(gate) != 0 {
		t.Fatal("closed scope resurrected permit")
	}
}
func TestProcessingScopeOutsideErrorCancellationAndPanic(t *testing.T) {
	gate := make(processingTestGate, 1)
	ctx, cancel := context.WithCancel(t.Context())
	scope, err := BeginProcessing(ctx, gate)
	if err != nil {
		t.Fatal(err)
	}
	original := errors.New("dependency HTTP failure")
	err = scope.Outside(func() error { cancel(); return original })
	scope.Close()
	if !errors.Is(err, original) || !errors.Is(err, context.Canceled) || len(gate) != 0 {
		t.Fatalf("cause or permit lost: %v", err)
	}
	func() {
		scope, err := BeginProcessing(t.Context(), gate)
		if err != nil {
			t.Fatal(err)
		}
		defer scope.Close()
		defer func() {
			if recover() == nil {
				t.Error("missing panic")
			}
		}()
		_ = scope.Outside(func() error { panic("user callback") })
	}()
	if len(gate) != 0 {
		t.Fatal("panic leaked processing permit")
	}
}

type processingJSONCallback func() ([]byte, error)

func (f processingJSONCallback) MarshalJSON() ([]byte, error) { return f() }

type processingTextCallback struct{ call func() ([]byte, error) }

func (f processingTextCallback) MarshalText() ([]byte, error) { return f.call() }

type processingZeroCallback struct{ call func() bool }

func (f processingZeroCallback) IsZero() bool { return f.call() }
func TestProcessingBoundedFreezeUserCallbacksOutsideSharedPermit(t *testing.T) {
	for _, kind := range []string{"JSON", "Text", "map-key", "IsZero"} {
		t.Run(kind, func(t *testing.T) {
			gate := make(processingTestGate, 1)
			ctx, cancel := context.WithTimeout(t.Context(), time.Second)
			defer cancel()
			scope, err := BeginProcessing(ctx, gate)
			if err != nil {
				t.Fatal(err)
			}
			defer scope.Close()
			calls := 0
			callback := func() ([]byte, error) {
				calls++
				release, err := gate.Acquire(ctx)
				if err != nil {
					return nil, err
				}
				defer release()
				return []byte(`"ok"`), nil
			}
			var input any
			switch kind {
			case "JSON":
				input = processingJSONCallback(callback)
			case "Text":
				input = processingTextCallback{callback}
			case "map-key":
				input = map[*processingTextCallback]int{&processingTextCallback{callback}: 1}
			case "IsZero":
				input = struct {
					Value processingZeroCallback `json:",omitzero"`
				}{processingZeroCallback{func() bool {
					_, err := callback()
					if err != nil {
						panic(err)
					}
					return true
				}}}
			}
			_, raw, err := FreezeParamsBoundedWithScope([]any{input}, RequestLimits{MaxBytes: 1024, MaxItems: 32, MaxDepth: 32}, scope)
			if err != nil || !json.Valid(raw) || calls != 1 || len(gate) != 1 {
				t.Fatalf("callback outside D: raw=%s calls=%d held=%d err=%v", raw, calls, len(gate), err)
			}
		})
	}
}
func TestProcessingBoundedFreezeCanceledCallbackReturnsNoMaterial(t *testing.T) {
	gate := make(processingTestGate, 1)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	scope, err := BeginProcessing(ctx, gate)
	if err != nil {
		t.Fatal(err)
	}
	defer scope.Close()
	input := processingJSONCallback(func() ([]byte, error) { cancel(); return []byte(`{"large":"value"}`), nil })
	params, raw, err := FreezeParamsBoundedWithScope([]any{input}, RequestLimits{MaxBytes: 1024, MaxItems: 32, MaxDepth: 32}, scope)
	if !errors.Is(err, context.Canceled) || params != nil || raw != nil || len(gate) != 0 {
		t.Fatalf("resumed after cancellation: %v %s %v", params, raw, err)
	}
}
