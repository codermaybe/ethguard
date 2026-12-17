package runtime

import (
	"context"
	"errors"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/codermaybe/ethguard/internal/sources/pool"
	"github.com/codermaybe/ethguard/rpc"
)

type laneMarshalProbe struct{ calls int }

func (p *laneMarshalProbe) MarshalJSON() ([]byte, error) {
	p.calls++
	return []byte(`"unused"`), nil
}

func TestReadUnknownMethodPrecedesSaturatedLane(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p, err := pool.NewWithMembers(1, nil)
		if err != nil {
			t.Fatal(err)
		}
		r, err := Build(Inputs{Pool: p})
		if err != nil {
			t.Fatal(err)
		}
		defer r.Close()
		var releases []func()
		for range cap(r.limiter.lightSem) {
			release, err := r.limiter.Acquire(t.Context(), LaneLight)
			if err != nil {
				t.Fatal(err)
			}
			releases = append(releases, release)
		}
		defer func() {
			for _, release := range releases {
				release()
			}
		}()
		waitCtx, cancel := context.WithCancel(t.Context())
		defer cancel()
		var waiters sync.WaitGroup
		for range 2 * cap(r.limiter.lightSem) {
			waiters.Go(func() {
				release, err := r.limiter.Acquire(waitCtx, LaneLight)
				if release != nil {
					release()
				}
				if !errors.Is(err, context.Canceled) {
					t.Errorf("queued acquire=%v", err)
				}
			})
		}
		synctest.Wait()
		before := r.MemoryStatus()
		if before.WaitingCalls != 2*cap(r.limiter.lightSem) {
			t.Fatalf("waiters did not reach the bounded queue: %+v", before)
		}
		if release, err := r.limiter.Acquire(t.Context(), LaneLight); release != nil || !errors.Is(err, rpc.ErrMemoryBudget) {
			t.Fatalf("fixture did not saturate lane: release=%v err=%v", release != nil, err)
		}
		before = r.MemoryStatus()
		probe := &laneMarshalProbe{}
		for _, read := range []func(context.Context, rpc.Request) (*rpc.Decision, error){r.Read, r.ReadStrict} {
			decision, err := read(t.Context(), rpc.Request{Method: "eth_unknown", Params: []any{probe}})
			if !errors.Is(err, rpc.ErrInvalidRequest) || decision != nil || probe.calls != 0 {
				t.Fatalf("unknown method reached admission/preparation: decision=%+v err=%v callbacks=%d", decision, err, probe.calls)
			}
			if after := r.MemoryStatus(); after != before {
				t.Fatalf("local method rejection changed lane ownership: before=%+v after=%+v", before, after)
			}
		}
		cancel()
		waiters.Wait()
		for _, release := range releases {
			release()
		}
		if state := r.MemoryStatus(); state.WaitingCalls != 0 || state.InFlightLight != 0 {
			t.Fatalf("lane ownership leaked: %+v", state)
		}
	})
}

func TestLimiterWaiterOverflowRejectsWithMemoryBudget(t *testing.T) {
	// Heavy lane scaled to 1 slot => maxWaiters = 2.
	l := NewLimiter(32 << 20)
	defer l.Close()

	rel, err := l.Acquire(t.Context(), LaneHeavy)
	if err != nil {
		t.Fatalf("first acquire: %v", err)
	}
	defer rel()

	waiterCtx, cancel := context.WithCancel(t.Context())
	defer cancel()

	var wg sync.WaitGroup
	for range 2 {
		wg.Go(func() {
			r, err := l.Acquire(waiterCtx, LaneHeavy)
			if err == nil {
				r()
			}
		})
	}
	deadline := time.Now().Add(2 * time.Second)
	for l.waitingCalls.Load() < 2 {
		if time.Now().After(deadline) {
			t.Fatalf("waiters did not queue: %d", l.waitingCalls.Load())
		}
		time.Sleep(time.Millisecond)
	}

	// Third waiter must be rejected immediately with ErrMemoryBudget.
	_, err = l.Acquire(t.Context(), LaneHeavy)
	if !errors.Is(err, rpc.ErrMemoryBudget) {
		t.Fatalf("expected ErrMemoryBudget on waiter overflow, got %v", err)
	}
	if got := l.rejectedCalls.Load(); got != 1 {
		t.Fatalf("rejectedCalls = %d, want 1", got)
	}

	cancel()
	wg.Wait()
	if got := l.waitingCalls.Load(); got != 0 {
		t.Fatalf("waitingCalls leaked: %d", got)
	}
}

