package client

import (
	"context"
	"encoding/json"
	"errors"
	"math/big"
	"reflect"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/codermaybe/ethguard/internal/rpccall/methods"
	"github.com/codermaybe/ethguard/internal/rpccall/sourcecapture"
	"github.com/codermaybe/ethguard/internal/runtime"
	"github.com/codermaybe/ethguard/internal/sources/pool"
	"github.com/codermaybe/ethguard/observe"
	"github.com/codermaybe/ethguard/rpc"
)

const clientEvidenceLimit = 4096

func clientEvidencePolicy(t *testing.T, duplex bool, evidenceRoots int) (*runtime.CallMemoryPolicy, uint64) {
	t.Helper()
	amount, err := sourcecapture.ControlledWorksetBytes(sourcecapture.Config{BudgetBytes: clientEvidenceLimit})
	if err != nil {
		t.Fatal(err)
	}
	policy := nativeMemoryPolicy(1)
	policy.BaselineBytes = clientResidentBaseline
	policy.CapacityBytes += policy.BaselineBytes
	if duplex {
		policy = clientDuplexMemoryPolicy()
	}
	// Two complete roots can coexist. WithResult delivery is included in the
	// same explicit fixture A whether optional evidence is off, full or empty.
	policy.CapacityBytes += clientWorksetAmount(policy.Small, 1)
	policy.MaxCalls, policy.MaxWaiters = 4, 2
	policy.EvidenceBytes = uint64(evidenceRoots) * amount
	policy.CapacityBytes += policy.EvidenceBytes
	return policy, amount
}

func evidenceContext(t *testing.T, ctx context.Context) (context.Context, *ResultCapture) {
	t.Helper()
	ctx, err := WithSourceEvidence(ctx, clientEvidenceLimit)
	if err != nil {
		t.Fatal(err)
	}
	return WithResult(ctx)
}

func evidenceCapture(t *testing.T, capture *ResultCapture) CallResult {
	t.Helper()
	result, ok, err := capture.Result()
	if !ok || err != nil {
		t.Fatalf("capture completion: published=%v err=%v", ok, err)
	}
	return result
}

func assertEvidenceIdle(t *testing.T, c *Client) {
	t.Helper()
	assertMemoryIdle(t, c)
	if usage := c.runtime.CallMemoryUsage(); usage.EvidenceReservedBytes != 0 {
		t.Fatalf("root kept optional evidence: %+v", usage)
	}
}

