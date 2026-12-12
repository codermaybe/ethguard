package ethguard_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/codermaybe/ethguard"
	"github.com/codermaybe/ethguard/rpc"
)

func TestFacadeMemoryStatusAndOversizedRejection(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID json.RawMessage `json:"id"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":` + string(req.ID) + `,"result":"0x1"}`))
	}))
	defer srv.Close()

	const limit = 64 << 20
	c, err := ethguard.Open(ethguard.Config{
		ChainID:        1,
		Endpoints:      []string{srv.URL},
		MaxMemoryBytes: limit,
	})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer c.Close()

	mem := c.Status().Memory
	if mem.LimitBytes != limit ||
		mem.InFlightLight != 0 ||
		mem.InFlightHeavy != 0 ||
		mem.WaitingCalls != 0 ||
		mem.ActiveSyncWrites != 0 ||
		mem.ActiveSubscriptions != 0 ||
		mem.SubscriptionBytes != 0 ||
		mem.RejectedCalls != 0 {
		t.Fatalf("unexpected initial MemoryStatus: %+v", mem)
	}

	// Oversized raw transaction must be rejected locally with ErrMemoryBudget.
	oversized := make([]byte, 4<<20)
	if _, err := c.SendRawTransaction(context.Background(), oversized); !errors.Is(err, rpc.ErrMemoryBudget) {
		t.Fatalf("SendRawTransaction(oversized) = %v, want rpc.ErrMemoryBudget", err)
	}

	// Failed subscription setup against HTTP-only endpoint must not leak ActiveSubscriptions.
	if _, err := c.SubscribeNewHead(context.Background()); err == nil {
		t.Fatal("expected SubscribeNewHead to fail against HTTP-only server")
	}
	afterSub := c.Status().Memory
	if afterSub.ActiveSubscriptions != 0 || afterSub.SubscriptionBytes != 0 {
		t.Fatalf("subscription cleanup leaked counters: %+v", afterSub)
	}
}
