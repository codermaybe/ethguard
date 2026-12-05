package client

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/codermaybe/ethguard/internal/rpccall/methods"
	"github.com/codermaybe/ethguard/internal/runtime"
	"github.com/codermaybe/ethguard/rpc"
)

// memoryEntryOwner observes the public Context.AfterFunc extension point.
// Hiding Value prevents context from bypassing the wrapper to find the base
// cancel context. It does not inspect the standard library's children map.
type memoryEntryOwner struct {
	context.Context
	gate                        <-chan struct{}
	mu                          sync.Mutex
	active, peak, registrations int
}

func (*memoryEntryOwner) Value(any) any { return nil }

func (o *memoryEntryOwner) AfterFunc(callback func()) func() bool {
	o.mu.Lock()
	o.active++
	o.registrations++
	o.peak = max(o.peak, o.active)
	o.mu.Unlock()
	if o.gate != nil {
		<-o.gate
	}
	var once sync.Once
	finish := func() {
		once.Do(func() {
			o.mu.Lock()
			o.active--
			o.mu.Unlock()
		})
	}
	stop := context.AfterFunc(o.Context, func() {
		defer finish()
		callback()
	})
	return func() bool {
		stopped := stop()
		if stopped {
			finish()
		}
		return stopped
	}
}

func (o *memoryEntryOwner) counts() (active, peak, registrations int) {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.active, o.peak, o.registrations
}

func memoryEntryClient(t *testing.T, policy *runtime.CallMemoryPolicy) *Client {
	t.Helper()
	c, err := openWithCallMemory(Config{ChainID: 1, Endpoints: []string{"http://unused.invalid"}}, policy)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)
	return c
}

func TestMemoryEntryOwnerRegistrationsStayWithinEntryLimit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		policy := clientMemoryPolicy(1)
		c := memoryEntryClient(t, policy)
		register := make(chan struct{})
		owner := &memoryEntryOwner{Context: c.lifeCtx, gate: register}
		c.lifeCtx = owner
		var bodyCalls atomic.Int32
		const attempts = 20
		done := make(chan error, attempts)
		for range attempts {
			go func() {
				_, _, err := executeOperation(c, context.Background(), runtime.CallEntryNativeQuantity, methods.MethodChainID, func(*execution) (int, CallResult, error) {
					bodyCalls.Add(1)
					return 1, CallResult{}, nil
				})
				done <- err
			}()
		}
		synctest.Wait()
		active, peak, registrations := owner.counts()
		usage, rejected := c.runtime.CallMemoryUsage(), len(done)
		// Release the registration barrier before reporting failures so a
		// broken entry order cannot leave the test's goroutines stranded.
		close(register)
		synctest.Wait()
		if active != policy.MaxCalls || peak != policy.MaxCalls || registrations != policy.MaxCalls || rejected != attempts-policy.MaxCalls {
			t.Errorf("unadmitted callers registered owner callbacks: active=%d peak=%d registrations=%d rejected=%d", active, peak, registrations, rejected)
		}
		if usage.Entries != policy.MaxCalls || usage.ReservedBytes != 0 || usage.Waiters != 0 {
			t.Errorf("registration was not between entry and byte admission: %+v", usage)
		}
		succeeded := 0
		for range attempts {
			if err := <-done; err == nil {
				succeeded++
			} else if !errors.Is(err, rpc.ErrMemoryBudget) {
				t.Errorf("entry rejection changed category: %v", err)
			}
		}
		if succeeded != policy.MaxCalls || bodyCalls.Load() != int32(policy.MaxCalls) {
			t.Errorf("entry rejection reached the operation body: successful=%d bodies=%d", succeeded, bodyCalls.Load())
		}
		if active, peak, _ := owner.counts(); active != 0 || peak > policy.MaxCalls {
			t.Errorf("owner registration cleanup or bound failed: active=%d peak=%d", active, peak)
		}
		assertMemoryIdle(t, c)
	})
}

func TestMemoryEntryQueuedCancellationPreservesFirstCause(t *testing.T) {
	for _, ownerFirst := range []bool{false, true} {
		name := "caller first"
		if ownerFirst {
			name = "owner first"
		}
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				policy := clientMemoryPolicy(1)
				c := memoryEntryClient(t, policy)
				held, _, err := c.runtime.BeginCall(t.Context(), runtime.CallEntryNativeQuantity, methods.MethodChainID)
				if err != nil {
					t.Fatal(err)
				}
				defer held.Release()
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				var bodies atomic.Int32
				done := make(chan error, 1)
				go func() {
					_, result, err := executeOperation(c, ctx, runtime.CallEntryNativeQuantity, methods.MethodChainID, func(*execution) (int, CallResult, error) {
						bodies.Add(1)
						return 1, CallResult{}, nil
					})
					if result.Err != err { //nolint:errorlint // Return, committed result and capture must share the exact error instance; equivalence would hide replacement.
						t.Error("completion and returned error disagree")
					}
					done <- err
				}()
				synctest.Wait()
				if got := c.runtime.CallMemoryUsage(); got.Waiters != 1 || got.Entries != 2 {
					t.Fatalf("call did not queue: %+v", got)
				}
				// Run the first two actual Close steps, leaving runtime.Close
				// and memoryBudget.Close pending throughout both cancellations.
				closeOwner := func() {
					stop, wait := c.delivery.Seal()
					c.cancelLife(ErrPoolClosed)
					stop()
					wait()
				}
				if ownerFirst {
					closeOwner()
					synctest.Wait()
					cancel()
				} else {
					cancel()
					synctest.Wait()
					closeOwner()
				}
				synctest.Wait()
				err = <-done
				if !errors.Is(err, context.Canceled) || errors.Is(err, ErrPoolClosed) != ownerFirst || errors.Is(err, rpc.ErrMemoryBudget) {
					t.Fatalf("queued cancellation lost its first cause: ownerFirst=%v err=%v", ownerFirst, err)
				}
				if got := c.runtime.CallMemoryUsage(); got.Closed || got.Entries != 1 || got.Waiters != 0 || got.ReservedBytes != policy.CapacityBytes || bodies.Load() != 0 {
					t.Fatalf("queue exit depended on budget Close or released active work: %+v bodies=%d", got, bodies.Load())
				}
				held.Release()
				assertMemoryIdle(t, c)
			})
		})
	}
}