func TestLimiterLightLaneNonStarvationUnderHeavyStall(t *testing.T) {
	l := NewLimiter(32 << 20) // 1 heavy slot, 64 light slots
	defer l.Close()

	heavyRel, err := l.Acquire(t.Context(), LaneHeavy)
	if err != nil {
		t.Fatalf("heavy acquire: %v", err)
	}
	defer heavyRel()

	lightRel, err := l.Acquire(t.Context(), LaneLight)
	if err != nil {
		t.Fatalf("light acquire starved by heavy stall: %v", err)
	}
	if l.inFlightLight.Load() != 1 || l.inFlightHeavy.Load() != 1 {
		t.Fatalf("unexpected in-flight counts: light=%d heavy=%d", l.inFlightLight.Load(), l.inFlightHeavy.Load())
	}
	lightRel()
	lightRel() // idempotent release
	if l.inFlightLight.Load() != 0 {
		t.Fatalf("idempotent release corrupted inFlightLight: %d", l.inFlightLight.Load())
	}
}

func TestLimiterSyncWriteSessionCap(t *testing.T) {
	l := NewLimiter(0)
	defer l.Close()

	releases := make([]func(), 0, defaultSyncSlots)
	for range defaultSyncSlots {
		rel, err := l.Acquire(t.Context(), LaneSync)
		if err != nil {
			t.Fatalf("sync acquire: %v", err)
		}
		releases = append(releases, rel)
	}
	if got := l.activeSyncWrites.Load(); got != defaultSyncSlots {
		t.Fatalf("activeSyncWrites = %d, want %d", got, defaultSyncSlots)
	}

	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	_, err := l.Acquire(ctx, LaneSync)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected DeadlineExceeded when sync lane full, got %v", err)
	}

	for _, rel := range releases {
		rel()
	}
	if got := l.activeSyncWrites.Load(); got != 0 {
		t.Fatalf("activeSyncWrites leaked: %d", got)
	}
}

func TestLimiterCloseWakesWaitersWithPoolErrClosed(t *testing.T) {
	l := NewLimiter(32 << 20) // 1 heavy slot
	rel, err := l.Acquire(t.Context(), LaneHeavy)
	if err != nil {
		t.Fatalf("heavy acquire: %v", err)
	}
	defer rel()

	done := make(chan error, 1)
	go func() {
		r, err := l.Acquire(t.Context(), LaneHeavy)
		if err == nil {
			r()
		}
		done <- err
	}()

	deadline := time.Now().Add(2 * time.Second)
	for l.waitingCalls.Load() < 1 {
		if time.Now().After(deadline) {
			t.Fatal("waiter did not queue")
		}
		time.Sleep(time.Millisecond)
	}

	l.Close()
	l.Close() // idempotent close

	select {
	case err := <-done:
		if !errors.Is(err, pool.ErrClosed) {
			t.Fatalf("expected pool.ErrClosed, got %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Close did not wake waiting goroutine")
	}

	if _, err := l.Acquire(t.Context(), LaneLight); !errors.Is(err, pool.ErrClosed) {
		t.Fatalf("post-close Acquire: got %v, want pool.ErrClosed", err)
	}
	if _, err := l.AdmitSubscription(); !errors.Is(err, pool.ErrClosed) {
		t.Fatalf("post-close AdmitSubscription: got %v, want pool.ErrClosed", err)
	}
}

func TestLimiterSubscriptionCap(t *testing.T) {
	l := NewLimiter(16 << 20) // 1 subscription slot
	defer l.Close()

	rel, err := l.AdmitSubscription()
	if err != nil {
		t.Fatalf("first AdmitSubscription: %v", err)
	}
	if _, err := l.AdmitSubscription(); !errors.Is(err, rpc.ErrMemoryBudget) {
		t.Fatalf("expected ErrMemoryBudget when subscriptions full, got %v", err)
	}
	rel()
	rel() // idempotent
	if l.activeSubs.Load() != 0 {
		t.Fatalf("activeSubs leaked: %d", l.activeSubs.Load())
	}
}
