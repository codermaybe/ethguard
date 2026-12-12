package client

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/codermaybe/ethguard/rpc"
)

func newTestHTTPServer(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		result := `"0x1"`
		if req.Method == "eth_blockNumber" {
			result = `"0x10"`
		}
		_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":` + string(req.ID) + `,"result":` + result + `}`))
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestMemoryProtection_StatusAndUnifiedExecution(t *testing.T) {
	srv := newTestHTTPServer(t)
	c, err := open(Config{
		ChainID:        1,
		Endpoints:      []string{srv.URL},
		MaxMemoryBytes: 64 << 20,
	})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer c.Close()

	status := c.Status()
	if status.Memory.LimitBytes == 0 {
		t.Fatalf("expected non-zero Memory.LimitBytes, got 0")
	}
	if status.Memory.InFlightLight != 0 || status.Memory.InFlightHeavy != 0 || status.Memory.ActiveSubscriptions != 0 {
		t.Fatalf("expected zero active counters at idle, got %+v", status.Memory)
	}

	chainID, res, err := c.ChainID(context.Background())
	if err != nil {
		t.Fatalf("ChainID: %v", err)
	}
	if chainID.Uint64() != 1 {
		t.Fatalf("chainID = %v, want 1", chainID)
	}
	if res.Decision == nil {
		t.Fatalf("expected non-nil Decision")
	}

	after := c.Status()
	if after.Memory.InFlightLight != 0 || after.Memory.InFlightHeavy != 0 {
		t.Fatalf("expected zero in-flight counters after completion, got %+v", after.Memory)
	}
}

func TestMemoryProtection_OversizedRawTxRejectedO1(t *testing.T) {
	srv := newTestHTTPServer(t)
	c, err := open(Config{
		ChainID:        1,
		Endpoints:      []string{srv.URL},
		MaxMemoryBytes: 64 << 20,
	})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer c.Close()

	maxReq := c.runtime.MaxRequestBytes()
	if maxReq <= 0 {
		t.Fatalf("expected positive MaxRequestBytes, got %d", maxReq)
	}
	oversized := make([]byte, maxReq+1)

	_, err = c.SendRawTransaction(context.Background(), oversized)
	if !errors.Is(err, rpc.ErrMemoryBudget) {
		t.Fatalf("SendRawTransaction(oversized) err = %v, want rpc.ErrMemoryBudget", err)
	}

	_, _, err = c.SendRawTransactionSync(context.Background(), oversized, nil)
	if !errors.Is(err, rpc.ErrMemoryBudget) {
		t.Fatalf("SendRawTransactionSync(oversized) err = %v, want rpc.ErrMemoryBudget", err)
	}
}
