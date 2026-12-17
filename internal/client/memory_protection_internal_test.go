package client

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/codermaybe/ethguard/internal/runtime"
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

func TestMemoryProtection_TransactionRejection(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("locally rejected transaction reached the network")
		w.WriteHeader(http.StatusBadRequest)
	}))
	defer srv.Close()
	c, err := Open(Config{Endpoints: []string{srv.URL}})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	oversized := make([]byte, runtime.MaxRequestBytes+1)
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	negative := -time.Second
	for _, tc := range []struct {
		name    string
		ctx     context.Context
		raw     []byte
		timeout *time.Duration
		want    error
	}{
		{"oversize", t.Context(), oversized, nil, rpc.ErrMemoryBudget},
		{"cancellation before size and timeout", canceled, oversized, &negative, context.Canceled},
		{"cancellation before signature check", canceled, []byte{1}, nil, context.Canceled},
	} {
		tx := &countingBinaryTransaction{raw: tc.raw}
		for _, entry := range transactionEntries(c, tx) {
			t.Run(tc.name+"/"+entry.name, func(t *testing.T) {
				tx.calls = 0
				ctx, capture := WithResult(tc.ctx)
				result, err := entry.send(ctx, tc.timeout)
				wantEncodings := entry.encodings
				if tc.ctx.Err() != nil {
					wantEncodings = 0
				}
				if !errors.Is(err, tc.want) || !errors.Is(result.Err, err) || tx.calls != wantEncodings {
					t.Fatalf("error %v, result error %v, encodings %d", err, result.Err, tx.calls)
				}
				if errors.Is(tc.want, rpc.ErrMemoryBudget) && (result.WriteDecision != nil || result.ReceiptWait != nil) {
					t.Fatalf("local rejection carried write evidence: %+v", result)
				}
				published, ok, captureErr := capture.Result()
				if !ok || captureErr != nil || !errors.Is(published.Err, tc.want) {
					t.Fatalf("capture = %+v, %v, %v", published, ok, captureErr)
				}
			})
		}
	}
}
