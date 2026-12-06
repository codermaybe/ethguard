package client

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/internal/rpccall/methods"
	"github.com/codermaybe/ethguard/internal/rpccall/read"
	"github.com/codermaybe/ethguard/internal/runtime"
	"github.com/codermaybe/ethguard/observe"
	"github.com/codermaybe/ethguard/rpc"
)

func clientMemoryPolicy(n int) *runtime.CallMemoryPolicy {
	// Explicit fixture policy: these coefficients are not calibrated defaults.
	policy := &runtime.CallMemoryPolicy{
		CapacityBytes: uint64(1+n) << 20, MaxCalls: 2, ProcessingSlots: 1, MaxWaiters: 1, WaitTimeout: 10 * time.Second,
		Small: runtime.Workset{
			Limits:     read.ReceiveLimits{ResponseLimit: 1024, IdentityResponseLimit: 512, ReferenceResponseLimit: 1024, DependencyResponseLimit: 1024, MaxRetainedResponseBytes: 1024, Request: adjudication.RequestLimits{MaxBytes: 4096, MaxItems: 256, MaxDepth: 16, MaxDependencies: 0}},
			FixedBytes: 1 << 20, PerMemberBytes: 1 << 20,
		},
	}
	policy.CapacityBytes = clientWorksetAmount(policy.Small, n)
	return policy
}

// readMemoryChainID executes a test-owned operation body after checking its
// request under the same processing permit as nativeRead.
func readMemoryChainID(e *execution) (*big.Int, CallResult, error) {
	release, err := e.reservation.AcquireProcessing(e.ctx)
	if err != nil {
		return nil, CallResult{}, err
	}
	decision, err := e.reservation.CheckInput(methods.MethodChainID, nil)
	release()
	if err != nil {
		return nil, CallResult{Decision: decisionOf(decision)}, err
	}
	return readQuantityExec(e.ctx, e.client, e.reservation, methods.MethodChainID)
}

// memoryHTTP returns the exact JSON-RPC response and lets a test gate the body
// after an actual HTTP request. Each source's first request is its identity
// probe; later requests are native business reads.
func memoryHTTP(t *testing.T, respond func(http.ResponseWriter, *http.Request, json.RawMessage, int32)) (string, *atomic.Int32) {
	t.Helper()
	calls := new(atomic.Int32)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("request decode: %v", err)
			return
		}
		if req.Method != methods.MethodChainID {
			t.Errorf("unexpected request %s", req.Method)
		}
		count := calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		if respond != nil {
			respond(w, r, req.ID, count)
			return
		}
		memoryHTTPResult(w, req.ID)
	}))
	t.Cleanup(server.Close)
	return server.URL, calls
}

func memoryHTTPResult(w http.ResponseWriter, id json.RawMessage) {
	_, _ = fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":"0x1"}`, id)
}

func memoryClient(t *testing.T, n int, policy *runtime.CallMemoryPolicy, recorder observe.Recorder) (*Client, []*atomic.Int32) {
	t.Helper()
	cfg := Config{ChainID: 1, Recorder: recorder}
	var calls []*atomic.Int32
	for range n {
		url, count := memoryHTTP(t, nil)
		cfg.Endpoints = append(cfg.Endpoints, url)
		calls = append(calls, count)
	}
	c, err := openWithCallMemory(cfg, policy)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)
	return c, calls
}

func assertMemoryIdle(t *testing.T, c *Client) {
	t.Helper()
	if usage := c.runtime.CallMemoryUsage(); usage.ReservedBytes != 0 || usage.Entries != 0 || usage.Waiters != 0 {
		t.Fatalf("call did not release: %+v", usage)
	}
}

func memoryReceive[T any](t *testing.T, ch <-chan T) T {
	t.Helper()
	select {
	case value := <-ch:
		return value
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for lifecycle gate")
	}
	var zero T
	return zero
}

func waitMemoryState(t *testing.T, c *Client, ready func(runtime.CallMemoryUsage) bool) {
	t.Helper()
	deadline := time.NewTimer(5 * time.Second)
	defer deadline.Stop()
	tick := time.NewTicker(time.Millisecond)
	defer tick.Stop()
	for {
		if ready(c.runtime.CallMemoryUsage()) {
			return
		}
		select {
		case <-tick.C:
		case <-deadline.C:
			t.Fatalf("waiting for ledger state: %+v", c.runtime.CallMemoryUsage())
		}
	}
}

