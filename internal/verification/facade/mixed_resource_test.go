package ethguard_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/codermaybe/ethguard"
	"github.com/codermaybe/ethguard/config"
	"github.com/codermaybe/ethguard/ethapi"
	"github.com/codermaybe/ethguard/internal/verification/testkit/wstest"
	"github.com/codermaybe/ethguard/rpc"
)

func TestFacadeMixedResourceIsolationAndCleanup(t *testing.T) {
	const (
		limit     = 32 << 20
		active    = 16
		canceled  = 17
		surviving = 18
		rejected  = 19
		firstHead = 20
	)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	hold := make(chan struct{})
	dispatched := make(chan struct{}, 1)
	blocks := make(map[string]json.RawMessage)
	headers := make(map[string]json.RawMessage)
	hashes := make(map[int64]string)
	for n := int64(active); n <= firstHead+2; n++ {
		tag := fmt.Sprintf("0x%x", n)
		header := referenceHeader(uint64(n))
		hash := header.Hash().Hex()
		hashes[n] = hash
		headers[tag] = wireHeader(header)
		headers[hash] = headers[tag]
		if n <= rejected {
			blocks[tag] = fixtureBlock(t, n)
			blocks[hash] = blocks[tag]
		}
	}
	headers["latest"] = headers[fmt.Sprintf("0x%x", firstHead)]
	var requestMu sync.Mutex
	blockRequests := make(map[string]int)
	reply := func(method string, params []json.RawMessage) (json.RawMessage, bool) {
		switch method {
		case "eth_chainId":
			return json.RawMessage(`"0x1"`), false
		case "eth_getBalance":
			return json.RawMessage(`"0x64"`), false
		case "eth_getBlockByNumber", "eth_getBlockByHash":
			var ref string
			if len(params) != 2 || json.Unmarshal(params[0], &ref) != nil {
				return json.RawMessage("null"), false
			}
			requestMu.Lock()
			blockRequests[ref]++
			requestMu.Unlock()
			if string(params[1]) == "true" && blocks[ref] != nil {
				blocked := ref == hashes[active] || ref == fmt.Sprintf("0x%x", active)
				return blocks[ref], blocked
			}
			if raw := headers[ref]; raw != nil {
				return raw, false
			}
		}
		return json.RawMessage("null"), false
	}
	cfg := ethguard.Config{ChainID: 1, MaxMemoryBytes: limit}
	var peers []*mixedResourcePeer
	for i := range 3 {
		peer := newMixedResourcePeer(t, ctx, hold, dispatched, reply)
		peers = append(peers, peer)
		cfg.Upstreams = append(cfg.Upstreams, config.Upstream{
			ID: fmt.Sprintf("mixed-%d", i), Endpoint: "ws" + strings.TrimPrefix(peer.server.URL, "http"), Transport: config.TransportWSS,
		})
	}
	c, err := ethguard.Open(cfg)
	if err != nil {
		t.Fatal(err)
	}
	var calls sync.WaitGroup
	defer func() {
		cancel()
		c.Close()
		calls.Wait()
	}()
	sub, err := c.SubscribeNewHead(ctx)
	if err != nil {
		t.Fatalf("subscribe: %v", err)
	}
	defer func() { _ = sub.Close() }()
	var pushes []func(json.RawMessage) error
	for _, p := range peers {
		pushes = append(pushes, mixedReceive(t, ctx, p.push, "head registration"))
	}
	pushHead := func(n int64) {
		t.Helper()
		for _, push := range pushes {
			if err := push(headers[hashes[n]]); err != nil {
				t.Fatalf("push head %d: %v", n, err)
			}
		}
	}
	assertNoBlockRequest := func(n int64) {
		t.Helper()
		requestMu.Lock()
		defer requestMu.Unlock()
		tag := fmt.Sprintf("0x%x", n)
		if blockRequests[tag] != 0 || blockRequests[hashes[n]] != 0 {
			t.Fatalf("block %d dispatched: %d requests by number, %d by hash", n, blockRequests[tag], blockRequests[hashes[n]])
		}
	}
	type blockRead struct {
		block    *ethapi.Block
		decision *rpc.Decision
		err      error
	}
	startBlock := func(callCtx context.Context, n int64) <-chan blockRead {
		done := make(chan blockRead, 1)
		calls.Go(func() {
			block, result, callErr := c.BlockByNumber(callCtx, big.NewInt(n))
			done <- blockRead{block: block, decision: result.Decision, err: callErr}
		})
		return done
	}
	waitQueued := func(n int) {
		t.Helper()
		waitMixedStatus(t, ctx, c, "Heavy active and queue depth", func(s ethguard.StatusReport) bool {
			return s.Memory.InFlightHeavy == 1 && s.Memory.WaitingCalls == n
		})
	}
	waitPending := func(n uint64) {
		t.Helper()
		waitMixedStatus(t, ctx, c, "unread native Head events", func(s ethguard.StatusReport) bool {
			return s.Memory.InFlightHeavy == 1 && s.Memory.ActiveSubscriptions == 1 &&
				s.Memory.SubscriptionBytes > 0 && len(s.Subscriptions) == 1 && s.Subscriptions[0].PendingNative == n
		})
	}
	first := startBlock(ctx, active)
	mixedReceive(t, ctx, dispatched, "blocked full block dispatch")
	queuedCtx, stopQueued := context.WithCancel(ctx)
	defer stopQueued()
	second := startBlock(queuedCtx, canceled)
	waitQueued(1)
	third := startBlock(ctx, surviving)
	waitQueued(2)
	assertNoBlockRequest(canceled)
	assertNoBlockRequest(surviving)
	if _, _, err := c.BlockByNumber(ctx, big.NewInt(rejected)); !errors.Is(err, rpc.ErrMemoryBudget) {
		t.Fatalf("saturated Heavy result: %v", err)
	}
	assertNoBlockRequest(rejected)

	pushHead(firstHead)
	waitPending(1)
	pushHead(firstHead + 1)
	waitPending(2)
	balance, _, err := c.BalanceAtHash(ctx, ethapi.Address("0x0000000000000000000000000000000000000dad"), ethapi.Hash(hashes[active]))
	if err != nil || balance == nil || balance.Cmp(big.NewInt(100)) != 0 {
		t.Fatalf("Light result while Heavy blocked: %v, %v", balance, err)
	}
	waitQueued(2)
	waitPending(2)
	stopQueued()
	if result := mixedReceive(t, ctx, second, "canceled Heavy call"); result.block != nil || !errors.Is(result.err, context.Canceled) {
		t.Fatalf("queued cancellation: block=%v, err=%v", result.block, result.err)
	}
	waitQueued(1)
	assertNoBlockRequest(canceled)

	event, err := sub.Next(ctx)
	if err != nil || len(event.Path.Appended) != 1 || event.Path.Appended[0].Header == nil || string(event.Path.Appended[0].Header.Hash) != hashes[firstHead] {
		t.Fatalf("first queued Head event: %+v, %v", event.Path, err)
	}
	waitPending(1)
	pushHead(firstHead + 2)
	waitPending(2)
	event, err = sub.Next(ctx)
	if err != nil || len(event.Path.Appended) != 1 || event.Path.Appended[0].Header == nil || string(event.Path.Appended[0].Header.Hash) != hashes[firstHead+1] {
		t.Fatalf("second queued Head event: %+v, %v", event.Path, err)
	}
	waitPending(1)

	close(hold)
	for _, call := range []struct {
		n    int64
		done <-chan blockRead
	}{{active, first}, {surviving, third}} {
		result := mixedReceive(t, ctx, call.done, "successful Heavy call")
		if result.err != nil || result.block == nil || string(result.block.Hash) != hashes[call.n] {
			t.Fatalf("block %d result: %v, %v", call.n, result.block, result.err)
		}
		if d := result.decision; d == nil || d.Adjudication.Basis != 3 || d.Adjudication.Required != 2 || len(d.Support) < 2 {
			t.Fatalf("block %d corroboration: %+v", call.n, d)
		}
	}
	calls.Wait()
	if err := sub.Close(); err != nil {
		t.Fatalf("close subscription with unread Head event: %v", err)
	}
	c.Close()
	for _, p := range peers {
		p.close()
	}
	if err := ctx.Err(); err != nil {
		t.Fatalf("fixture did not exit before the scenario deadline: %v", err)
	}
	assertNoBlockRequest(canceled)
	assertNoBlockRequest(rejected)
	if s := c.Status(); !s.Closed || s.Memory != (ethguard.MemoryStatus{LimitBytes: limit, RejectedCalls: 1}) {
		t.Fatalf("resource state after all workers exit: closed=%t memory=%+v", s.Closed, s.Memory)
	}
}

