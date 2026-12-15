package ethadapter

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/codermaybe/ethguard"
	"github.com/codermaybe/ethguard/rpc"
)

func TestLoggerOnlySubscriptionSkipsEventAudit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := independentLogicalClient(t)
		var logs bytes.Buffer
		c.logger = slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
		native := newIndependentBridgeNative()
		native.unblockClose()
		out := make(chan int)
		sub, err := startChannel(c, t.Context(), "test", out, nil,
			func(context.Context) (nativeSubscription[int], error) { return native, nil },
			independentBridgeConvert, func(int) *SubscriptionAudit {
				t.Error("logger-only stream built an audit event")
				return &SubscriptionAudit{}
			})
		if err != nil {
			t.Fatal(err)
		}
		defer sub.Unsubscribe()
		native.events <- 7
		if got := independentBridgeResult(t, out); got != 7 {
			t.Fatalf("delivery = %d", got)
		}
		sub.Unsubscribe()
		if logs.Len() != 0 {
			t.Fatalf("established stream invoked logger: %s", logs.String())
		}
	})
}

func TestSubscriptionSetupFailureLogIndependentOfAudit(t *testing.T) {
	for _, audit := range []bool{false, true} {
		c := independentLogicalClient(t)
		var logs bytes.Buffer
		c.logger = slog.New(slog.NewTextHandler(&logs, nil))
		if audit {
			c.audit = func(_ context.Context, ev AuditEvent) {
				ev.Subscription.Phase = "changed"
				ev.Subscription.Basis.Quorum = 99
				panic("audit failed")
			}
		}
		cause := errors.New("setup failed")
		_, err := startChannel(c, t.Context(), "test", make(chan int), nil, func(context.Context) (nativeSubscription[int], error) { return nil, cause }, independentBridgeConvert, nil)
		if !errors.Is(err, cause) {
			t.Fatalf("setup error = %v", err)
		}
		for _, want := range []string{"level=WARN", "ethadapter subscription", "phase=setup", "quorum=0", "setup failed"} {
			if !strings.Contains(logs.String(), want) {
				t.Fatalf("audit=%t missing %q in %q", audit, want, logs.String())
			}
		}
	}
}

func BenchmarkObserveCall(b *testing.B) {
	logger := slog.New(slog.NewTextHandler(io.Discard, &slog.HandlerOptions{Level: slog.LevelDebug}))
	audit := func(context.Context, AuditEvent) {}
	result := ethguard.CallResult{Decision: &rpc.Decision{Value: make([]byte, 64<<10)}, SourceEvidence: &rpc.SourceEvidence{Raw: []rpc.CapturedResponse{{Value: make([]byte, 64<<10)}}}}
	for _, tc := range []struct {
		name   string
		client Client
	}{
		{"none", Client{}}, {"logger", Client{logger: logger}}, {"audit", Client{audit: audit}}, {"both", Client{logger: logger, audit: audit}},
	} {
		b.Run(tc.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				tc.client.observe(b.Context(), "test", time.Now(), result, ConversionReport{}, nil, nil)
			}
		})
	}
}
