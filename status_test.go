package ethguard

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	sub "github.com/codermaybe/ethguard/internal/subscription"
)

type closeStatusHandler struct {
	close func()
}

func (h closeStatusHandler) Enabled(context.Context, slog.Level) bool { return true }
func (h closeStatusHandler) Handle(context.Context, slog.Record) error {
	h.close()
	return nil
}
func (h closeStatusHandler) WithAttrs([]slog.Attr) slog.Handler { return h }
func (h closeStatusHandler) WithGroup(string) slog.Handler      { return h }

func TestStatusLoggerMayCloseItsClient(t *testing.T) {
	c := statusClient(t)
	closed := make(chan struct{})
	var once sync.Once
	c.logger = slog.New(closeStatusHandler{close: func() {
		c.Close()
		once.Do(func() { close(closed) })
	}})
	c.startSubscriptionStatus(context.Background(), "eth_subscribe:newHeads")
	select {
	case <-closed:
	case <-time.After(2 * time.Second):
		t.Fatal("status logger deadlocked while closing its client")
	}
	c.statusMu.Lock()
	done := c.statusDone
	c.statusMu.Unlock()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("status logger did not exit after Close")
	}
}

func statusClient(t *testing.T) *Client {
	t.Helper()
	c, err := Dial("http://127.0.0.1:1")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)
	return c
}
func onlySubscription(t *testing.T, c *Client) SubscriptionStatus {
	t.Helper()
	report := c.Status()
	if len(report.Subscriptions) != 1 {
		t.Fatalf("subscriptions=%+v", report.Subscriptions)
	}
	return report.Subscriptions[0]
}
func TestStatusStartsIdleAndDoesNotContactSources(t *testing.T) {
	c := statusClient(t)
	for range 10 {
		report := c.Status()
		if report.Closed || len(report.Sources) != 1 || report.Sources[0].State != "idle" || report.Sources[0].Health.Successes != 0 || report.Sources[0].Health.Failures != 0 {
			t.Fatalf("unexpected observation=%+v", report)
		}
		report.Sources[0].State = "mutated"
	}
	c.Close()
	if !c.Status().Closed {
		t.Fatal("closed state missing")
	}
}
func TestStatusKeepsNativeAndAdapterProgressDistinct(t *testing.T) {
	c := statusClient(t)
	ctx, bridge := c.TrackSubscriptionDelivery(context.Background())
	_, p := c.startSubscriptionStatus(ctx, "eth_subscribe:logs")
	id := p.id
	now := time.Now()
	c.recordSubscriptionProgress(id, sub.Progress{Stage: "basis", At: now, Basis: 3, Required: 2})
	starting := onlySubscription(t, c)
	if starting.Phase != "starting" || starting.Basis != 3 || starting.Required != 2 {
		t.Fatalf("starting=%+v", starting)
	}
	c.recordSubscriptionProgress(id, sub.Progress{Stage: "source", At: now})
	c.recordSubscriptionProgress(id, sub.Progress{Stage: "path", At: now, Version: 1, Block: sub.AnchorNode{Number: 17}, Support: 2, Required: 2, Basis: 3})
	c.recordSubscriptionProgress(id, sub.Progress{Stage: "content", At: now, Version: 1})
	c.recordSubscriptionProgress(id, sub.Progress{Stage: "content_delivered", At: now})
	ready := onlySubscription(t, c)
	if ready.Phase != "active" || ready.LastSourceAt.IsZero() || ready.LastContentAt.IsZero() || ready.LastNativeDeliveredAt.IsZero() || !ready.LastDeliveredAt.IsZero() || ready.PendingNative != 0 {
		t.Fatalf("ready=%+v", ready)
	}
	bridge.Pending(2)
	bridge.Delivered()
	if s := onlySubscription(t, c); s.PendingDelivery != 1 || s.LastDeliveredAt.IsZero() {
		t.Fatalf("delivery=%+v", s)
	}
	c.recordSubscriptionProgress(id, sub.Progress{Stage: "content_terminal", At: now})
	if s := onlySubscription(t, c); s.Phase != "active" || s.PendingDelivery != 1 {
		t.Fatalf("premature completion=%+v", s)
	}
	bridge.Stop(nil, ErrReorgDetected)
	bridge.Delivered()
	s := onlySubscription(t, c)
	if s.Phase != "failed" || s.AdapterErr.Code != "reorg" || s.CoreErr.Code != "" || s.PendingDelivery != 0 || s.EndedAt.IsZero() {
		t.Fatalf("terminal=%+v", s)
	}
}
func TestStatusRetainsNativeFIFOCountAfterProducerFailure(t *testing.T) {
	c := statusClient(t)
	_, p := c.startSubscriptionStatus(context.Background(), "eth_subscribe:newHeads")
	now := time.Now()
	c.recordSubscriptionProgress(p.id, sub.Progress{Stage: "path", At: now, Version: 1, Block: sub.AnchorNode{Number: 17}})
	c.recordSubscriptionProgress(p.id, sub.Progress{Stage: "head_terminal", At: now, Error: ErrHeadRecoveryExhausted})
	if s := onlySubscription(t, c); s.Phase != "failed" || s.PendingNative != 1 {
		t.Fatalf("undrained failure=%+v", s)
	}
	c.recordSubscriptionProgress(p.id, sub.Progress{Stage: "head_delivered", At: now})
	if s := onlySubscription(t, c); s.PendingNative != 0 || s.LastNativeDeliveredAt.IsZero() {
		t.Fatalf("drain=%+v", s)
	}
}
func TestStatusHistoryIsBoundedAndSnapshotCannotMutateOwner(t *testing.T) {
	c := statusClient(t)
	_, active := c.startSubscriptionStatus(context.Background(), "active")
	for range statusHistoryLimit + 10 {
		_, p := c.startSubscriptionStatus(context.Background(), "failed")
		p.StopCore(errors.New(strings.Repeat("x", statusTextLimit*3)))
	}
	report := c.Status()
	if len(report.Subscriptions) != statusHistoryLimit+1 {
		t.Fatalf("records=%d", len(report.Subscriptions))
	}
	var found bool
	for i, s := range report.Subscriptions {
		found = found || s.ID == active.id
		if len(s.CoreErr.Message) > statusTextLimit {
			t.Fatal("unbounded error")
		}
		report.Subscriptions[i].Phase = "mutated"
	}
	if !found {
		t.Fatal("active record evicted")
	}
	for _, s := range c.Status().Subscriptions {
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
	c := statusClient(t)
	ctx, bridge := c.TrackSubscriptionDelivery(context.Background())
	c.startSubscriptionStatus(ctx, "eth_subscribe:newHeads")
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			for range 100 {
				bridge.Pending(1)
				bridge.Delivered()
				_ = c.Status()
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
			c := statusClient(t)
			ctx, bridge := c.TrackSubscriptionDelivery(context.Background())
			_, progress := c.startSubscriptionStatus(ctx, "eth_subscribe:newHeads")
			c.recordSubscriptionProgress(progress.id, sub.Progress{Stage: stage, At: time.Now(), Error: ErrHeadRecoveryExhausted})
			state := onlySubscription(t, c)
			if !state.Adapter || state.Phase != "starting" || !state.EndedAt.IsZero() || state.CoreErr.Code != "recovery_exhausted" {
				t.Fatalf("native termination prematurely finished adapter: %+v", state)
			}
			bridge.Stop(ErrHeadRecoveryExhausted, nil)
			state = onlySubscription(t, c)
			if state.Phase != "failed" || state.EndedAt.IsZero() {
				t.Fatalf("completed adapter missing terminal state: %+v", state)
			}
		})
	}
}

func TestStatusLoggerReportsLifecycleAndSeparateTerminalCauses(t *testing.T) {
	var output bytes.Buffer
	c := &Client{logger: slog.New(slog.NewJSONHandler(&output, nil))}
	ctx, bridge := c.TrackSubscriptionDelivery(context.Background())
	_, progress := c.startSubscriptionStatus(ctx, "eth_subscribe:newHeads")
	now := time.Now()
	c.flushSubscriptionStatus(now)
	for n := uint64(1); n <= 100; n++ {
		c.recordSubscriptionProgress(progress.id, sub.Progress{Stage: "path", At: now, Version: n, Block: sub.AnchorNode{Number: n}, Support: 2, Required: 2, Basis: 3})
		c.recordSubscriptionProgress(progress.id, sub.Progress{Stage: "head_delivered", At: now})
		bridge.Pending(1)
		bridge.Delivered()
		c.flushSubscriptionStatus(now)
	}
	c.recordSubscriptionProgress(progress.id, sub.Progress{Stage: "head_terminal", At: now, Error: ErrHeadRecoveryExhausted})
	bridge.Stop(ErrHeadRecoveryExhausted, ErrReorgDetected)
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