type mixedResourcePeer struct {
	server *httptest.Server
	push   chan func(json.RawMessage) error
	work   sync.WaitGroup
}

func newMixedResourcePeer(t *testing.T, ctx context.Context, hold <-chan struct{}, dispatched chan<- struct{}, reply func(string, []json.RawMessage) (json.RawMessage, bool)) *mixedResourcePeer {
	t.Helper()
	p := &mixedResourcePeer{push: make(chan func(json.RawMessage) error, 1)}
	p.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p.work.Add(1)
		defer p.work.Done()
		conn, err := wstest.Upgrade(t, w, r)
		if err != nil {
			t.Errorf("upgrade: %v", err)
			return
		}
		defer func() { _ = conn.Close() }()
		stopClose := context.AfterFunc(ctx, func() { _ = conn.Close() })
		defer stopClose()
		done := make(chan struct{})
		var blocked sync.WaitGroup
		defer func() {
			close(done)
			blocked.Wait()
		}()
		const subID = "mixed-heads"
		for {
			body, err := conn.ReadMessage()
			if err != nil {
				return
			}
			var req struct {
				ID     json.RawMessage   `json:"id"`
				Method string            `json:"method"`
				Params []json.RawMessage `json:"params"`
			}
			if err := json.Unmarshal(body, &req); err != nil {
				t.Errorf("decode request: %v", err)
				return
			}
			respond := func(raw json.RawMessage) error {
				return conn.WriteText(fmt.Appendf(nil, `{"jsonrpc":"2.0","id":%s,"result":%s}`, req.ID, raw))
			}
			switch req.Method {
			case "eth_subscribe":
				if err := respond(fmt.Appendf(nil, "%q", subID)); err != nil {
					return
				}
				select {
				case p.push <- func(raw json.RawMessage) error {
					return conn.WriteText(fmt.Appendf(nil, `{"jsonrpc":"2.0","method":"eth_subscription","params":{"subscription":%q,"result":%s}}`, subID, raw))
				}:
				case <-ctx.Done():
					return
				}
			case "eth_unsubscribe":
				if err := respond(json.RawMessage("true")); err != nil {
					return
				}
			default:
				raw, block := reply(req.Method, req.Params)
				if !block {
					if err := respond(raw); err != nil {
						return
					}
					continue
				}
				select {
				case dispatched <- struct{}{}:
				default:
				}
				// Keep reading this connection so the withheld full block cannot stall Light or Head at the fixture.
				blocked.Go(func() {
					select {
					case <-hold:
						_ = respond(raw)
					case <-done:
					case <-ctx.Done():
					}
				})
			}
		}
	}))
	t.Cleanup(p.close)
	return p
}

func (p *mixedResourcePeer) close() {
	p.server.Close()
	p.work.Wait()
}

func mixedReceive[T any](t *testing.T, ctx context.Context, ch <-chan T, label string) T {
	t.Helper()
	select {
	case value := <-ch:
		return value
	case <-ctx.Done():
		t.Fatalf("waiting for %s: %v", label, ctx.Err())
		var zero T
		return zero
	}
}

func waitMixedStatus(t *testing.T, ctx context.Context, c *ethguard.Client, label string, ready func(ethguard.StatusReport) bool) {
	t.Helper()
	tick := time.NewTicker(time.Millisecond)
	defer tick.Stop()
	for {
		s := c.Status()
		if ready(s) {
			return
		}
		select {
		case <-ctx.Done():
			t.Fatalf("waiting for %s: %v (memory=%+v subscriptions=%+v)", label, ctx.Err(), s.Memory, s.Subscriptions)
		case <-tick.C:
		}
	}
}