func TestClientCallMemoryNativeChainID(t *testing.T) {
	for _, n := range []int{1, 2} {
		t.Run(fmt.Sprintf("members=%d", n), func(t *testing.T) {
			c, calls := memoryClient(t, n, clientMemoryPolicy(n), nil)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			value, result, err := c.ChainID(ctx)
			if err != nil || result.Err != nil || value == nil || value.Int64() != 1 || result.Decision == nil {
				t.Fatalf("native chain ID: value=%v result=%+v err=%v", value, result, err)
			}
			d := result.Decision
			wantStatus := rpc.Corroborated
			if n == 1 {
				wantStatus = rpc.Forwarded
			}
			if d.Status != wantStatus || d.Prepared == nil || d.Prepared.Method != methods.MethodChainID || d.Adjudication.Basis != n || d.Adjudication.Required != n || len(d.Sources) != n || len(d.Support) != n {
				t.Fatalf("native decision lost facts: %+v", d)
			}
			for i, count := range calls {
				if count.Load() != 2 {
					t.Fatalf("source %d identity/business count=%d", i, count.Load())
				}
			}
			for _, source := range c.Sources() {
				if source.Health.Successes != 1 || source.Health.Failures != 0 {
					t.Fatalf("source health: %+v", source.Health)
				}
			}
			assertMemoryIdle(t, c)
			if c.runtime.CallMemoryUsage().PeakReservedBytes != clientMemoryPolicy(n).CapacityBytes {
				t.Fatal("public call bypassed reservation")
			}
			cancel()
			if value.Int64() != 1 || d.Status != wantStatus || len(d.Value) == 0 || result.Err != nil {
				t.Fatal("late cancellation rewrote returned result")
			}
		})
	}
}

func TestClientCallMemoryQueuesBeforeHTTPAndCancelsWithoutRefund(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	defer once.Do(func() { close(release) })
	url, calls := memoryHTTP(t, func(w http.ResponseWriter, r *http.Request, id json.RawMessage, count int32) {
		if count == 2 {
			close(entered)
			select {
			case <-release:
			case <-r.Context().Done():
				return
			}
		}
		memoryHTTPResult(w, id)
	})
	c, err := openWithCallMemory(Config{ChainID: 1, Endpoints: []string{url}}, clientMemoryPolicy(1))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)
	first := make(chan error, 1)
	go func() { _, _, err := c.ChainID(t.Context()); first <- err }()
	memoryReceive(t, entered)
	queuedCtx, cancel := context.WithCancel(t.Context())
	defer cancel()
	second := make(chan error, 1)
	go func() {
		_, result, err := c.ChainID(queuedCtx)
		if result.Err != err { //nolint:errorlint // Return, committed result and capture must share the exact error instance; equivalence would hide replacement.
			t.Error("queued error delivery mismatch")
		}
		second <- err
	}()
	waitMemoryState(t, c, func(u runtime.CallMemoryUsage) bool { return u.Waiters == 1 && u.Entries == 2 })
	value, result, err := c.ChainID(t.Context())
	if value != nil || !errors.Is(err, rpc.ErrMemoryBudget) || result.Err != err || result.Decision == nil || result.Decision.Adjudication.Reason != rpc.ReasonResourceLimit || result.Decision.Prepared != nil { //nolint:errorlint // Return, committed result and capture must share the exact error instance; equivalence would hide replacement.
		t.Fatalf("entry rejection: %v %+v %v", value, result, err)
	}
	if calls.Load() != 2 {
		t.Fatalf("queued/rejected call sent HTTP: %d", calls.Load())
	}
	cancel()
	if err := memoryReceive(t, second); !errors.Is(err, context.Canceled) {
		t.Fatalf("queue cancel: %v", err)
	}
	if u := c.runtime.CallMemoryUsage(); u.Entries != 1 || u.Waiters != 0 || u.ReservedBytes != clientMemoryPolicy(1).CapacityBytes {
		t.Fatalf("queue cancellation refunded active root: %+v", u)
	}
	once.Do(func() { close(release) })
	if err := memoryReceive(t, first); err != nil {
		t.Fatal(err)
	}
	assertMemoryIdle(t, c)
	if _, _, err := c.ChainID(t.Context()); err != nil {
		t.Fatalf("next public call failed: %v", err)
	}
	if calls.Load() != 3 {
		t.Fatalf("next call/request count=%d", calls.Load())
	}
	assertMemoryIdle(t, c)
}

