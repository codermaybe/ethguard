package client

import (
	"context"
	"encoding/json"
	"errors"
	"math/big"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/codermaybe/ethguard/internal/rpccall/methods"
	"github.com/codermaybe/ethguard/internal/runtime"
	"github.com/codermaybe/ethguard/observe"
)

func TestProcessingMemoryTwoRootsReachHTTPWithOneSlot(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	arrived, proceed := make(chan struct{}, 2), make(chan struct{})
	var once sync.Once
	defer once.Do(func() { close(proceed) })
	url, calls := memoryHTTP(t, func(w http.ResponseWriter, r *http.Request, id json.RawMessage, count int32) {
		if count > 1 {
			arrived <- struct{}{}
			select {
			case <-proceed:
			case <-r.Context().Done():
				return
			}
		}
		memoryHTTPResult(w, id)
	})
	policy := clientMemoryPolicy(1)
	policy.CapacityBytes *= 2
	c, err := openWithCallMemory(Config{ChainID: 1, Endpoints: []string{url}}, policy)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)
	done := make(chan error, 2)
	for range 2 {
		go func() {
			value, _, err := c.ChainID(ctx)
			if err == nil && (value == nil || value.Int64() != 1) {
				t.Error("lost typed result")
			}
			done <- err
		}()
	}
	memoryReceive(t, arrived)
	memoryReceive(t, arrived)
	if usage := c.runtime.CallMemoryUsage(); usage.Entries != 2 || usage.ReservedBytes != policy.CapacityBytes {
		t.Fatalf("two network roots not held: %+v", usage)
	}
	once.Do(func() { close(proceed) })
	for range 2 {
		if err := memoryReceive(t, done); err != nil {
			t.Fatal(err)
		}
	}
	if calls.Load() != 3 {
		t.Fatalf("identity/business requests=%d", calls.Load())
	}
	assertMemoryIdle(t, c)
}

type processingBlockedMarshaler struct {
	ctx     context.Context
	entered chan struct{}
	proceed <-chan struct{}
	calls   atomic.Int32
}

func (m *processingBlockedMarshaler) MarshalJSON() ([]byte, error) {
	if m.calls.Add(1) == 1 {
		close(m.entered)
	}
	select {
	case <-m.proceed:
		return []byte(`{}`), nil
	case <-m.ctx.Done():
		return nil, m.ctx.Err()
	}
}

func TestProcessingMemoryOpaqueCallbackDoesNotHoldSlot(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	head, _ := nativeMemoryHeader(t)
	policy := nativeMemoryPolicy(3)
	policy.CapacityBytes *= 2
	c, nodes := nativeMemoryFleet(t, head, policy)
	for _, node := range nodes {
		node.ReturnRaw(methods.MethodCreateAccessList, json.RawMessage(`{"accessList":[],"gasUsed":"0x5208"}`))
	}
	proceed := make(chan struct{})
	var once sync.Once
	defer once.Do(func() { close(proceed) })
	msg := &processingBlockedMarshaler{ctx: ctx, entered: make(chan struct{}), proceed: proceed}
	done := make(chan error, 1)
	go func() {
		value, _, err := c.CreateAccessList(ctx, msg)
		if err == nil && value == nil {
			t.Error("missing access list")
		}
		done <- err
	}()
	memoryReceive(t, msg.entered)
	// The callback is still blocked. This second root must pass pure input,
	// receive processing and typed projection using the client's same D=1.
	value, _, err := c.ChainID(ctx)
	if err != nil || value == nil || value.Int64() != 1 {
		t.Fatalf("callback held processing slot: %v", err)
	}
	if usage := c.runtime.CallMemoryUsage(); usage.Entries != 1 || usage.ReservedBytes == 0 {
		t.Fatalf("callback lost root bytes: %+v", usage)
	}
	once.Do(func() { close(proceed) })
	if err := memoryReceive(t, done); err != nil {
		t.Fatal(err)
	}
	if msg.calls.Load() != 1 {
		t.Fatalf("opaque callback calls=%d", msg.calls.Load())
	}
	assertMemoryIdle(t, c)
}

