package subscription

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

const statusTextLimit = 512

var errTestReorg = errors.New("reorg")

func testStatusError(err error) ErrorSummary {
	if err == nil {
		return ErrorSummary{}
	}
	code := "error"
	switch {
	case errors.Is(err, errTestReorg):
		code = "reorg"
	case errors.Is(err, ErrRecoveryExhausted):
		code = "recovery_exhausted"
	}
	message := err.Error()
	message = message[:min(statusTextLimit, len(message))]
	return ErrorSummary{Code: code, Message: message}
}

func testStatusTracker(t *testing.T) *StatusTracker {
	t.Helper()
	tracker := NewStatusTracker(t.Context(), nil, testStatusError)
	t.Cleanup(tracker.Close)
	return tracker
}

func onlySubscription(t *testing.T, tracker *StatusTracker) SubscriptionStatus {
	t.Helper()
	snapshots := tracker.Snapshot(time.Now())
	if len(snapshots) != 1 {
		t.Fatalf("subscriptions=%+v", snapshots)
	}
	return snapshots[0]
}

func TestStatusWorkerExitsOnClose(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		tracker := testStatusTracker(t)
		tracker.Start(t.Context(), "eth_subscribe:newHeads", false)
		tracker.Close()
		synctest.Wait()
		select {
		case <-tracker.done:
		default:
			t.Fatal("status logger did not exit after Close")
		}
	})
}

func TestStatusKeepsNativeAndAdapterProgressDistinct(t *testing.T) {
	c := testStatusTracker(t)
	ctx := context.Background()
	_, bridge := c.Start(ctx, "eth_subscribe:logs", true)
	id := bridge.id
	now := time.Now()
	c.recordSubscriptionProgress(id, Progress{Stage: "basis", At: now, Basis: 3, Required: 2})
	starting := onlySubscription(t, c)
	if starting.Phase != "starting" || starting.Basis != 3 || starting.Required != 2 {
		t.Fatalf("starting=%+v", starting)
	}
	c.recordSubscriptionProgress(id, Progress{Stage: "source", At: now})
	c.recordSubscriptionProgress(id, Progress{Stage: "path", At: now, Version: 1, Block: AnchorNode{Number: 17}, Support: 2, Required: 2, Basis: 3})
	c.recordSubscriptionProgress(id, Progress{Stage: "content", At: now, Version: 1})
	c.recordSubscriptionProgress(id, Progress{Stage: "content_delivered", At: now})
	ready := onlySubscription(t, c)
	if ready.Phase != "active" || ready.LastSourceAt.IsZero() || ready.LastContentAt.IsZero() || ready.LastNativeDeliveredAt.IsZero() || !ready.LastDeliveredAt.IsZero() || ready.PendingNative != 0 {
		t.Fatalf("ready=%+v", ready)
	}
	bridge.Pending(2)
	bridge.Delivered()
	if s := onlySubscription(t, c); s.PendingDelivery != 1 || s.LastDeliveredAt.IsZero() {
		t.Fatalf("delivery=%+v", s)
	}
	c.recordSubscriptionProgress(id, Progress{Stage: "content_terminal", At: now})
	if s := onlySubscription(t, c); s.Phase != "active" || s.PendingDelivery != 1 {
		t.Fatalf("premature completion=%+v", s)
	}
	bridge.Stop(nil, errTestReorg)
	bridge.Delivered()
	s := onlySubscription(t, c)
	if s.Phase != "failed" || s.AdapterErr.Code != "reorg" || s.CoreErr.Code != "" || s.PendingDelivery != 0 || s.EndedAt.IsZero() {
		t.Fatalf("terminal=%+v", s)
	}
}
func TestStatusRetainsNativeFIFOCountAfterProducerFailure(t *testing.T) {
	c := testStatusTracker(t)
	_, p := c.Start(context.Background(), "eth_subscribe:newHeads", false)
	now := time.Now()
	c.recordSubscriptionProgress(p.id, Progress{Stage: "path", At: now, Version: 1, Block: AnchorNode{Number: 17}})
	c.recordSubscriptionProgress(p.id, Progress{Stage: "head_terminal", At: now, Error: ErrRecoveryExhausted})
	if s := onlySubscription(t, c); s.Phase != "failed" || s.PendingNative != 1 {
		t.Fatalf("undrained failure=%+v", s)
	}
	c.recordSubscriptionProgress(p.id, Progress{Stage: "head_delivered", At: now})
	if s := onlySubscription(t, c); s.PendingNative != 0 || s.LastNativeDeliveredAt.IsZero() {
		t.Fatalf("drain=%+v", s)
	}
}
func TestStatusHistoryIsBoundedAndSnapshotCannotMutateOwner(t *testing.T) {
	c := testStatusTracker(t)
	_, active := c.Start(context.Background(), "active", false)
	for range statusHistoryLimit + 10 {
		_, p := c.Start(context.Background(), "failed", false)
		p.StopCore(errors.New(strings.Repeat("x", statusTextLimit*3)))
	}
	snapshots := c.Snapshot(time.Now())
	if len(snapshots) != statusHistoryLimit+1 {
		t.Fatalf("records=%d", len(snapshots))
	}
	var found bool
	for i, s := range snapshots {
		found = found || s.ID == active.id
		if len(s.CoreErr.Message) > statusTextLimit {
			t.Fatal("unbounded error")
		}
		snapshots[i].Phase = "mutated"
	}
	if !found {
		t.Fatal("active record evicted")
	}
	for _, s := range c.Snapshot(time.Now()) {
		if s.Phase == "mutated" {
			t.Fatal("snapshot aliases owner")
		}
	}
}
func TestStatusStallUsesWorkAndObservedCadence(t *testing.T) {
	now := time.Now()
	r := &subscriptionRecord{status: SubscriptionStatus{Phase: "active", LastPathAt: now.Add(-time.Hour)}}
	if got := subscriptionStall(r, now); got.Stage != "" {
		t.Fatalf("unknown cadence diagnosed as dead: %+v", got)
	}
	r.cadenceSamples = 3
	r.cadence = time.Minute
	r.status.LastPathAt = now.Add(-2 * time.Minute)
	if got := subscriptionStall(r, now); got.Stage != "" {
		t.Fatalf("normal slow chain diagnosed as stalled: %+v", got)
	}
	r.status.LastPathAt = now.Add(-5 * time.Minute)
	if got := subscriptionStall(r, now); got.Stage != "path" {
		t.Fatalf("missing observed stall: %+v", got)
	}
	r.status.PendingDelivery = 1
	r.deliverySince = now.Add(-time.Minute)
	if got := subscriptionStall(r, now); got.Stage != "delivery" {
		t.Fatalf("delivery stage=%+v", got)
	}
	r.status.Phase = "failed"
	if got := subscriptionStall(r, now); got.Stage != "" {
		t.Fatalf("terminated stream stalled=%+v", got)
	}
}
func TestStatusConcurrentDeliveryReadAndClose(t *testing.T) {
	c := testStatusTracker(t)
	ctx := context.Background()
	_, bridge := c.Start(ctx, "eth_subscribe:newHeads", true)
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			for range 100 {
				bridge.Pending(1)
				bridge.Delivered()
				_ = c.Snapshot(time.Now())
			}
		})
	}
	wg.Go(func() { c.Close() })
	wg.Wait()
	bridge.Stop(nil, nil)
	if s := onlySubscription(t, c); s.Phase != "stopped" || s.PendingDelivery != 0 {
		t.Fatalf("closed delivery=%+v", s)
	}
}