func TestClientCallMemoryTypedOwnerSurvivesClose(t *testing.T) {
	c, calls := memoryClient(t, 1, clientMemoryPolicy(1), nil)
	typed, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	defer once.Do(func() { close(release) })
	type completed struct {
		value  *big.Int
		result CallResult
		err    error
	}
	done := make(chan completed, 1)
	go func() {
		value, result, err := executeOperation(c, t.Context(), runtime.CallEntryNativeRead, methods.MethodChainID, func(e *execution) (*big.Int, CallResult, error) {
			value, result, err := readMemoryChainID(e)
			if err != nil || value == nil {
				t.Errorf("real typed conversion: %v / %v", value, err)
			}
			close(typed)
			<-release
			return value, result, err
		})
		done <- completed{value, result, err}
	}()
	memoryReceive(t, typed)
	closed := make(chan struct{})
	go func() { c.Close(); close(closed) }()
	memoryReceive(t, closed)
	if u := c.runtime.CallMemoryUsage(); !u.Closed || u.ReservedBytes == 0 || u.Entries != 1 {
		t.Fatalf("Close released live typed root: %+v", u)
	}
	if _, _, err := c.ChainID(t.Context()); !errors.Is(err, ErrPoolClosed) {
		t.Fatalf("post-Close call: %v", err)
	}
	if calls[0].Load() != 2 {
		t.Fatal("closed call contacted source")
	}
	once.Do(func() { close(release) })
	out := memoryReceive(t, done)
	if out.value != nil || !errors.Is(out.err, ErrPoolClosed) || out.result.Err != out.err || out.result.Decision.Status != rpc.Unknown || out.result.Decision.Value != nil || out.result.Decision.Prepared == nil { //nolint:errorlint // Return, committed result and capture must share the exact error instance; equivalence would hide replacement.
		t.Fatalf("Close final commit: %+v", out)
	}
	assertMemoryIdle(t, c)
}

func TestClientCallMemoryFinalCancellationKeepsObservedFacts(t *testing.T) {
	c, _ := memoryClient(t, 2, clientMemoryPolicy(2), nil)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var observed *rpc.Decision
	value, result, err := executeOperation(c, ctx, runtime.CallEntryNativeRead, methods.MethodChainID, func(e *execution) (*big.Int, CallResult, error) {
		value, result, err := readMemoryChainID(e)
		if err != nil || value == nil {
			t.Fatalf("actual typed conversion: %v / %v", value, err)
		}
		observed = result.Decision
		cancel()
		if u := c.runtime.CallMemoryUsage(); u.ReservedBytes == 0 {
			t.Fatal("cancel refunded before root exit")
		}
		return value, result, err
	})
	if value != nil || !errors.Is(err, context.Canceled) || errors.Is(err, ErrPoolClosed) || result.Err != err { //nolint:errorlint // Return, committed result and capture must share the exact error instance; equivalence would hide replacement.
		t.Fatalf("typed cancel: %v %+v %v", value, result, err)
	}
	got := result.Decision
	if got.Status != rpc.Unknown || got.Value != nil || got.Adjudication.Reason != rpc.ReasonUnassessed || got == observed || observed.Status != rpc.Corroborated || len(observed.Value) == 0 {
		t.Fatalf("final decision shell: got=%+v before=%+v", got, observed)
	}
	expected := *observed
	expected.Status, expected.Value, expected.Adjudication.Reason = rpc.Unknown, nil, rpc.ReasonUnassessed
	if !reflect.DeepEqual(*got, expected) {
		t.Fatalf("final commit changed real facts: got=%+v expected=%+v", got, expected)
	}
	assertMemoryIdle(t, c)
}