func TestMemoryEvidenceRealTransportsKeepMandatoryAdmissionAndBusiness(t *testing.T) {
	for _, transport := range []string{"http", "wss", "ipc"} {
		t.Run(transport, func(t *testing.T) {
			for _, mode := range []string{"off", "funded", "zero", "full"} {
				t.Run(mode, func(t *testing.T) {
					var endpoint string
					if transport == "http" {
						endpoint, _ = memoryHTTP(t, nil)
					} else {
						endpoint, _ = clientHeadMemoryPeer(t, transport, nil)
					}
					roots := 1
					if mode == "zero" {
						roots = 0
					}
					policy, amount := clientEvidencePolicy(t, transport != "http", roots)
					c, err := openWithCallMemory(Config{ChainID: 1, Endpoints: []string{endpoint}}, policy)
					if err != nil {
						t.Fatal(err)
					}
					t.Cleanup(c.Close)
					var holder *runtime.CallReservation
					if mode == "full" {
						holder, _, err = c.runtime.BeginCall(t.Context(), runtime.CallEntryNativeRead, methods.MethodChainID)
						if err != nil {
							t.Fatal(err)
						}
						defer holder.Release()
						if _, err := holder.PrepareEvidence(t.Context(), sourcecapture.Config{BudgetBytes: clientEvidenceLimit}); err != nil {
							t.Fatal(err)
						}
					}
					ctx, capture := WithResult(t.Context())
					if mode != "off" {
						ctx, err = WithSourceEvidence(ctx, clientEvidenceLimit)
						if err != nil {
							t.Fatal(err)
						}
					}
					var owner *execution
					value, result, err := executeOperation(c, ctx, runtime.CallEntryNativeRead, methods.MethodChainID, func(e *execution) (*big.Int, CallResult, error) {
						owner = e
						if _, err := e.reservation.CheckInput(methods.MethodChainID, nil); err != nil {
							return nil, CallResult{}, err
						}
						value, result, err := readQuantityExec(e.ctx, c, e.reservation, methods.MethodChainID)
						wantA, wantEntries := clientWorksetAmount(policy.Small, 1), 1
						if holder != nil {
							wantA, wantEntries = 2*clientWorksetAmount(policy.Small, 1), 2
						}
						wantE := uint64(0)
						if mode == "funded" || mode == "full" {
							wantE = amount
						}
						if usage := c.runtime.CallMemoryUsage(); usage.ReservedBytes != wantA || usage.Entries != wantEntries || usage.EvidenceReservedBytes != wantE {
							t.Errorf("evidence changed complete root admission: %+v", usage)
						}
						return value, result, err
					})
					if err != nil || value == nil || value.Uint64() != 1 || result.Decision == nil || result.Decision.Status != rpc.Forwarded || result.Decision.Adjudication.Reason != rpc.ReasonAccepted {
						t.Fatalf("evidence changed real native delivery: value=%v result=%+v err=%v", value, result, err)
					}
					captured := evidenceCapture(t, capture)
					if !reflect.DeepEqual(captured, result) || captured.Decision == result.Decision {
						t.Fatal("direct/captured delivery differs or aliases")
					}
					switch mode {
					case "off":
						if result.SourceEvidence != nil {
							t.Fatal("WithResult alone created raw evidence")
						}
					case "funded":
						if result.SourceEvidence == nil || len(result.SourceEvidence.Raw) != 1 || result.SourceEvidence.Bytes == 0 || result.SourceEvidence.Truncated {
							t.Fatalf("funded source evidence missing: %+v", result.SourceEvidence)
						}
						result.SourceEvidence.Raw[0].Value[0] = '!'
						if evidenceCapture(t, capture).SourceEvidence.Raw[0].Value[0] == '!' {
							t.Fatal("direct evidence aliases captured bytes")
						}
					default:
						if result.SourceEvidence == nil || result.SourceEvidence.Limit != clientEvidenceLimit || result.SourceEvidence.Bytes != 0 || len(result.SourceEvidence.Raw)+len(result.SourceEvidence.Fields) != 0 || !result.SourceEvidence.Truncated || result.SourceEvidence.Dropped == 0 {
							t.Fatalf("zero optional E affected retention contract: %+v", result.SourceEvidence)
						}
					}
					if owner.sourceCapture != nil || owner.ctx != nil || owner.cancel != nil {
						t.Fatal("completed root kept private capture/context references")
					}
					if holder != nil {
						if usage := c.runtime.CallMemoryUsage(); usage.EvidenceReservedBytes != amount || usage.Entries != 1 {
							t.Fatalf("root refunded the other capture: %+v", usage)
						}
						holder.Release()
					}
					assertEvidenceIdle(t, c)
					c.Close()
					if transport != "http" {
						waitMemoryState(t, c, func(u runtime.CallMemoryUsage) bool { return u.Residents == 0 })
					}
					if usage := c.runtime.CallMemoryUsage(); usage.TotalReservedBytes != policy.BaselineBytes+policy.EvidenceBytes {
						t.Fatalf("real transport exit leaked ownership: %+v", usage)
					}
				})
			}
		})
	}
}

