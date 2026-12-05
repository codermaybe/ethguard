package client

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	stdruntime "runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/codermaybe/ethguard/ethapi"
	"github.com/codermaybe/ethguard/internal/rpccall/methods"
	"github.com/codermaybe/ethguard/internal/runtime"
	"github.com/codermaybe/ethguard/internal/verification/testkit/wstest"
	"github.com/codermaybe/ethguard/rpc"
)

func clientDuplexMemoryPolicy() *runtime.CallMemoryPolicy {
	policy := nativeMemoryPolicy(1)
	policy.BaselineBytes, policy.MaxResidents = 1<<20, 2
	policy.Duplex = runtime.DuplexMemoryPolicy{ReadLimit: 4096, MessageTimeout: 2 * time.Second, PendingMessages: 4, PendingBytes: 4096, ResidentBytes: 64 << 10}
	policy.CapacityBytes += policy.BaselineBytes + policy.Duplex.ResidentBytes
	for _, work := range []*runtime.Workset{&policy.Small, &policy.Dynamic, &policy.Heavy} {
		work.Limits.ResponseLimit, work.Limits.IdentityResponseLimit = 128, 512
		work.Limits.ReferenceResponseLimit, work.Limits.DependencyResponseLimit = 4096, 4096
	}
	return policy
}

func clientDuplexPeer(t *testing.T, kind string) (string, *atomic.Int32, *atomic.Int32) {
	t.Helper()
	connections, codeCalls := new(atomic.Int32), new(atomic.Int32)
	serve := func(read func() ([]byte, error), write func([]byte) error) {
		for {
			body, err := read()
			if err != nil {
				return
			}
			var request struct {
				ID     json.RawMessage `json:"id"`
				Method string          `json:"method"`
			}
			if err := json.Unmarshal(body, &request); err != nil {
				t.Errorf("duplex request: %v", err)
				return
			}
			result := `"0x1"`
			if request.Method == methods.MethodGetCode {
				codeCalls.Add(1)
				result = `"0x` + strings.Repeat("ab", 256) + `"`
			} else if request.Method != methods.MethodChainID {
				t.Errorf("unexpected duplex request %q", request.Method)
				return
			}
			response := []byte(fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"result":%s}`, request.ID, result))
			if err := write(response); err != nil {
				return
			}
		}
	}
	if kind == "wss" {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			conn, err := wstest.Upgrade(t, w, r)
			if err != nil {
				t.Errorf("duplex upgrade: %v", err)
				return
			}
			connections.Add(1)
			defer func() { _ = conn.Close() }()
			serve(conn.ReadMessage, conn.WriteText)
		}))
		t.Cleanup(server.Close)
		return "ws" + strings.TrimPrefix(server.URL, "http"), connections, codeCalls
	}
	if stdruntime.GOOS == "windows" {
		t.Skip("IPC Unix-socket fixture is covered by the Windows pipe transport suite on Windows")
	}
	path := filepath.Join(t.TempDir(), "duplex.sock")
	listener, err := (&net.ListenConfig{}).Listen(t.Context(), "unix", path)
	if err != nil {
		t.Fatal(err)
	}
	var active sync.Map
	var workers sync.WaitGroup
	workers.Go(func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			active.Store(conn, struct{}{})
			connections.Add(1)
			workers.Go(func() {
				defer func() { _ = conn.Close() }()
				defer active.Delete(conn)
				reader := bufio.NewReader(conn)
				serve(func() ([]byte, error) { return reader.ReadBytes('\n') }, func(body []byte) error {
					_, err := conn.Write(append(body, '\n'))
					return err
				})
			})
		}
	})
	t.Cleanup(func() {
		_ = listener.Close()
		active.Range(func(key, _ any) bool { _ = key.(net.Conn).Close(); return true })
		workers.Wait()
	})
	return path, connections, codeCalls
}

func TestMemoryDuplexClientChainIDLocalLimitAndActualClose(t *testing.T) {
	for _, kind := range []string{"wss", "ipc"} {
		t.Run(kind, func(t *testing.T) {
			endpoint, connections, codeCalls := clientDuplexPeer(t, kind)
			policy := clientDuplexMemoryPolicy()
			c, err := openWithCallMemory(Config{ChainID: 1, Endpoints: []string{endpoint}}, policy)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(c.Close)
			if usage := c.runtime.CallMemoryUsage(); usage.ResidentReservedBytes != policy.Duplex.ResidentBytes || usage.Residents != 1 || usage.ReservedBytes != 0 || connections.Load() != 0 {
				t.Fatalf("constructed client has no pre-dial fleet reservation: %+v", usage)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			value, _, err := c.ChainID(ctx)
			if err != nil || value == nil || value.Uint64() != 1 {
				t.Fatalf("controlled native duplex ChainID: %v / %v", value, err)
			}
			before := c.runtime.Sources()[0].Health
			address := ethapi.Address("0x" + strings.Repeat("0", 40))
			if _, _, err := c.PendingCodeAt(ctx, address); !errors.Is(err, rpc.ErrMemoryBudget) {
				t.Fatalf("oversized local response did not fail its call: %v", err)
			}
			after := c.runtime.Sources()[0].Health
			if before.Failures != after.Failures || before.Successes != after.Successes {
				t.Fatalf("local limit changed source health: before=%+v after=%+v", before, after)
			}
			value, _, err = c.ChainID(ctx)
			if err != nil || value == nil || value.Uint64() != 1 || connections.Load() != 1 || codeCalls.Load() != 1 {
				t.Fatalf("local cap poisoned/replayed the shared connection: value=%v err=%v connections=%d code=%d", value, err, connections.Load(), codeCalls.Load())
			}
			if usage := c.runtime.CallMemoryUsage(); usage.ReservedBytes != 0 || usage.Entries != 0 || usage.ResidentReservedBytes != policy.Duplex.ResidentBytes {
				t.Fatalf("root completion consumed or returned connection ownership: %+v", usage)
			}
			c.Close()
			waitMemoryState(t, c, func(usage runtime.CallMemoryUsage) bool { return usage.Residents == 0 })
			if usage := c.runtime.CallMemoryUsage(); usage.ReservedBytes != 0 || usage.ResidentReservedBytes != 0 || usage.TotalReservedBytes != policy.BaselineBytes || !usage.Closed {
				t.Fatalf("actual duplex exit did not return dynamic ownership: %+v", usage)
			}
		})
	}
}