func TestClientCallMemoryFinalCancellationPreservesFirstCause(t *testing.T) {
	for _, ownerFirst := range []bool{false, true} {
		t.Run(fmt.Sprintf("owner_first=%v", ownerFirst), func(t *testing.T) {
			c, _ := memoryClient(t, 1, clientMemoryPolicy(1), nil)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			value, result, err := executeOperation(c, ctx, runtime.CallEntryNativeRead, methods.MethodChainID, func(e *execution) (*big.Int, CallResult, error) {
				value, result, err := readMemoryChainID(e)
				if err != nil {
					t.Fatalf("read before cancellation: %v", err)
				}
				if ownerFirst {
					c.Close()
					<-e.ctx.Done()
					cancel()
				} else {
					cancel()
					<-e.ctx.Done()
					c.Close()
				}
				return value, result, err
			})
			if value != nil || !errors.Is(err, context.Canceled) || errors.Is(err, ErrPoolClosed) != ownerFirst || result.Err != err { //nolint:errorlint // Return, committed result and capture must share the exact error instance; equivalence would hide replacement.
				t.Fatalf("final cause mapping: value=%v result=%+v err=%v", value, result, err)
			}
			assertMemoryIdle(t, c)
		})
	}
}

func TestClientCallMemoryCloseMarkBeforeLifecycleCallback(t *testing.T) {
	c, _ := memoryClient(t, 1, clientMemoryPolicy(1), nil)
	value, result, err := executeOperation(c, t.Context(), runtime.CallEntryNativeRead, methods.MethodChainID, func(e *execution) (*big.Int, CallResult, error) {
		value, result, err := readMemoryChainID(e)
		if err != nil {
			t.Fatal(err)
		}
		// Execute the actual first step of Close, then stop before cancelLife.
		// The closed mark is now visible while the AfterFunc has no signal yet.
		// No callback hook or scheduler timing is needed to hold this boundary.
		stop, wait := c.delivery.Seal()
		stop()
		wait()
		if e.ctx.Err() != nil || c.lifeCtx.Err() != nil {
			t.Fatal("test did not preserve the pending lifecycle signal")
		}
		return value, result, nil
	})
	if value != nil || !errors.Is(err, ErrPoolClosed) || !errors.Is(err, context.Canceled) || result.Err != err || result.Decision.Status != rpc.Unknown { //nolint:errorlint // Return, committed result and capture must share the exact error instance; equivalence would hide replacement.
		t.Fatalf("closed mark lost in-flight cause: %v %+v %v", value, result, err)
	}
	assertMemoryIdle(t, c)
}

type memoryClosingParam struct {
	client *Client
	calls  atomic.Int32
}

func (p *memoryClosingParam) MarshalJSON() ([]byte, error) {
	p.calls.Add(1)
	p.client.Close()
	return []byte(`"0x0000000000000000000000000000000000000001"`), nil
}

func TestOperationOrdinaryMarshalerCanCloseSynchronously(t *testing.T) {
	c, calls := memoryClient(t, 1, nil, nil)
	param := &memoryClosingParam{client: c}
	done := make(chan error, 1)
	go func() {
		result, err := c.Call(t.Context(), methods.MethodGetCode, param, "pending")
		if result.Err != err { //nolint:errorlint // Return, committed result and capture must share the exact error instance; equivalence would hide replacement.
			t.Error("marshaler-close result mismatch")
		}
		done <- err
	}()
	if err := memoryReceive(t, done); !errors.Is(err, ErrPoolClosed) {
		t.Fatalf("ordinary marshaler close error: %v", err)
	}
	if param.calls.Load() != 1 || calls[0].Load() != 0 || !c.isClosed() {
		t.Fatalf("marshaler close: marshal=%d HTTP=%d closed=%v", param.calls.Load(), calls[0].Load(), c.isClosed())
	}
}