func TestStatusWaitsForAdapterAfterImmediateNativeTermination(t *testing.T) {
	for _, stage := range []string{"setup_terminal", "head_terminal"} {
		t.Run(stage, func(t *testing.T) {
			c := testStatusTracker(t)
			ctx := context.Background()
			_, bridge := c.Start(ctx, "eth_subscribe:newHeads", true)
			c.recordSubscriptionProgress(bridge.id, Progress{Stage: stage, At: time.Now(), Error: ErrRecoveryExhausted})
			state := onlySubscription(t, c)
			if !state.Adapter || state.Phase != "starting" || !state.EndedAt.IsZero() || state.CoreErr.Code != "recovery_exhausted" {
				t.Fatalf("native termination prematurely finished adapter: %+v", state)
			}
			bridge.Stop(ErrRecoveryExhausted, nil)
			state = onlySubscription(t, c)
			if state.Phase != "failed" || state.EndedAt.IsZero() {
				t.Fatalf("completed adapter missing terminal state: %+v", state)
			}
		})
	}
}

func TestStatusLoggerReportsLifecycleAndSeparateTerminalCauses(t *testing.T) {
	var output bytes.Buffer
	owner, cancelOwner := context.WithCancel(t.Context())
	// Flush each transition explicitly so log assertions have a fixed order.
	cancelOwner()
	c := NewStatusTracker(owner, slog.New(slog.NewJSONHandler(&output, nil)), testStatusError)
	_, bridge := c.Start(t.Context(), "eth_subscribe:newHeads", true)
	now := time.Now()
	c.flushSubscriptionStatus(now)
	for n := uint64(1); n <= 100; n++ {
		c.recordSubscriptionProgress(bridge.id, Progress{Stage: "path", At: now, Version: n, Block: AnchorNode{Number: n}, Support: 2, Required: 2, Basis: 3})
		c.recordSubscriptionProgress(bridge.id, Progress{Stage: "head_delivered", At: now})
		bridge.Pending(1)
		bridge.Delivered()
		c.flushSubscriptionStatus(now)
	}
	c.recordSubscriptionProgress(bridge.id, Progress{Stage: "head_terminal", At: now, Error: ErrRecoveryExhausted})
	bridge.Stop(ErrRecoveryExhausted, errTestReorg)
	c.flushSubscriptionStatus(now)
	lines := strings.Split(strings.TrimSpace(output.String()), "\n")
	if len(lines) != 3 {
		t.Fatalf("want only starting, active and terminal logs, got %d: %s", len(lines), output.String())
	}
	for i, phase := range []string{"starting", "active", "failed"} {
		var record struct {
			Level   string       `json:"level"`
			Phase   string       `json:"phase"`
			Core    ErrorSummary `json:"core_error"`
			Adapter ErrorSummary `json:"adapter_error"`
		}
		if err := json.Unmarshal([]byte(lines[i]), &record); err != nil {
			t.Fatal(err)
		}
		level := "INFO"
		if i == 2 {
			level = "WARN"
		}
		if record.Level != level || record.Phase != phase {
			t.Fatalf("lifecycle level or phase=%+v", record)
		}
		if i == 2 && (record.Core.Code != "recovery_exhausted" || record.Adapter.Code != "reorg") {
			t.Fatalf("terminal causes missing: %+v", record)
		}
	}
}