func TestMemoryEvidenceForeignCaptureRejectedBeforeAdmission(t *testing.T) {
	policy, _ := clientEvidencePolicy(t, false, 1)
	c, requests := memoryClient(t, 1, policy, nil)
	foreign := sourcecapture.New(sourcecapture.Config{BudgetBytes: clientEvidenceLimit})
	ctx, capture := evidenceContext(t, sourcecapture.WithCapture(t.Context(), foreign))
	value, result, err := c.ChainID(ctx)
	if value != nil || !errors.Is(err, rpc.ErrInvalidRequest) || result.SourceEvidence != nil || result.Decision == nil || result.Decision.Prepared != nil {
		t.Fatalf("foreign capture reached root: %+v / %v", result, err)
	}
	if requests[0].Load() != 0 || c.runtime.CallMemoryUsage().PeakReservedBytes != 0 || len(foreign.Snapshot().Raw) != 0 || foreign.Snapshot().Dropped != 0 {
		t.Fatal("foreign capture caused work before rejection")
	}
	if got := evidenceCapture(t, capture); got.Err != err || got.SourceEvidence != nil { //nolint:errorlint // Return, committed result and capture must share the exact error instance; equivalence would hide replacement.
		t.Fatal("bounded rejection lost result capture")
	}
	assertEvidenceIdle(t, c)
	ordinary, _ := memoryClient(t, 1, nil, nil)
	decision, err := ordinary.runtime.Read(sourcecapture.WithCapture(t.Context(), foreign), rpc.Request{Method: methods.MethodChainID}, nil)
	if err != nil || decision == nil || len(foreign.Snapshot().Raw) != 1 {
		t.Fatalf("ordinary direct Read changed capture semantics: %+v / %v", decision, err)
	}
}

func TestMemoryEvidenceConcurrentRootsOwnSeparateCaptures(t *testing.T) {
	policy, amount := clientEvidencePolicy(t, false, 2)
	c, _ := memoryClient(t, 1, policy, nil)
	base, err := WithSourceEvidence(t.Context(), clientEvidenceLimit)
	if err != nil {
		t.Fatal(err)
	}
	arrived, proceed := make(chan struct{}, 2), make(chan struct{})
	unblock := sync.OnceFunc(func() { close(proceed) })
	defer unblock()
	type completed struct {
		name   string
		result CallResult
		err    error
	}
	done := make(chan completed, 2)
	for _, name := range []string{"first", "second"} {
		go func() {
			_, result, err := executeOperation(c, base, runtime.CallEntryNativeRead, methods.MethodChainID, func(e *execution) (*big.Int, CallResult, error) {
				if _, err := e.reservation.CheckInput(methods.MethodChainID, nil); err != nil {
					return nil, CallResult{}, err
				}
				value, result, err := readQuantityExec(e.ctx, c, e.reservation, methods.MethodChainID)
				if err != nil {
					return nil, result, err
				}
				release, err := e.reservation.AcquireProcessing(e.ctx)
				if err != nil {
					return nil, result, err
				}
				e.sourceCapture.Record("test-root", methods.MethodChainID, rpc.SourceRef{ID: name}, []byte(`"root"`), "")
				release()
				arrived <- struct{}{}
				<-proceed
				return value, result, nil
			})
			done <- completed{name, result, err}
		}()
	}
	memoryReceive(t, arrived)
	memoryReceive(t, arrived)
	if usage := c.runtime.CallMemoryUsage(); usage.Entries != 2 || usage.ReservedBytes != 2*clientWorksetAmount(nativeMemoryPolicy(1).Small, 1) || usage.EvidenceReservedBytes != 2*amount {
		t.Fatalf("concurrent evidence shares ownership: %+v", usage)
	}
	unblock()
	for range 2 {
		out := memoryReceive(t, done)
		if out.err != nil || out.result.SourceEvidence == nil {
			t.Fatalf("concurrent root delivery: %v", out.err)
		}
		markers := 0
		for _, raw := range out.result.SourceEvidence.Raw {
			if raw.Stage == "test-root" {
				markers++
				if raw.Source.ID != out.name {
					t.Fatal("another root's evidence escaped its capture")
				}
			}
		}
		if markers != 1 {
			t.Fatalf("root markers=%d", markers)
		}
	}
	assertEvidenceIdle(t, c)
}

