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
	"os"
	"path/filepath"
	stdruntime "runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/codermaybe/ethguard/internal/rpccall/methods"
	"github.com/codermaybe/ethguard/internal/runtime"
	"github.com/codermaybe/ethguard/internal/sources/transport"
	"github.com/codermaybe/ethguard/internal/verification/testkit/wstest"
	"github.com/codermaybe/ethguard/rpc"
)

type genericAnchorDuplexPeer struct {
	connections atomic.Int32
	identity    atomic.Int32
	code        atomic.Int32
	heads       atomic.Int32
	oversized   atomic.Bool
}

func genericAnchorDuplexEndpoint(t *testing.T, kind string, head json.RawMessage) (string, *genericAnchorDuplexPeer) {
	t.Helper()
	peer := new(genericAnchorDuplexPeer)
	largeHead := append(json.RawMessage(nil), head[:len(head)-1]...)
	largeHead = append(largeHead, []byte(`,"extension":"`+strings.Repeat("x", 4096)+`"}`)...)
	serve := func(read func() ([]byte, error), write func([]byte) error) {
		for {
			body, err := read()
			if err != nil {
				return
			}
			var req struct {
				ID     json.RawMessage   `json:"id"`
				Method string            `json:"method"`
				Params []json.RawMessage `json:"params"`
			}
			if err := json.Unmarshal(body, &req); err != nil {
				t.Errorf("generic/anchor duplex request: %v", err)
				return
			}
			result := json.RawMessage(`"0x1"`)
			switch req.Method {
			case methods.MethodChainID:
				peer.identity.Add(1)
			case methods.MethodGetCode:
				peer.code.Add(1)
				result = json.RawMessage(`"0x0102"`)
				if peer.oversized.Load() {
					result = json.RawMessage(`"0x` + strings.Repeat("ab", 512) + `"`)
				}
			case methods.MethodGetBlockByNumber:
				peer.heads.Add(1)
				if len(req.Params) != 2 || string(req.Params[1]) != "false" || (string(req.Params[0]) != `"safe"` && string(req.Params[0]) != `"latest"` && string(req.Params[0]) != `"finalized"`) {
					t.Errorf("anchor changed requested level: %s", body)
					return
				}
				result = head
				if peer.oversized.Load() {
					result = largeHead
				}
			default:
				t.Errorf("unexpected generic/anchor duplex method %q", req.Method)
				return
			}
			response := []byte(fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"result":%s}`, req.ID, result))
			if err := write(response); err != nil {
				return
			}
		}
	}
	if kind == "wss" {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			conn, err := wstest.Upgrade(t, w, r)
			if err != nil {
				t.Errorf("generic/anchor websocket upgrade: %v", err)
				return
			}
			peer.connections.Add(1)
			defer func() { _ = conn.Close() }()
			serve(conn.ReadMessage, conn.WriteText)
		}))
		t.Cleanup(server.Close)
		return "ws" + strings.TrimPrefix(server.URL, "http"), peer
	}
	if stdruntime.GOOS == "windows" {
		t.Skip("Unix IPC fixture; Windows named pipes are covered by transport tests")
	}
	dir, err := os.MkdirTemp("/tmp", "eg-anchor-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	path := filepath.Join(dir, "anchor.sock")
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
			peer.connections.Add(1)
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
	return path, peer
}

func genericAnchorDuplexPolicy(n int, referenceLimit int64) *runtime.CallMemoryPolicy {
	policy := nativeMemoryPolicy(n)
	policy.BaselineBytes, policy.EvidenceBytes, policy.MaxResidents = 1<<20, 16<<20, n
	policy.Duplex = runtime.DuplexMemoryPolicy{ReadLimit: 8192, MessageTimeout: 2 * time.Second, PendingMessages: 4, PendingBytes: 8192, ResidentBytes: 128 << 10}
	policy.CapacityBytes += policy.BaselineBytes + policy.EvidenceBytes + uint64(n)*policy.Duplex.ResidentBytes
	for _, work := range []*runtime.Workset{&policy.Small, &policy.Dynamic, &policy.Heavy} {
		work.Limits.ResponseLimit, work.Limits.IdentityResponseLimit = 128, 512
		work.Limits.ReferenceResponseLimit, work.Limits.DependencyResponseLimit = referenceLimit, referenceLimit
	}
	return policy
}

func TestMemoryGenericAnchorDuplexReadsLocalCapsAndRefunds(t *testing.T) {
	for _, kind := range []string{"wss", "ipc"} {
		for _, operation := range []string{"generic", "anchor"} {
			t.Run(kind+"/"+operation, func(t *testing.T) {
				head, hash := nativeMemoryHeader(t)
				n := 1
				if operation == "anchor" {
					n = 2
				}
				cfg := Config{ChainID: 1}
				peers := make([]*genericAnchorDuplexPeer, n)
				for i := range peers {
					endpoint, peer := genericAnchorDuplexEndpoint(t, kind, head)
					cfg.Endpoints, peers[i] = append(cfg.Endpoints, endpoint), peer
				}
				policy := genericAnchorDuplexPolicy(n, int64(len(head)+128))
				c, err := openWithCallMemory(cfg, policy)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(c.Close)
				ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
				defer cancel()
				material, err := WithSourceEvidence(ctx, 16<<10)
				if err != nil {
					t.Fatal(err)
				}
				run := func(ctx context.Context) (CallResult, error) {
					if operation == "generic" {
						return c.Call(ctx, methods.MethodGetCode, "0x"+strings.Repeat("1", 40), "pending")
					}
					got, result, err := c.AnchorBlockHashForTag(ctx, "SAFE")
					if err == nil && got != string(hash) {
						t.Errorf("standalone hash=%s want %s", got, hash)
					}
					if err != nil && got != "" {
						t.Errorf("failed standalone returned hash %s", got)
					}
					return result, err
				}
				for _, oversized := range []bool{false, true, false} {
					for _, peer := range peers {
						peer.oversized.Store(oversized)
					}
					before := c.Sources()
					capturedCtx, capture := WithResult(material)
					result, err := run(capturedCtx)
					if result.Decision == nil || errors.Is(err, rpc.ErrMemoryBudget) != oversized {
						t.Fatalf("duplex result: oversized=%v result=%+v err=%v", oversized, result, err)
					}
					if !oversized && err != nil {
						t.Fatalf("bounded duplex success failed: %+v/%v", result, err)
					}
					if oversized {
						wantLimit := policy.Dynamic.Limits.ResponseLimit
						if operation == "anchor" {
							wantLimit = policy.Small.Limits.ReferenceResponseLimit
						}
						var limit *transport.BodyLimitError
						if !errors.As(err, &limit) || limit.Source != transport.LocalMethodCap || limit.Limit != wantLimit {
							t.Fatalf("duplex did not apply actual method ceiling %d: %v", wantLimit, err)
						}
					}
					decision := result.Decision
					if operation == "generic" {
						if oversized {
							if decision.Status != rpc.Unknown || decision.Value != nil || decision.Adjudication.Reason != rpc.ReasonResourceLimit {
								t.Fatalf("generic local cap lost unknown: %+v", decision)
							}
						} else if decision.Status != rpc.Forwarded || string(decision.Value) != `"0x0102"` || decision.Reference != nil {
							t.Fatalf("generic duplex lost pending semantics: %+v", decision)
						}
					} else {
						ref := decision.Reference
						if ref == nil || ref.Tag != "safe" || ref.Adjudication.Basis != n || ref.Adjudication.Required != n || len(ref.Sources) != n {
							t.Fatalf("standalone duplex lost reference facts: %+v", decision)
						}
						if oversized {
							if decision.Status != rpc.Unknown || ref.Status != rpc.Unknown || ref.Adjudication.Reason != rpc.ReasonResourceLimit {
								t.Fatalf("standalone cap fabricated success: %+v", decision)
							}
						} else if decision.Status != rpc.Corroborated || ref.Status != rpc.Corroborated || ref.Hash != string(hash) {
							t.Fatalf("standalone duplex lost corroboration: %+v", decision)
						}
					}
					captured, published, captureErr := capture.Result()
					if !published || captureErr != nil || errors.Is(captured.Err, rpc.ErrMemoryBudget) != oversized || captured.Decision == decision || captured.SourceEvidence == result.SourceEvidence || result.SourceEvidence == nil || len(result.SourceEvidence.Raw) == 0 {
						t.Fatalf("duplex root lost independent capture/material: published=%v result=%+v capture=%+v/%v", published, result, captured, captureErr)
					}
					if operation == "generic" && !oversized {
						decision.Value[1] = 'x'
						if string(captured.Decision.Value) != `"0x0102"` {
							t.Fatal("generic capture shares returned bytes")
						}
					}
					if operation == "anchor" && !oversized {
						decision.Reference.Support[0].Name = "mutated returned reference"
						if captured.Decision.Reference == decision.Reference || captured.Decision.Reference.Support[0].Name == "mutated returned reference" {
							t.Fatal("anchor capture shares returned reference evidence")
						}
					}
					for i, source := range c.Sources() {
						if source.Health.Failures != before[i].Health.Failures || oversized && source.Health.Successes != before[i].Health.Successes {
							t.Fatalf("local duplex cap blamed source: before=%+v after=%+v", before[i].Health, source.Health)
						}
					}
					assertMemoryIdle(t, c)
					usage := c.runtime.CallMemoryUsage()
					if usage.EvidenceReservedBytes != 0 || usage.ResidentReservedBytes != uint64(n)*policy.Duplex.ResidentBytes || usage.Residents != n {
						t.Fatalf("root refunded the wrong lifetime: %+v", usage)
					}
				}
				for _, peer := range peers {
					if peer.connections.Load() != 1 || peer.identity.Load() != 1 {
						t.Fatalf("local cap poisoned duplex connection: connections=%d identity=%d", peer.connections.Load(), peer.identity.Load())
					}
					if operation == "generic" && (peer.code.Load() != 3 || peer.heads.Load() != 0) || operation == "anchor" && (peer.heads.Load() != 3 || peer.code.Load() != 0) {
						t.Fatalf("duplex call replayed or crossed routes: code=%d heads=%d", peer.code.Load(), peer.heads.Load())
					}
				}
				c.Close()
				waitMemoryState(t, c, func(usage runtime.CallMemoryUsage) bool { return usage.Residents == 0 })
				if usage := c.runtime.CallMemoryUsage(); usage.ReservedBytes != 0 || usage.EvidenceReservedBytes != 0 || usage.ResidentReservedBytes != 0 || usage.Entries != 0 || usage.TotalReservedBytes != policy.BaselineBytes+policy.EvidenceBytes {
					t.Fatalf("duplex actual exit retained ownership: %+v", usage)
				}
			})
		}
	}
}