func TestProcessingMemoryRecorderOutsideSlotAndCloseDoesNotJoin(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	entered, proceed := make(chan struct{}), make(chan struct{})
	var once sync.Once
	defer once.Do(func() { close(proceed) })
	var callbacks atomic.Int32
	recorder := memoryRecorder(func(observe.DecisionEvent) {
		if callbacks.Add(1) == 1 {
			close(entered)
			select {
			case <-proceed:
			case <-ctx.Done():
			}
		}
	})
	policy := clientMemoryPolicy(1)
	policy.CapacityBytes *= 2
	c, _ := memoryClient(t, 1, policy, recorder)
	done := make(chan error, 1)
	go func() {
		value, result, err := c.ChainID(ctx)
		if value != nil || result.Err != err { //nolint:errorlint // Return, committed result and capture must share the exact error instance; equivalence would hide replacement.
			t.Error("owner-close delivered a typed result")
		}
		done <- err
	}()
	memoryReceive(t, entered)
	if value, _, err := c.ChainID(ctx); err != nil || value == nil {
		t.Fatalf("Recorder held D: %v", err)
	}
	closed := make(chan struct{})
	go func() { c.Close(); close(closed) }()
	memoryReceive(t, closed)
	if usage := c.runtime.CallMemoryUsage(); !usage.Closed || usage.Entries != 1 || usage.ReservedBytes == 0 {
		t.Fatalf("Close refunded or joined recorder root: %+v", usage)
	}
	once.Do(func() { close(proceed) })
	if err := memoryReceive(t, done); !errors.Is(err, ErrPoolClosed) {
		t.Fatalf("owner cancellation: %v", err)
	}
	assertMemoryIdle(t, c)
}

func TestProcessingMemoryTypedPermitAndReservationSurviveClose(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	c, _ := memoryClient(t, 1, clientMemoryPolicy(1), nil)
	entered, proceed := make(chan struct{}), make(chan struct{})
	var once sync.Once
	defer once.Do(func() { close(proceed) })
	done := make(chan error, 1)
	go func() {
		value, result, err := executeOperation(c, ctx, runtime.CallEntryNativeRead, methods.MethodChainID, func(e *execution) (*big.Int, CallResult, error) {
			value, result, err := readMemoryChainID(e)
			if err != nil {
				return nil, result, err
			}
			release, err := e.reservation.AcquireProcessing(e.ctx)
			if err != nil {
				return nil, result, err
			}
			defer release()
			// A deterministic stand-in for a pure typed tail keeps the real permit
			// and the root reservation until its owner leaves, even after Close.
			close(entered)
			select {
			case <-proceed:
			case <-ctx.Done():
			}
			return value, result, nil
		})
		if value != nil || result.Err != err { //nolint:errorlint // Return, committed result and capture must share the exact error instance; equivalence would hide replacement.
			t.Error("typed close did not erase delivery")
		}
		done <- err
	}()
	memoryReceive(t, entered)
	closed := make(chan struct{})
	go func() { c.Close(); close(closed) }()
	memoryReceive(t, closed)
	if usage := c.runtime.CallMemoryUsage(); !usage.Closed || usage.Entries != 1 || usage.ReservedBytes == 0 {
		t.Fatalf("typed root released on Close: %+v", usage)
	}
	once.Do(func() { close(proceed) })
	if err := memoryReceive(t, done); !errors.Is(err, ErrPoolClosed) {
		t.Fatalf("typed final cancellation: %v", err)
	}
	assertMemoryIdle(t, c)
}

func TestProcessingMemoryReleasedReservationPanicsAtDeliveryAndAbortsCapture(t *testing.T) {
	c, _ := memoryClient(t, 1, clientMemoryPolicy(1), nil)
	ctx, capture := WithResult(t.Context())
	var panicked any
	func() {
		defer func() {
			panicked = recover()
		}()
		_, _, _ = executeOperation(c, ctx, runtime.CallEntryNativeRead, methods.MethodChainID, func(e *execution) (*big.Int, CallResult, error) {
			value, result, err := readMemoryChainID(e)
			if err != nil {
				return nil, result, err
			}
			// Simulate corrupted/prematurely released root ownership before delivery.
			e.reservation.Release()
			return value, result, nil
		})
	}()
	panicErr, ok := panicked.(error)
	if !ok || !errors.Is(panicErr, ErrInvalidRequest) {
		t.Fatalf("corrupted reservation did not fail fast with ownership panic: %v", panicked)
	}
	if _, published, err := capture.Result(); published || !errors.Is(err, ErrCaptureAborted) {
		t.Fatalf("corrupted delivery published shallow copy instead of aborting capture: published=%v err=%v", published, err)
	}
	assertMemoryIdle(t, c)
}
