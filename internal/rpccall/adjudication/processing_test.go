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

type processingErrorGate struct{ err error }

func (g processingErrorGate) Acquire(context.Context) (func(), error) { return nil, g.err }

func TestBeginDeliveryProcessingAndMustOutside(t *testing.T) {
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	// Ordinary mode (nil gate) returns nil scope and MustOutside still runs callback.
	var ordinaryRan bool
	ordinary := BeginDeliveryProcessing(canceled, nil)
	if ordinary != nil {
		t.Fatal("nil gate returned non-nil delivery scope")
	}
	ordinary.MustOutside(func() { ordinaryRan = true })
	if !ordinaryRan {
		t.Fatal("nil delivery scope skipped MustOutside callback")
	}

	// Controlled gate ignores caller cancellation for both begin and MustOutside re-entry.
	gate := make(processingTestGate, 1)
	scope := BeginDeliveryProcessing(canceled, gate)
	if len(gate) != 1 {
		t.Fatal("delivery scope did not acquire permit")
	}
	var outsideRan bool
	scope.MustOutside(func() {
		outsideRan = true
		if len(gate) != 0 {
			t.Error("MustOutside held permit during callback")
		}
	})
	if !outsideRan || len(gate) != 1 {
		t.Fatal("MustOutside did not run callback and re-acquire permit")
	}
	scope.Close()
	if len(gate) != 0 {
		t.Fatal("Close leaked delivery permit")
	}

	// A gate that rejects a non-cancelable context panics at BeginDeliveryProcessing.
	sentinel := errors.New("corrupted gate")
	func() {
		defer func() {
			got, ok := recover().(error)
			if !ok || !errors.Is(got, sentinel) {
				t.Fatalf("BeginDeliveryProcessing panic: got=%v want=%v", got, sentinel)
			}
		}()
		_ = BeginDeliveryProcessing(t.Context(), processingErrorGate{err: sentinel})
	}()

	// MustOutside panics on a closed scope instead of silently continuing without permit.
	func() {
		defer func() {
			got, ok := recover().(error)
			if !ok || !errors.Is(got, rpc.ErrInvalidOutcome) {
				t.Fatalf("MustOutside closed scope panic: got=%v", got)
			}
		}()
		scope.MustOutside(func() {})
	}()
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

type processingIsError struct{ hook func() }

func (processingIsError) Error() string { return "marshaler Is error" }
func (e *processingIsError) Is(error) bool {
	e.hook()
	return false
}

type processingUnwrapError struct {
	hook  func()
	cause error
}

func (processingUnwrapError) Error() string { return "marshaler Unwrap error" }
func (e *processingUnwrapError) Unwrap() error {
	e.hook()
	return e.cause
}

func TestProcessingBoundedFreezeErrorHooksOutsideSharedPermit(t *testing.T) {
	for _, kind := range []string{"JSON", "Text", "map-key"} {
		for _, hookKind := range []string{"Is", "Unwrap"} {
			t.Run(kind+"/"+hookKind, func(t *testing.T) {
				gate := make(processingTestGate, 1)
				scope, err := BeginProcessing(t.Context(), gate)
				if err != nil {
					t.Fatal(err)
				}
				defer scope.Close()
				calls := 0
				hook := func() {
					calls++
					ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
					defer cancel()
					release, err := gate.Acquire(ctx)
					if err != nil {
						t.Error("user error hook could not reenter shared processing gate")
						return
					}
					release()
				}
				cause := errors.New("marshaler failure")
				var callbackErr error = &processingIsError{hook: hook}
				if hookKind == "Unwrap" {
					callbackErr = &processingUnwrapError{hook: hook, cause: cause}
				}
				callbackCalls := 0
				callback := func() ([]byte, error) { callbackCalls++; return nil, callbackErr }
				var input any = processingJSONCallback(callback)
				switch kind {
				case "Text":
					input = processingTextCallback{callback}
				case "map-key":
					input = map[*processingTextCallback]int{&processingTextCallback{callback}: 1}
				}
				params, raw, err := FreezeParamsBoundedWithScope([]any{input}, RequestLimits{MaxBytes: 1024, MaxItems: 32, MaxDepth: 32}, scope)
				held := len(gate)
				scope.Close()
				if calls == 0 || callbackCalls != 1 || held != 1 || params != nil || raw != nil || !errors.Is(err, rpc.ErrInvalidRequest) || !errors.Is(err, callbackErr) {
					t.Fatalf("error boundary: hooks=%d callbacks=%d held=%d params=%v raw=%s err=%v", calls, callbackCalls, held, params, raw, err)
				}
			})
		}
	}
}

func TestProcessingBoundedFreezeErrorHookCancellationPreventsReentry(t *testing.T) {
	gate := make(processingTestGate, 1)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	scope, err := BeginProcessing(ctx, gate)
	if err != nil {
		t.Fatal(err)
	}
	defer scope.Close()
	callbackErr := &processingIsError{hook: cancel}
	input := processingJSONCallback(func() ([]byte, error) { return nil, callbackErr })
	params, raw, err := FreezeParamsBoundedWithScope([]any{input}, RequestLimits{MaxBytes: 1024, MaxItems: 32, MaxDepth: 32}, scope)
	scope.Close()
	if params != nil || raw != nil || len(gate) != 0 || !errors.Is(err, context.Canceled) || !errors.Is(err, callbackErr) || errors.Is(err, rpc.ErrInvalidRequest) {
		t.Fatalf("error hook reentry lost cancellation or manufactured request judgment: params=%v raw=%s err=%v", params, raw, err)
	}
}

func TestProcessingBoundedFreezeErrorHookPanicReleasesPermit(t *testing.T) {
	for _, kind := range []string{"JSON/Is", "Text/Unwrap"} {
		t.Run(kind, func(t *testing.T) {
			gate := make(processingTestGate, 1)
			scope, err := BeginProcessing(t.Context(), gate)
			if err != nil {
				t.Fatal(err)
			}
			panicValue := "user error hook"
			hook := func() { panic(panicValue) }
			var callbackErr error = &processingIsError{hook: hook}
			var input any = processingJSONCallback(func() ([]byte, error) { return nil, callbackErr })
			if kind == "Text/Unwrap" {
				callbackErr = &processingUnwrapError{hook: hook}
				input = processingTextCallback{func() ([]byte, error) { return nil, callbackErr }}
			}
			func() {
				defer scope.Close()
				defer func() {
					if got := recover(); got != panicValue {
						t.Errorf("user error panic changed: %v", got)
					}
				}()
				_, _, _ = FreezeParamsBoundedWithScope([]any{input}, RequestLimits{MaxBytes: 1024, MaxItems: 32, MaxDepth: 32}, scope)
			}()
			if len(gate) != 0 {
				t.Fatal("user error hook panic leaked D")
			}
		})
	}
}
