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

	"github.com/codermaybe/ethguard/ethapi"
	"github.com/codermaybe/ethguard/internal/rpccall/methods"
	"github.com/codermaybe/ethguard/internal/runtime"
	sub "github.com/codermaybe/ethguard/internal/subscription"
	"github.com/codermaybe/ethguard/internal/verification/testkit/wstest"
	"github.com/codermaybe/ethguard/rpc"
)

type subscriptionMemoryPeerState struct {
	connections, subscribes, unsubscribes, codeCalls atomic.Int32
	blocks, receipts                                 atomic.Int32
	codeEntered                                      chan struct{}
	unblockCode                                      func()
}

func clientHeadMemoryPeer(t *testing.T, kind string, header json.RawMessage, content ...func(string, []json.RawMessage) (json.RawMessage, error)) (string, *subscriptionMemoryPeerState) {
	t.Helper()
	blockedCode := make(chan struct{})
	state := &subscriptionMemoryPeerState{codeEntered: make(chan struct{}, 1), unblockCode: sync.OnceFunc(func() { close(blockedCode) })}
	serve := func(read func() ([]byte, error), write func([]byte) error) {
		var writer sync.Mutex
		var pending sync.WaitGroup
		defer pending.Wait()
		respond := func(id json.RawMessage, result string) error {
			body := []byte(fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"result":%s}`, id, result))
			writer.Lock()
			defer writer.Unlock()
			return write(body)
		}
		for {
			body, err := read()
			if err != nil {
				return
			}
			var request struct {
				ID     json.RawMessage   `json:"id"`
				Method string            `json:"method"`
				Params []json.RawMessage `json:"params"`
			}
			if err := json.Unmarshal(body, &request); err != nil {
				t.Errorf("head request: %v", err)
				return
			}
			switch request.Method {
			case methods.MethodChainID:
				if err := respond(request.ID, `"0x1"`); err != nil {
					return
				}
			case "eth_subscribe":
				id := fmt.Sprintf("head-%d", state.subscribes.Add(1))
				if err := respond(request.ID, fmt.Sprintf("%q", id)); err != nil {
					return
				}
				notification := []byte(fmt.Sprintf(`{"jsonrpc":"2.0","method":"eth_subscription","params":{"subscription":%q,"result":%s}}`, id, header))
				writer.Lock()
				err := write(notification)
				writer.Unlock()
				if err != nil {
					return
				}
			case "eth_unsubscribe":
				state.unsubscribes.Add(1)
				if err := respond(request.ID, "true"); err != nil {
					return
				}
			case methods.MethodGetCode:
				state.codeCalls.Add(1)
				select {
				case state.codeEntered <- struct{}{}:
				default:
				}
				pending.Go(func() { <-blockedCode; _ = respond(request.ID, `"0x"`) })
			default:
				if len(content) != 0 {
					if request.Method == methods.MethodGetBlockByHash {
						state.blocks.Add(1)
					}
					if request.Method == methods.MethodGetBlockReceipts {
						state.receipts.Add(1)
					}
					raw, err := content[0](request.Method, request.Params)
					if err != nil {
						t.Errorf("content request: %v", err)
						return
					}
					if err := respond(request.ID, string(raw)); err != nil {
						return
					}
					continue
				}
				t.Errorf("unexpected head fixture method %q", request.Method)
				return
			}
		}
	}
	if kind == "wss" {
		var active sync.Map
		var handlers sync.WaitGroup
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			handlers.Add(1)
			defer handlers.Done()
			conn, err := wstest.Upgrade(t, w, r)
			if err != nil {
				t.Errorf("head upgrade: %v", err)
				return
			}
			active.Store(conn, struct{}{})
			defer active.Delete(conn)
			state.connections.Add(1)
			defer func() { _ = conn.Close() }()
			serve(conn.ReadMessage, conn.WriteText)
		}))
		t.Cleanup(func() {
			state.unblockCode()
			active.Range(func(key, _ any) bool { _ = key.(*wstest.ServerConn).Close(); return true })
			server.Close()
			handlers.Wait()
		})
		return "ws" + strings.TrimPrefix(server.URL, "http"), state
	}
	if stdruntime.GOOS == "windows" {
		t.Skip("Unix IPC fixture; Windows named pipes are covered by transport tests")
	}
	dir, err := os.MkdirTemp("/tmp", "eg-head-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	path := filepath.Join(dir, "head-memory.sock")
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
			state.connections.Add(1)
			workers.Go(func() {
				defer func() { _ = conn.Close() }()
				defer active.Delete(conn)
				reader := bufio.NewReader(conn)
				serve(func() ([]byte, error) { return reader.ReadBytes('\n') }, func(body []byte) error { _, err := conn.Write(append(body, '\n')); return err })
			})
		}
	})
	t.Cleanup(func() {
		state.unblockCode()
		_ = listener.Close()
		active.Range(func(key, _ any) bool { _ = key.(net.Conn).Close(); return true })
		workers.Wait()
	})
	return path, state
}

// Probe immutable prepared amounts without dialing. Exact-capacity fixtures
// exercise real admission below, rather than retaining a second round formula.
func clientSubscriptionRoundMaximum(t *testing.T, policy *runtime.CallMemoryPolicy, specs ...sub.RoundSpec) uint64 {
	t.Helper()
	candidate := *policy
	candidate.CapacityBytes = 64 << 30
	probe, err := openWithCallMemory(Config{Endpoints: []string{"ws://round-memory.invalid"}}, &candidate)
	if err != nil {
		t.Fatal(err)
	}
	defer probe.Close()
	var largest uint64
	for _, spec := range specs {
		prepared, err := probe.runtime.SubscriptionResources().Prepare(spec)
		if err != nil {
			t.Fatal(err)
		}
		largest = max(largest, prepared.Bytes())
	}
	return largest
}

func clientHeadMemoryPolicies(t *testing.T) (*runtime.CallMemoryPolicy, sub.HeadSubscriptionPolicy) {
	t.Helper()
	plan, err := runtime.DefaultMemoryPlan(runtime.MemoryTopology{Members: 1, DuplexMembers: 1})
	if err != nil {
		t.Fatal(err)
	}
	policy := nativeMemoryPolicy(1)
	policy.BaselineBytes, policy.MaxResidents = 1<<20, 4
	policy.Duplex = runtime.DuplexMemoryPolicy{ReadLimit: 4096, MessageTimeout: 2 * time.Second, PendingMessages: 8, PendingBytes: 8192, ResidentBytes: 64 << 10}
	for _, work := range []*runtime.Workset{&policy.Small, &policy.Dynamic, &policy.Heavy} {
		work.Limits.ResponseLimit = 4096
		work.Limits.MaxRetainedResponseBytes = 4096
		work.Limits.IdentityResponseLimit = 512
		work.Limits.ReferenceResponseLimit, work.Limits.DependencyResponseLimit = 4096, 4096
	}
	policy.Small.Limits = plan.Policy.Small.Limits
	policy.MaxCalls, policy.MaxWaiters, policy.WaitTimeout = 3, 2, time.Second
	head := sub.HeadSubscriptionPolicy{MemoryBytes: 4 << 20, RetainedNodes: 16, MaxConcurrentRequests: 1, WireMessages: 4, WireBytes: 16384, MaxMessageBytes: 4096, RequestTimeout: 2 * time.Second}
	// Two complete stream residents plus exactly one largest Head round.
	working, err := sub.RoundWorkingBytes(head.MaxMessageBytes)
	if err != nil {
		t.Fatal(err)
	}
	dataBytes := clientSubscriptionRoundMaximum(t, policy,
		sub.RoundSpec{Kind: sub.RoundHead, WorkingBytes: working, ResponseLimit: int64(head.MaxMessageBytes)},
		sub.RoundSpec{Kind: sub.RoundControl})
	// One ordinary call fills that whole available round, so setup must wait.
	setClientTestAmount(&policy.Small, dataBytes)
	setClientTestAmount(&policy.Dynamic, dataBytes)
	policy.CapacityBytes = policy.BaselineBytes + policy.Duplex.ResidentBytes + 2*head.MemoryBytes + dataBytes
	return policy, head
}

func TestMemorySubscriptionRealHeadSharesCallsAndClosesActualOwners(t *testing.T) {
	for _, kind := range []string{"wss", "ipc"} {
		t.Run(kind, func(t *testing.T) {
			header, _ := nativeMemoryHeader(t)
			endpoint, peer := clientHeadMemoryPeer(t, kind, header)
			policy, head := clientHeadMemoryPolicies(t)
			c, err := openWithCallMemory(Config{ChainID: 1, Endpoints: []string{endpoint}}, policy)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(c.Close)
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			first, err := c.SubscribeNewHead(ctx, head)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = first.Close() })
			if event, err := first.Next(ctx); err != nil || len(event.Path.Appended) != 1 {
				t.Fatalf("first head birth=%+v / %v", event, err)
			}
			waitMemoryState(t, c, func(u runtime.CallMemoryUsage) bool { return u.ReservedBytes == 0 && u.Entries == 0 })
			ordinary, cancelOrdinary := context.WithCancel(ctx)
			defer cancelOrdinary()
			result := make(chan error, 1)
			go func() {
				_, _, err := c.PendingCodeAt(ordinary, ethapi.Address("0x"+strings.Repeat("0", 40)))
				result <- err
			}()
			select {
			case <-peer.codeEntered:
			case <-ctx.Done():
				t.Fatal("ordinary RPC did not reach its peer")
			}
			second, err := c.SubscribeNewHead(ctx, head)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = second.Close() })
			waitMemoryState(t, c, func(u runtime.CallMemoryUsage) bool { return u.Residents == 3 && u.Waiters == 1 })
			if usage := c.runtime.CallMemoryUsage(); usage.ReservedBytes != clientWorksetAmount(policy.Small, 1) || peer.subscribes.Load() != 1 {
				t.Fatalf("second setup bypassed ordinary A: usage=%+v subscribes=%d", usage, peer.subscribes.Load())
			}
			cancelOrdinary()
			if err := <-result; !errors.Is(err, context.Canceled) {
				t.Fatalf("ordinary cancellation=%v", err)
			}
			peer.unblockCode()
			if event, err := second.Next(ctx); err != nil || len(event.Path.Appended) != 1 {
				t.Fatalf("second head did not progress after A returned: %+v / %v", event, err)
			}
			if peer.connections.Load() != 1 || peer.subscribes.Load() != 2 || peer.codeCalls.Load() != 1 {
				t.Fatalf("shared real connection/call counts=%d/%d/%d", peer.connections.Load(), peer.subscribes.Load(), peer.codeCalls.Load())
			}
			if err := first.Close(); err != nil {
				t.Fatal(err)
			}
			if peer.unsubscribes.Load() != 1 {
				t.Fatal("retained control owner did not complete real unsubscribe")
			}
			c.Close()
			if err := second.Close(); err != nil {
				t.Fatal(err)
			}
			waitMemoryState(t, c, func(u runtime.CallMemoryUsage) bool { return u.Residents == 0 && u.Entries == 0 })
			if usage := c.runtime.CallMemoryUsage(); usage.ReservedBytes != 0 || usage.ResidentReservedBytes != 0 || usage.TotalReservedBytes != policy.BaselineBytes {
				t.Fatalf("actual stream/reader exits left ownership: %+v", usage)
			}
		})
	}
}

func TestMemorySubscriptionSetupEntryPrecedesStatusAndSingleEntryHeadStarts(t *testing.T) {
	header, _ := nativeMemoryHeader(t)
	endpoint, peer := clientHeadMemoryPeer(t, "wss", header)
	policy, head := clientHeadMemoryPolicies(t)
	policy.MaxCalls, policy.MaxWaiters, policy.WaitTimeout = 1, 0, 0
	c, err := openWithCallMemory(Config{ChainID: 1, Endpoints: []string{endpoint}}, policy)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)
	resources, release, err := c.runtime.BeginSubscriptionSetup(t.Context(), head)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if _, err := c.SubscribeNewHead(t.Context(), head); !errors.Is(err, rpc.ErrMemoryBudget) {
		t.Fatalf("full entry admitted a second setup: %v", err)
	}
	if resources == nil || len(c.Status().Subscriptions) != 0 || peer.connections.Load() != 0 || peer.subscribes.Load() != 0 {
		t.Fatal("entry rejection created status, dialed or subscribed")
	}
	release()
	stream, err := c.SubscribeNewHead(t.Context(), head)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = stream.Close() })
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if event, err := stream.Next(ctx); err != nil || len(event.Path.Appended) != 1 {
		t.Fatalf("MaxCalls=1 Head setup rejected its own producer: %+v / %v", event, err)
	}
}

func TestMemorySubscriptionFailedCreationReturnsEntryWithoutNetwork(t *testing.T) {
	header, _ := nativeMemoryHeader(t)
	endpoint, peer := clientHeadMemoryPeer(t, "wss", header)
	policy, head := clientHeadMemoryPolicies(t)
	c, err := openWithCallMemory(Config{ChainID: 1, Endpoints: []string{endpoint}}, policy)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)
	head.MemoryBytes = policy.CapacityBytes
	if _, err := c.SubscribeNewHead(t.Context(), head); !errors.Is(err, rpc.ErrMemoryBudget) {
		t.Fatalf("impossible stream resident admitted: %v", err)
	}
	if usage := c.runtime.CallMemoryUsage(); usage.Entries != 0 || usage.ReservedBytes != 0 || usage.Residents != 1 || peer.connections.Load() != 0 {
		t.Fatalf("failed stream leaked entry or dialed: %+v dials=%d", usage, peer.connections.Load())
	}
}
