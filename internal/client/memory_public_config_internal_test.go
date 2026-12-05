package client

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	goruntime "runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/codermaybe/ethguard/internal/runtime"
	"github.com/codermaybe/ethguard/rpc"
)

func TestPublicMemoryConstructionModesAndStatus(t *testing.T) {
	for _, limit := range []uint64{0, math.MaxUint64} {
		c, err := Open(Config{Endpoints: []string{"http://localhost:18545"}, MaxMemoryBytes: limit})
		if err != nil {
			t.Fatal(err)
		}
		usage := c.Status().Memory
		if usage.Enforcing != (limit != 0) || usage.LimitBytes != limit || usage.BaselineBytes == 0 || !usage.Nominal || !usage.Incomplete {
			t.Fatalf("public mode: %+v", usage)
		}
		if limit == 0 && (c.runtime.CallMemoryEnabled() || c.runtime.SubscriptionResources() != nil) {
			t.Fatal("zero acquired capability")
		}
		c.Close()
		end := c.Status().Memory
		if !end.Closed || end.TotalBytes != usage.TotalBytes || end.ActiveBytes != 0 || end.ResidentBytes != 0 {
			t.Fatalf("idle close: %+v", end)
		}
	}
	var c *Client
	if c.Status().Memory != (MemoryStatus{}) {
		t.Fatal("nil status not zero")
	}
	typ := reflect.TypeFor[MemoryStatus]()
	for i := 0; i < typ.NumField(); i++ {
		kind := typ.Field(i).Type.Kind()
		if kind != reflect.Uint64 && kind != reflect.Bool {
			t.Fatalf("non-scalar snapshot: %s", typ.Field(i).Name)
		}
	}
}

func TestPublicMemoryBorrowedPreflightAndIPCNormalization(t *testing.T) {
	bad := strings.Repeat("secret-invalid", 1<<14)
	_, err := Open(Config{Endpoints: []string{bad}, MaxMemoryBytes: 1})
	if !errors.Is(err, ErrInvalidRequest) || errors.Is(err, rpc.ErrMemoryBudget) || len(err.Error()) > 220 || strings.Contains(err.Error(), "secret") {
		t.Fatalf("borrowed check not first/fixed: %v", err)
	}
	_, err = Open(Config{Endpoints: []string{"./geth.ipc"}, MaxMemoryBytes: math.MaxUint64})
	if !errors.Is(err, ErrInvalidRequest) || !strings.Contains(err.Error(), "absolute IPC") {
		t.Fatalf("relative positive accepted: %v", err)
	}
	c, err := Open(Config{Endpoints: []string{"./geth.ipc"}})
	if err != nil {
		t.Fatalf("ordinary relative changed: %v", err)
	}
	c.Close()
	path := filepath.Join(t.TempDir(), "memory.yaml")
	if err := os.WriteFile(path, []byte("max_memory_bytes: 18446744073709551615\nupstreams:\n - endpoint: ./geth.ipc\n"), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadConfig(path)
	if err != nil || cfg.MaxMemoryBytes != math.MaxUint64 || !filepath.IsAbs(cfg.Upstreams[0].Endpoint) {
		t.Fatalf("LoadConfig did not freeze relative: %+v %v", cfg, err)
	}
	c, err = Open(cfg)
	if err != nil {
		t.Fatal(err)
	}
	c.Close()
	bounds, err := runtime.CheckBorrowedMemory(0, []string{"http://localhost:18545"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	_, err = Open(Config{Endpoints: []string{"http://localhost:18545"}, MaxMemoryBytes: bounds.MinimumBytes})
	if !errors.Is(err, ErrInvalidRequest) || !strings.Contains(err.Error(), "normalized configuration minimum") {
		t.Fatalf("complete minimum was not rechecked: %v", err)
	}
}

func TestPublicMemoryHTTPUsesLazyHostCloneAndPositiveFactory(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		var request struct {
			ID json.RawMessage `json:"id"`
		}
		_ = json.NewDecoder(r.Body).Decode(&request)
		w.Header().Set("X-Large", strings.Repeat("x", 80<<10))
		_, _ = fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":"0x1"}`, request.ID)
	}))
	defer server.Close()
	ordinary, err := Open(Config{Endpoints: []string{server.URL}})
	if err != nil {
		t.Fatal(err)
	}
	defer ordinary.Close()
	if calls.Load() != 0 {
		t.Fatal("Open dialed")
	}
	old := http.DefaultTransport
	defer func() { http.DefaultTransport = old }()
	http.DefaultTransport = &http.Transport{MaxResponseHeaderBytes: 128 << 10}
	if _, _, err := ordinary.ChainID(context.Background()); err != nil {
		t.Fatal(err)
	}
	status := ordinary.Status().Memory
	if status.PeakActiveBytes < 2*32*(128<<10) {
		t.Fatalf("host header not observed: %+v", status)
	}
	finite, err := Open(Config{Endpoints: []string{server.URL}, MaxMemoryBytes: math.MaxUint64})
	if err != nil {
		t.Fatal(err)
	}
	defer finite.Close()
	if _, _, err := finite.ChainID(context.Background()); err == nil {
		t.Fatal("positive factory inherited host header cap")
	}
}