func TestMemoryEvidenceCanceledBodyStillCopiesObservedFacts(t *testing.T) {
	policy, _ := clientEvidencePolicy(t, false, 1)
	c, _ := memoryClient(t, 1, policy, nil)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	ctx, capture := evidenceContext(t, ctx)
	var observed *rpc.Decision
	value, result, err := executeOperation(c, ctx, runtime.CallEntryNativeRead, methods.MethodChainID, func(e *execution) (*big.Int, CallResult, error) {
		if _, err := e.reservation.CheckInput(methods.MethodChainID, nil); err != nil {
			return nil, CallResult{}, err
		}
		value, result, err := readQuantityExec(e.ctx, c, e.reservation, methods.MethodChainID)
		observed = result.Decision
		cancel()
		return value, result, err
	})
	captured := evidenceCapture(t, capture)
	if value != nil || !errors.Is(err, context.Canceled) || result.Err != err || captured.Err != err || observed == nil || observed.Value == nil || observed.Status != rpc.Forwarded { //nolint:errorlint // Return, committed result and capture must share the exact error instance; equivalence would hide replacement.
		t.Fatalf("canceled body delivery: value=%v result=%+v err=%v", value, result, err)
	}
	if result.Decision == observed || result.Decision.Status != rpc.Unknown || result.Decision.Value != nil || result.Decision.Adjudication.Reason != rpc.ReasonUnassessed || !reflect.DeepEqual(captured, result) || captured.Decision == result.Decision || result.SourceEvidence == nil || len(result.SourceEvidence.Raw) != 1 {
		t.Fatal("already-canceled body omitted isolated facts/evidence")
	}
	assertEvidenceIdle(t, c)
}

// The production caller.Err commit boundary is armed only after the body.
// Cleanup's WithoutCancel never calls through to this Err. No call count,
// scheduling delay or production test hook decides when the marker is added.
type evidenceCommitContext struct {
	context.Context
	armed  atomic.Bool
	commit func()
}

func (c *evidenceCommitContext) Err() error {
	if c.armed.CompareAndSwap(true, false) {
		c.commit()
	}
	return c.Context.Err()
}

func TestMemoryEvidenceCommitFollowsBothPreparedCopies(t *testing.T) {
	policy, _ := clientEvidencePolicy(t, false, 1)
	c, _ := memoryClient(t, 1, policy, nil)
	base, cancel := context.WithCancel(t.Context())
	defer cancel()
	ctx := &evidenceCommitContext{Context: base}
	configured, capture := evidenceContext(t, ctx)
	var observed *rpc.Decision
	var sourceCapture *sourcecapture.Capture
	value, result, err := executeOperation(c, configured, runtime.CallEntryNativeRead, methods.MethodChainID, func(e *execution) (*big.Int, CallResult, error) {
		if _, err := e.reservation.CheckInput(methods.MethodChainID, nil); err != nil {
			return nil, CallResult{}, err
		}
		value, result, err := readQuantityExec(e.ctx, c, e.reservation, methods.MethodChainID)
		if err != nil || result.Decision == nil || len(result.Decision.Participants) == 0 {
			return nil, result, err
		}
		observed, sourceCapture = result.Decision, e.sourceCapture
		ctx.commit = func() {
			check, stop := context.WithTimeout(context.Background(), time.Second)
			defer stop()
			release, err := e.reservation.AcquireProcessing(check)
			if err != nil {
				t.Errorf("final context callback ran under D: %v", err)
			} else {
				sourceCapture.Record("after-prepare", methods.MethodChainID, rpc.SourceRef{}, []byte(`"late"`), "")
				release()
			}
			// A same-goroutine fixture mutation makes capture-copy ordering
			// observable without racing the library's actual owned graph.
			observed.Participants[0].Name = "after-prepare"
			cancel()
		}
		ctx.armed.Store(true)
		return value, result, nil
	})
	if value != nil || !errors.Is(err, context.Canceled) || result.Decision == nil || result.Decision.Value != nil {
		t.Fatalf("final cancellation delivery: %v / %v", value, err)
	}
	captured := evidenceCapture(t, capture)
	if captured.Err != err || captured.Decision.Participants[0].Name == "after-prepare" || captured.Decision.Status != rpc.Unknown || captured.Decision.Value != nil { //nolint:errorlint // Return, committed result and capture must share the exact error instance; equivalence would hide replacement.
		t.Fatal("capture copied after final cancellation or lost cancellation")
	}
	for _, evidence := range []*rpc.SourceEvidence{result.SourceEvidence, captured.SourceEvidence} {
		if evidence == nil || len(evidence.Raw) != 1 {
			t.Fatalf("snapshot did not precede commit: %+v", evidence)
		}
		if evidence.Raw[0].Stage == "after-prepare" {
			t.Fatal("late final-check evidence entered a delivery")
		}
	}
	if sourceCapture == nil || len(sourceCapture.Snapshot().Raw) != 2 || observed.Participants[0].Name != "after-prepare" {
		t.Fatal("test did not cross the final commit boundary")
	}
	assertEvidenceIdle(t, c)
}