func TestClientCallMemoryQueueAndExecutionShareDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		policy := clientMemoryPolicy(1)
		policy.WaitTimeout = time.Minute
		c, err := openWithCallMemory(Config{ChainID: 1, Endpoints: []string{"http://unused.invalid"}}, policy)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(c.Close)
		held, _, err := c.runtime.BeginCall(t.Context(), runtime.CallEntryNativeRead, methods.MethodChainID)
		if err != nil {
			t.Fatal(err)
		}
		defer held.Release()
		start := time.Now()
		done := make(chan error, 1)
		go func() {
			_, _, err := executeOperation(c, context.Background(), runtime.CallEntryNativeRead, methods.MethodChainID, func(e *execution) (int, CallResult, error) {
				deadline, ok := e.ctx.Deadline()
				if !ok || deadline.Sub(start) != 30*time.Second {
					t.Errorf("operation deadline reset after queue: %v, %v", deadline.Sub(start), ok)
				}
				<-e.ctx.Done()
				return 1, CallResult{}, nil
			})
			done <- err
		}()
		synctest.Wait()
		if u := c.runtime.CallMemoryUsage(); u.Waiters != 1 {
			t.Fatalf("call did not queue: %+v", u)
		}
		time.Sleep(20 * time.Second) // virtual time, not a wall-clock scheduling guess
		held.Release()
		synctest.Wait()
		if u := c.runtime.CallMemoryUsage(); u.Waiters != 0 || u.Entries != 1 {
			t.Fatalf("queued call did not acquire: %+v", u)
		}
		if err := <-done; !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("total deadline result: %v", err)
		}
		if elapsed := time.Since(start); elapsed != 30*time.Second {
			t.Fatalf("queue reset total deadline: %v", elapsed)
		}
		assertMemoryIdle(t, c)
	})
}

type memoryRecorder func(observe.DecisionEvent)

func (f memoryRecorder) RecordDecision(e observe.DecisionEvent) { f(e) }

func TestClientCallMemoryRecorderCanCloseSynchronously(t *testing.T) {
	var c *Client
	callbackUsage := make(chan runtime.CallMemoryUsage, 1)
	recorder := memoryRecorder(func(observe.DecisionEvent) { c.Close(); callbackUsage <- c.runtime.CallMemoryUsage() })
	c, _ = memoryClient(t, 1, clientMemoryPolicy(1), recorder)
	done := make(chan error, 1)
	go func() {
		_, result, err := c.ChainID(t.Context())
		if result.Err != err { //nolint:errorlint // Return, committed result and capture must share the exact error instance; equivalence would hide replacement.
			t.Error("recorder-close result mismatch")
		}
		done <- err
	}()
	if u := memoryReceive(t, callbackUsage); !u.Closed || u.ReservedBytes == 0 {
		t.Fatalf("recorder callback lost ownership: %+v", u)
	}
	if err := memoryReceive(t, done); !errors.Is(err, ErrPoolClosed) {
		t.Fatalf("recorder-close error=%v", err)
	}
	assertMemoryIdle(t, c)
}