func awaitPublicMemoryRetirement(t *testing.T, c *Client) {
	t.Helper()
	deadline := time.NewTimer(3 * time.Second)
	defer deadline.Stop()
	ticker := time.NewTicker(time.Millisecond)
	defer ticker.Stop()
	for {
		usage := c.Status().Memory
		if usage.ActiveBytes == 0 && usage.ResidentBytes == 0 && usage.EvidenceActiveBytes == 0 && usage.ObservedRoots == 0 {
			return
		}
		select {
		case <-ticker.C:
		case <-deadline.C:
			t.Fatalf("real work did not retire: %+v", usage)
		}
	}
}

func TestMemoryPublicDuplexLifecycle(t *testing.T) {
	for _, kind := range []string{"wss", "ipc"} {
		t.Run(kind, func(t *testing.T) {
			endpoint, connections, _ := clientDuplexPeer(t, kind)
			c, err := Open(Config{ChainID: 1, Endpoints: []string{endpoint}})
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			if memory := c.Status().Memory; memory.ResidentBytes != 0 || connections.Load() != 0 {
				t.Fatalf("ordinary reserved a fleet or dialed at Open: %+v", memory)
			}
			value, _, err := c.ChainID(t.Context())
			if err != nil || value.Uint64() != 1 {
				t.Fatalf("real ordinary duplex: %v %v", value, err)
			}
			memory := c.Status().Memory
			if memory.ResidentOwners != 1 || memory.ResidentBytes < 32<<20 || memory.Enforcing || connections.Load() != 1 {
				t.Fatalf("real generation not observed: %+v", memory)
			}
			c.Close()
			awaitPublicMemoryRetirement(t, c)
			if !c.Status().Memory.Closed {
				t.Fatal("Close disappeared")
			}
		})
	}
}

func TestMemoryPublicDuplexDialFailureAndCancellation(t *testing.T) {
	t.Run("websocket-failure", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Error(w, "upgrade refused", 400) }))
		defer server.Close()
		c, err := Open(Config{Endpoints: []string{"ws" + strings.TrimPrefix(server.URL, "http")}})
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		if _, _, err := c.ChainID(t.Context()); err == nil {
			t.Fatal("failed handshake succeeded")
		}
		awaitPublicMemoryRetirement(t, c)
		if c.Status().Memory.PeakResidentBytes == 0 {
			t.Fatal("failed handshake absent from ledger")
		}
	})
	t.Run("websocket-cancellation", func(t *testing.T) {
		for _, observed := range []bool{false, true} {
			t.Run(fmt.Sprintf("observation=%t", observed), func(t *testing.T) {
				entered, release := make(chan struct{}), make(chan struct{})
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { close(entered); <-release }))
				defer server.Close()
				defer close(release)
				endpoint := "ws" + strings.TrimPrefix(server.URL, "http")
				var c *Client
				if observed {
					var err error
					c, err = Open(Config{Endpoints: []string{endpoint}})
					if err != nil {
						t.Fatal(err)
					}
				} else {
					// The original internal composition has neither observation nor
					// enforcement, while using the identical real handshake path.
					engine, err := runtime.Compose(runtime.Composition{Upstreams: []Upstream{{Endpoint: endpoint}}})
					if err != nil {
						t.Fatal(err)
					}
					life, cancelLife := context.WithCancelCause(context.Background())
					c = &Client{owner: &owner{runtime: engine, lifeCtx: life, cancelLife: cancelLife}}
				}
				defer c.Close()
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				returned := make(chan error, 1)
				go func() { _, _, err := c.ChainID(ctx); returned <- err }()
				memoryReceive(t, entered)
				if observed && c.Status().Memory.ResidentBytes == 0 {
					t.Fatal("in-flight handshake has no R")
				}
				if !observed && c.Status().Memory != (MemoryStatus{}) {
					t.Fatal("old composition unexpectedly enabled accounting")
				}
				cancel()
				err := memoryReceive(t, returned)
				// For one source, Forward historically reports fleet silence
				// after an attempted transport cancellation. This differs from
				// cancellation before admission, and observation must preserve it.
				if !errors.Is(ctx.Err(), context.Canceled) || !errors.Is(err, ErrAllSourcesDown) || errors.Is(err, context.Canceled) {
					t.Fatalf("attempted forwarding cancellation changed: ctx=%v result=%v", ctx.Err(), err)
				}
				awaitPublicMemoryRetirement(t, c)
				if observed && c.Status().Memory.PeakResidentBytes == 0 {
					t.Fatal("canceled handshake absent from ledger")
				}
			})
		}
	})
	t.Run("ipc-failure", func(t *testing.T) {
		if goruntime.GOOS == "windows" {
			t.Skip("Unix IPC fixture")
		}
		dir, err := os.MkdirTemp("", "r9b-ipc-")
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = os.RemoveAll(dir) }()
		c, err := Open(Config{Endpoints: []string{filepath.Join(dir, "absent.sock")}})
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		if _, _, err := c.ChainID(t.Context()); err == nil {
			t.Fatal("missing socket succeeded")
		}
		awaitPublicMemoryRetirement(t, c)
		if c.Status().Memory.PeakResidentBytes == 0 {
			t.Fatal("failed IPC dial absent from ledger")
		}
	})
}