func TestMemoryEvidenceCleanupWaitRetainsAAndEAfterCancelOrClose(t *testing.T) {
	for _, closeOwner := range []bool{false, true} {
		t.Run(map[bool]string{false: "caller", true: "owner"}[closeOwner], func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				policy, amount := clientEvidencePolicy(t, false, 1)
				c, err := openWithCallMemory(Config{ChainID: 1, Endpoints: []string{"http://unused.invalid"}}, policy)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(c.Close)
				holder, _, err := c.runtime.BeginCall(t.Context(), runtime.CallEntryNativeRead, methods.MethodChainID)
				if err != nil {
					t.Fatal(err)
				}
				defer holder.Release()
				caller, cancel := context.WithCancel(t.Context())
				defer cancel()
				ctx, capture := evidenceContext(t, caller)
				bodyReady, held := make(chan struct{}), make(chan struct{})
				type completed struct {
					value  int
					result CallResult
					err    error
				}
				done := make(chan completed, 1)
				go func() {
					value, result, err := executeOperation(c, ctx, runtime.CallEntryNativeRead, methods.MethodChainID, func(e *execution) (int, CallResult, error) {
						release, err := e.reservation.AcquireProcessing(e.ctx)
						if err != nil {
							return 0, CallResult{}, err
						}
						e.sourceCapture.Record("response", methods.MethodChainID, rpc.SourceRef{ID: "known"}, []byte(`"0x1"`), "")
						release()
						close(bodyReady)
						<-held
						return 1, captureResult(), nil
					})
					done <- completed{value, result, err}
				}()
				<-bodyReady
				release, err := holder.AcquireProcessing(t.Context())
				if err != nil {
					t.Fatal(err)
				}
				defer release()
				close(held)
				synctest.Wait()
				if closeOwner {
					c.Close()
				} else {
					cancel()
				}
				synctest.Wait()
				if usage := c.runtime.CallMemoryUsage(); usage.Entries != 2 || usage.ReservedBytes != 2*clientWorksetAmount(nativeMemoryPolicy(1).Small, 1) || usage.EvidenceReservedBytes != amount || len(done) != 0 {
					t.Fatalf("cancellation skipped cleanup D or refunded live root: %+v", usage)
				}
				release()
				synctest.Wait()
				out := <-done
				if out.value != 0 || !errors.Is(out.err, context.Canceled) || errors.Is(out.err, ErrPoolClosed) != closeOwner || out.result.SourceEvidence == nil || len(out.result.SourceEvidence.Raw) != 1 || out.result.Decision.Status != rpc.Unknown || out.result.Decision.Reference == nil {
					t.Fatalf("cleanup lost facts or cancellation: %+v", out)
				}
				if captured := evidenceCapture(t, capture); !reflect.DeepEqual(captured, out.result) || captured.Decision == out.result.Decision {
					t.Fatal("canceled cleanup did not publish independent facts")
				}
				if usage := c.runtime.CallMemoryUsage(); usage.Entries != 1 || usage.ReservedBytes != clientWorksetAmount(nativeMemoryPolicy(1).Small, 1) || usage.EvidenceReservedBytes != 0 {
					t.Fatalf("cleanup returned another root's ownership: %+v", usage)
				}
				holder.Release()
				assertEvidenceIdle(t, c)
			})
		})
	}
}

