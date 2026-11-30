package ethguard_test

import (
	"context"
	"github.com/codermaybe/ethguard"
	"log/slog"
	"sync"
	"testing"
	"time"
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
	var c *ethguard.Client
	closed := make(chan struct{})
	var once sync.Once
	logger := slog.New(closeStatusHandler{close: func() {
		c.Close()
		once.Do(func() { close(closed) })
	}})
	var err error
	c, err = ethguard.Open(ethguard.Config{Endpoints: []string{"http://127.0.0.1:1"}, Logger: logger})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)
	_, _ = c.SubscribeNewHead(context.Background())
	select {
	case <-closed:
	case <-time.After(2 * time.Second):
		t.Fatal("status logger deadlocked while closing its client")
	}

}

func statusClient(t *testing.T) *ethguard.Client {
	t.Helper()
	c, err := ethguard.Dial("http://127.0.0.1:1")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)
	return c
}
func TestStatusStartsIdleAndDoesNotContactSources(t *testing.T) {
	c := statusClient(t)
	for range 10 {
		report := c.Status()
		if report.Closed || len(report.Sources) != 1 || report.Sources[0].Activity != "idle" || report.Sources[0].Health.Successes != 0 || report.Sources[0].Health.Failures != 0 {
			t.Fatalf("unexpected observation=%+v", report)
		}
		report.Sources[0].Activity = "mutated"
	}
	c.Close()
	if !c.Status().Closed {
		t.Fatal("closed state missing")
	}
}