func TestClientCallMemoryUnsupportedEntriesRejectBeforePreparation(t *testing.T) {
	c, calls := memoryClient(t, 1, clientMemoryPolicy(1), nil)
	param := &sampleChangingParam{}
	if result, err := c.Call(t.Context(), methods.MethodGetCode, param, "pending"); !errors.Is(err, rpc.ErrInvalidRequest) || result.Err != err { //nolint:errorlint // Return, committed result and capture must share the exact error instance; equivalence would hide replacement.
		t.Fatalf("generic call: %+v / %v", result, err)
	}
	if _, _, err := c.SyncProgress(t.Context()); !errors.Is(err, rpc.ErrInvalidRequest) {
		t.Fatalf("undeclared Dynamic workload: %v", err)
	}
	if _, err := c.Sample(t.Context(), methods.MethodChainID, param); !errors.Is(err, rpc.ErrInvalidRequest) {
		t.Fatalf("sample: %v", err)
	}
	if _, err := c.SubscribeNewHead(t.Context()); !errors.Is(err, rpc.ErrInvalidRequest) {
		t.Fatalf("subscription: %v", err)
	}
	if _, err := c.SendRawTransaction(t.Context(), nil); !errors.Is(err, rpc.ErrInvalidRequest) {
		t.Fatalf("write: %v", err)
	}
	if param.calls.Load() != 0 || calls[0].Load() != 0 || len(c.Status().Subscriptions) != 0 {
		t.Fatal("unsupported entry prepared, dialed or registered a subscription")
	}
	ctx, capture := WithResult(t.Context())
	result, err := c.Call(ctx, methods.MethodGetCode)
	if !errors.Is(err, rpc.ErrInvalidRequest) || result.Err != err { //nolint:errorlint // Return, committed result and capture must share the exact error instance; equivalence would hide replacement.
		t.Fatalf("capture rejection: %+v / %v", result, err)
	}
	published, ok, captureErr := capture.Result()
	if !ok || captureErr != nil || published.Err != err || published.Decision == nil { //nolint:errorlint // Return, committed result and capture must share the exact error instance; equivalence would hide replacement.
		t.Fatalf("rejection did not publish actual result: %+v %v %v", published, ok, captureErr)
	}
	_, _ = c.Call(ctx, methods.MethodGetCode)
	if _, ok, err := capture.Result(); ok || !errors.Is(err, ErrCaptureReused) {
		t.Fatalf("capture reuse changed: %v %v", ok, err)
	}
	materialCtx, err := WithSourceEvidence(t.Context(), 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	material, err := c.Call(materialCtx, methods.MethodGetCode)
	if !errors.Is(err, rpc.ErrInvalidRequest) || material.SourceEvidence != nil {
		t.Fatalf("material initialized on rejection: %+v / %v", material, err)
	}
	if calls[0].Load() != 0 || c.runtime.CallMemoryUsage().PeakReservedBytes != 0 {
		t.Fatal("unsupported diagnostics reached admission or network")
	}
	assertMemoryIdle(t, c)
}

func TestClientCallMemoryCleanupOnPanicAndFailure(t *testing.T) {
	c, _ := memoryClient(t, 1, clientMemoryPolicy(1), nil)
	func() {
		defer func() {
			if recover() != "root panic" {
				t.Error("panic was not propagated")
			}
		}()
		_, _, _ = executeOperation(c, t.Context(), runtime.CallEntryNativeRead, methods.MethodChainID, func(*execution) (int, CallResult, error) { panic("root panic") })
	}()
	assertMemoryIdle(t, c)
	failure := errors.New("body failure")
	_, result, err := executeOperation(c, t.Context(), runtime.CallEntryNativeRead, methods.MethodChainID, func(*execution) (int, CallResult, error) { return 0, CallResult{}, failure })
	if err != failure || result.Err != err { //nolint:errorlint // Return, committed result and capture must share the exact error instance; equivalence would hide replacement.
		t.Fatalf("failure delivery: %+v / %v", result, err)
	}
	assertMemoryIdle(t, c)
}

func TestClientCallMemoryReceiveCeilingsReachIdentityAndBusiness(t *testing.T) {
	for _, oversized := range []int32{1, 2} {
		t.Run(fmt.Sprintf("request=%d", oversized), func(t *testing.T) {
			url, calls := memoryHTTP(t, func(w http.ResponseWriter, _ *http.Request, id json.RawMessage, count int32) {
				if count == oversized {
					_, _ = fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"unknown":"%s","result":"0x1"}`, id, strings.Repeat("x", 2048))
					return
				}
				memoryHTTPResult(w, id)
			})
			c, err := openWithCallMemory(Config{ChainID: 1, Endpoints: []string{url}}, clientMemoryPolicy(1))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(c.Close)
			value, result, err := c.ChainID(t.Context())
			// This asserts reception and ownership, not the deferred source-level
			// resource-result matrix or its eventual business error category.
			if value != nil || err == nil || result.Err != err || result.Decision == nil { //nolint:errorlint // Return, committed result and capture must share the exact error instance; equivalence would hide replacement.
				t.Fatalf("oversized response accepted: %v %+v %v", value, result, err)
			}
			if calls.Load() != oversized {
				t.Fatalf("local rejection retried or reached business: %d", calls.Load())
			}
			for _, source := range c.Sources() {
				if source.Health.Successes != 0 || source.Health.Failures != 0 {
					t.Fatalf("local cap changed health: %+v", source.Health)
				}
			}
			assertMemoryIdle(t, c)
		})
	}
}