func TestMemoryEvidenceRecorderCloseKeepsOwnershipAndCompletesCapture(t *testing.T) {
	policy, amount := clientEvidencePolicy(t, false, 1)
	var c *Client
	var holder *runtime.CallReservation
	callbackUsage := make(chan runtime.CallMemoryUsage, 1)
	recorder := memoryRecorder(func(observe.DecisionEvent) {
		check, stop := context.WithTimeout(context.Background(), time.Second)
		defer stop()
		release, err := holder.AcquireProcessing(check)
		if err != nil {
			t.Errorf("Recorder ran under D: %v", err)
		} else {
			release()
		}
		c.Close()
		callbackUsage <- c.runtime.CallMemoryUsage()
	})
	c, _ = memoryClient(t, 1, policy, recorder)
	var err error
	holder, _, err = c.runtime.BeginCall(t.Context(), runtime.CallEntryNativeRead, methods.MethodChainID)
	if err != nil {
		t.Fatal(err)
	}
	defer holder.Release()
	ctx, capture := evidenceContext(t, t.Context())
	type completed struct {
		value  *big.Int
		result CallResult
		err    error
	}
	done := make(chan completed, 1)
	go func() {
		value, result, err := c.ChainID(ctx)
		done <- completed{value, result, err}
	}()
	if usage := memoryReceive(t, callbackUsage); !usage.Closed || usage.Entries != 2 || usage.ReservedBytes != 2*clientWorksetAmount(nativeMemoryPolicy(1).Small, 1) || usage.EvidenceReservedBytes != amount {
		t.Fatalf("Recorder Close refunded a live evidence root: %+v", usage)
	}
	out := memoryReceive(t, done)
	if out.value != nil || !errors.Is(out.err, ErrPoolClosed) || out.result.Err != out.err || out.result.Decision == nil || out.result.Decision.Status != rpc.Unknown || out.result.Decision.Value != nil || out.result.SourceEvidence == nil || len(out.result.SourceEvidence.Raw) != 1 { //nolint:errorlint // Return, committed result and capture must share the exact error instance; equivalence would hide replacement.
		t.Fatalf("Recorder Close lost evidence/cancellation: %+v", out)
	}
	if captured := evidenceCapture(t, capture); !reflect.DeepEqual(captured, out.result) || captured.Decision == out.result.Decision {
		t.Fatal("Recorder Close did not finish independent capture")
	}
	if usage := c.runtime.CallMemoryUsage(); usage.Entries != 1 || usage.ReservedBytes != clientWorksetAmount(nativeMemoryPolicy(1).Small, 1) || usage.EvidenceReservedBytes != 0 {
		t.Fatalf("Recorder completion refunded another root: %+v", usage)
	}
	holder.Release()
	assertEvidenceIdle(t, c)
}