func TestMemoryEntryOwnerRegistrationTimeConsumesTotalDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := memoryEntryClient(t, clientMemoryPolicy(1))
		register := make(chan struct{})
		c.lifeCtx = &memoryEntryOwner{Context: c.lifeCtx, gate: register}
		start := time.Now()
		done := make(chan error, 1)
		go func() {
			_, _, err := executeOperation(c, context.Background(), runtime.CallEntryNativeQuantity, methods.MethodChainID, func(e *execution) (int, CallResult, error) {
				if deadline, ok := e.ctx.Deadline(); !ok || deadline.Sub(start) != 30*time.Second {
					t.Errorf("owner attachment reset the total deadline: %v / %v", deadline.Sub(start), ok)
				}
				<-e.ctx.Done()
				return 1, CallResult{}, nil
			})
			done <- err
		}()
		synctest.Wait()
		time.Sleep(20 * time.Second)
		close(register)
		synctest.Wait()
		if err := <-done; !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("operation deadline: %v", err)
		}
		if elapsed := time.Since(start); elapsed != 30*time.Second {
			t.Fatalf("entry stage was excluded from the total deadline: %v", elapsed)
		}
		assertMemoryIdle(t, c)
	})
}

func TestMemoryEntryCloseDuringOwnerAttachmentReleasesAfterExit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := memoryEntryClient(t, clientMemoryPolicy(1))
		register := make(chan struct{})
		owner := &memoryEntryOwner{Context: c.lifeCtx, gate: register}
		c.lifeCtx = owner
		var bodies atomic.Int32
		done := make(chan error, 1)
		go func() {
			_, _, err := executeOperation(c, context.Background(), runtime.CallEntryNativeQuantity, methods.MethodChainID, func(*execution) (int, CallResult, error) {
				bodies.Add(1)
				return 1, CallResult{}, nil
			})
			done <- err
		}()
		synctest.Wait()
		c.Close()
		usage := c.runtime.CallMemoryUsage()
		close(register)
		synctest.Wait()
		if !usage.Closed || usage.Entries != 1 || usage.ReservedBytes != 0 {
			t.Errorf("Close refunded the root still attaching its owner: %+v", usage)
		}
		if err := <-done; !errors.Is(err, ErrPoolClosed) || errors.Is(err, rpc.ErrMemoryBudget) {
			t.Errorf("entry-stage Close rejection: %v", err)
		}
		if bodies.Load() != 0 {
			t.Error("closed entry reached the operation body")
		}
		if active, _, _ := owner.counts(); active != 0 {
			t.Errorf("owner callback leaked after entry exit: %d", active)
		}
		assertMemoryIdle(t, c)
	})
}

type memoryEntryPanickingOwner struct{ context.Context }

func (*memoryEntryPanickingOwner) Value(any) any { return nil }
func (*memoryEntryPanickingOwner) AfterFunc(func()) func() bool {
	panic("owner attachment panic")
}

func TestMemoryEntryOwnerAttachmentPanicReleasesEntry(t *testing.T) {
	c := memoryEntryClient(t, clientMemoryPolicy(1))
	originalOwner := c.lifeCtx
	c.lifeCtx = &memoryEntryPanickingOwner{Context: originalOwner}
	func() {
		defer func() {
			if got := recover(); got != "owner attachment panic" {
				t.Errorf("owner attachment panic was not preserved: %v", got)
			}
		}()
		_, _, _ = executeOperation(c, t.Context(), runtime.CallEntryNativeQuantity, methods.MethodChainID, func(*execution) (int, CallResult, error) {
			t.Error("panicking owner attachment reached the operation body")
			return 1, CallResult{}, nil
		})
	}()
	assertMemoryIdle(t, c)
	c.lifeCtx = originalOwner
	value, _, err := executeOperation(c, t.Context(), runtime.CallEntryNativeQuantity, methods.MethodChainID, func(*execution) (int, CallResult, error) {
		return 7, CallResult{}, nil
	})
	if err != nil || value != 7 {
		t.Fatalf("panic left an unusable entry: value=%d err=%v", value, err)
	}
	assertMemoryIdle(t, c)
}