func TestMemoryEvidencePublishOwnsPreparedCaptureAfterCommit(t *testing.T) {
	policy, _ := clientEvidencePolicy(t, false, 1)
	c, _ := memoryClient(t, 1, policy, nil)
	caller, cancel := context.WithCancel(t.Context())
	defer cancel()
	ctx, capture := evidenceContext(t, caller)
	reservation, _, err := c.runtime.BeginCall(ctx, runtime.CallEntryNativeRead, methods.MethodChainID)
	if err != nil {
		t.Fatal(err)
	}
	defer reservation.Release()
	sourceCapture, err := reservation.PrepareEvidence(ctx, sourcecapture.Config{BudgetBytes: clientEvidenceLimit})
	if err != nil {
		t.Fatal(err)
	}
	e := &execution{client: c, reservation: reservation, ctx: sourcecapture.WithCapture(ctx, sourceCapture), capture: capture, publishable: capture.bind(), sourceCapture: sourceCapture}
	defer e.done()
	release, err := reservation.AcquireProcessing(ctx)
	if err != nil {
		t.Fatal(err)
	}
	sourceCapture.Record("response", methods.MethodChainID, rpc.SourceRef{}, []byte(`"0x1"`), "")
	release()
	original := captureResult()
	prepared := e.prepareDelivery(original)
	if err := e.commitError(ctx); err != nil {
		t.Fatalf("uncanceled commit: %v", err)
	}
	// The real private preparation/commit/publication seam leaves only an
	// ownership transfer. Later lifecycle changes cannot rewrite that commit.
	cancel()
	c.Close()
	original.Decision.Support[0].Name = "changed-after-prepare"
	e.capture.publishOwned(prepared.captured)
	capture.mu.Lock()
	stored := capture.result
	state := capture.state
	capture.mu.Unlock()
	if state != captureCompleted || stored.Decision != prepared.captured.Decision || stored.SourceEvidence != prepared.captured.SourceEvidence {
		t.Fatal("publishOwned cloned instead of transferring prepared ownership")
	}
	if stored.Err != nil || stored.Decision.Status != rpc.Corroborated || stored.Decision.Value == nil || stored.Decision.Support[0].Name != "a" || len(stored.SourceEvidence.Raw) != 1 {
		t.Fatal("post-commit cancellation or caller mutation rewrote delivery")
	}
	first := evidenceCapture(t, capture)
	first.Decision.Value[0] = '!'
	first.SourceEvidence.Raw[0].Value[0] = '!'
	second := evidenceCapture(t, capture)
	if second.Decision.Value[0] == '!' || second.SourceEvidence.Raw[0].Value[0] == '!' {
		t.Fatal("later Result reads share their mutable material")
	}
	e.done()
	assertEvidenceIdle(t, c)
}

func TestMemoryEvidenceCaptureReusePanicAndBodyErrors(t *testing.T) {
	policy, amount := clientEvidencePolicy(t, false, 1)
	c, _ := memoryClient(t, 1, policy, nil)
	ctx, capture := evidenceContext(t, t.Context())
	for range 2 {
		if value, result, err := c.ChainID(ctx); err != nil || value == nil || result.SourceEvidence == nil {
			t.Fatalf("capture reuse changed business: %v", err)
		}
	}
	if _, ok, err := capture.Result(); ok || !errors.Is(err, ErrCaptureReused) {
		t.Fatalf("reused capture became usable: %v / %v", ok, err)
	}
	assertEvidenceIdle(t, c)
	panicCtx, aborted := evidenceContext(t, t.Context())
	func() {
		defer func() {
			if recover() != "evidence panic" {
				t.Error("evidence panic was not propagated")
			}
		}()
		_, _, _ = executeOperation(c, panicCtx, runtime.CallEntryNativeRead, methods.MethodChainID, func(e *execution) (int, CallResult, error) {
			if e.sourceCapture == nil || c.runtime.CallMemoryUsage().EvidenceReservedBytes != amount {
				t.Error("panic fixture did not hold E")
			}
			panic("evidence panic")
		})
	}()
	if _, ok, err := aborted.Result(); ok || !errors.Is(err, ErrCaptureAborted) {
		t.Fatalf("panic published a partial capture: %v / %v", ok, err)
	}
	assertEvidenceIdle(t, c)
	for _, failure := range []error{pool.ErrClosed, &evidenceOpaqueError{}} {
		bodyCtx, completed := WithResult(t.Context())
		_, result, err := executeOperation(c, bodyCtx, runtime.CallEntryNativeRead, methods.MethodChainID, func(*execution) (int, CallResult, error) {
			return 0, CallResult{}, failure
		})
		if err != failure || result.Err != failure { //nolint:errorlint // Pure delivery must retain the exact immutable or typed-nil error without invoking Is/Unwrap hooks.
			t.Fatal("uncanceled root rewrote or traversed its body error")
		}
		completed.mu.Lock()
		state, capturedError := completed.state, completed.result.Err
		completed.mu.Unlock()
		if state != captureCompleted || capturedError != failure { //nolint:errorlint // Pure delivery must retain the exact immutable or typed-nil error without invoking Is/Unwrap hooks.
			t.Fatal("pure delivery failed to share immutable error")
		}
	}
	assertEvidenceIdle(t, c)
}

type evidenceOpaqueError struct{}

func (*evidenceOpaqueError) Error() string { panic("unexpected Error") }
func (*evidenceOpaqueError) Is(error) bool { panic("unexpected Is") }
func (*evidenceOpaqueError) As(any) bool   { panic("unexpected As") }
func (*evidenceOpaqueError) Unwrap() error { panic("unexpected Unwrap") }

func TestMemoryEvidencePureDeliveryCloneOwnsOnlyDirectRevert(t *testing.T) {
	direct := &RevertError{Data: []byte{1, 2}, DataRaw: json.RawMessage(`"0x0102"`)}
	empty := &RevertError{Data: []byte{}, DataRaw: json.RawMessage(`"0x"`)}
	var nilRevert *RevertError
	opaque := &evidenceOpaqueError{}
	joined := errors.Join(opaque, direct)
	for _, err := range []error{nil, nilRevert, opaque, joined} {
		result := captureResult()
		result.Err = err
		result.ReceiptWait = &ReceiptWaitResult{LastAttempt: &ReceiptAttempt{Err: err}, LastObservation: &ReceiptAttempt{Err: err}}
		copy := result.cloneForDelivery()
		if copy.Err != err || copy.ReceiptWait.LastAttempt.Err != err || copy.ReceiptWait.LastObservation.Err != err { //nolint:errorlint // Pure delivery must retain the exact immutable or typed-nil error without invoking Is/Unwrap hooks.
			t.Fatal("pure clone replaced an immutable or typed-nil error")
		}
	}
	for _, original := range []*RevertError{direct, empty} {
		result := captureResult()
		result.Err = original
		attempt := &ReceiptAttempt{Sequence: 1, Decision: result.Decision, Err: original}
		result.ReceiptWait = &ReceiptWaitResult{LastAttempt: attempt, LastObservation: attempt}
		copy := result.cloneForDelivery()
		if copy.Decision == result.Decision || copy.SourceEvidence == result.SourceEvidence || copy.ReceiptWait.LastAttempt == copy.ReceiptWait.LastObservation || copy.ReceiptWait.LastAttempt.Decision == copy.ReceiptWait.LastObservation.Decision {
			t.Fatal("pure clone omitted a known owned graph")
		}
		for _, copiedError := range []error{copy.Err, copy.ReceiptWait.LastAttempt.Err, copy.ReceiptWait.LastObservation.Err} {
			owned, ok := copiedError.(*RevertError) //nolint:errorlint // This test asserts exact direct ownership.
			if !ok || owned == original || owned.Data == nil || string(owned.DataRaw) != string(original.DataRaw) {
				t.Fatal("direct revert data or empty DATA presence lost")
			}
			if len(owned.Data) != 0 {
				owned.Data[0] = 9
			}
			owned.DataRaw[0] = '!'
		}
		if original.DataRaw[0] != '"' || len(original.Data) != 0 && original.Data[0] != 1 {
			t.Fatal("direct revert copies alias their input")
		}
	}
}
