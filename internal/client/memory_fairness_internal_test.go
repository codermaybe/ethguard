package client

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
	"sync/atomic"
	"testing"
	"time"

	"github.com/codermaybe/ethguard/ethapi"
	"github.com/codermaybe/ethguard/internal/rpccall/methods"
	"github.com/codermaybe/ethguard/internal/runtime"
	"github.com/codermaybe/ethguard/rpc"
)

func clientFairnessPolicy() *runtime.CallMemoryPolicy {
	policy := nativeMemoryPolicy(1)
	// Tiny accounting values exercise scheduling, not measured heap costs.
	policy.CapacityBytes, policy.MaxCalls, policy.MaxWaiters = 100*clientMemoryUnit, 6, 4
	policy.WaitTimeout = 5 * time.Second
	policy.FastMaxBytes, policy.FastBytes, policy.FastEntries, policy.FastWaiters = 20*clientMemoryUnit, 20*clientMemoryUnit, 3, 2
	setClientTestAmount(&policy.Small, 20*clientMemoryUnit)
	setClientTestAmount(&policy.Dynamic, 80*clientMemoryUnit)
	setClientTestAmount(&policy.Heavy, 90*clientMemoryUnit)
	return policy
}

func TestMemoryFairnessSmallHTTPReadPassesWaitingNormalRead(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	codeEntered, releaseCode := make(chan struct{}, 2), make(chan struct{})
	var releaseOnce sync.Once
	defer releaseOnce.Do(func() { close(releaseCode) })
	var codeCalls, chainCalls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, request *http.Request) {
		var input struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
		}
		if err := json.NewDecoder(request.Body).Decode(&input); err != nil {
			t.Error(err)
			return
		}
		result := `"0x1"`
		switch input.Method {
		case methods.MethodChainID:
			chainCalls.Add(1)
		case methods.MethodGetCode:
			codeCalls.Add(1)
			codeEntered <- struct{}{}
			select {
			case <-releaseCode:
			case <-request.Context().Done():
				return
			}
			result = `"0x0102"`
		default:
			t.Errorf("unexpected HTTP method %q", input.Method)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":%s}`, input.ID, result)
	}))
	t.Cleanup(server.Close)
	c, err := openWithCallMemory(Config{ChainID: 1, Endpoints: []string{server.URL}}, clientFairnessPolicy())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)
	address := ethapi.Address("0x" + strings.Repeat("0", 40))
	done := make(chan error, 2)
	readCode := func() {
		code, _, err := c.PendingCodeAt(ctx, address)
		if err == nil && (len(code) != 2 || code[0] != 1 || code[1] != 2) {
			t.Errorf("lost code result: %x", code)
		}
		done <- err
	}
	go readCode()
	memoryReceive(t, codeEntered)
	go readCode()
	waitMemoryState(t, c, func(usage runtime.CallMemoryUsage) bool { return usage.Waiters == 1 })
	value, _, err := c.ChainID(ctx)
	if err != nil || value == nil || value.Int64() != 1 {
		t.Fatalf("small HTTP call was blocked by the ordinary queue: value=%v err=%v", value, err)
	}
	if codeCalls.Load() != 1 || chainCalls.Load() != 2 {
		t.Fatalf("waiting root contacted HTTP or small root never entered: code=%d chain=%d", codeCalls.Load(), chainCalls.Load())
	}
	if usage := c.runtime.CallMemoryUsage(); usage.Entries != 2 || usage.Waiters != 1 || usage.ReservedBytes != 80*clientMemoryUnit {
		t.Fatalf("small completion changed ordinary ownership: %+v", usage)
	}
	releaseOnce.Do(func() { close(releaseCode) })
	for range 2 {
		if err := memoryReceive(t, done); err != nil {
			t.Fatal(err)
		}
	}
	if codeCalls.Load() != 2 {
		t.Fatalf("queued ordinary call did not later reach HTTP: %d", codeCalls.Load())
	}
	assertMemoryIdle(t, c)
}

func TestMemoryFairnessRejectedClassDoesNotContactHTTP(t *testing.T) {
	url, requests := memoryHTTP(t, nil)
	policy := clientFairnessPolicy()
	c, err := openWithCallMemory(Config{ChainID: 1, Endpoints: []string{url}}, policy)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)
	value, result, err := c.BlockByNumber(t.Context(), big.NewInt(1))
	if value != nil || !errors.Is(err, rpc.ErrMemoryBudget) || result.Decision == nil || result.Decision.Adjudication.Reason != rpc.ReasonResourceLimit {
		t.Fatalf("impossible heavy request: value=%v result=%+v err=%v", value, result, err)
	}
	var held []*runtime.CallReservation
	for range policy.FastEntries {
		entry, _, err := c.runtime.BeginCallEntry(t.Context(), runtime.CallEntryNativeRead, methods.MethodChainID)
		if err != nil {
			t.Fatal(err)
		}
		defer entry.Release()
		held = append(held, entry)
	}
	chain, result, err := c.ChainID(t.Context())
	if chain != nil || !errors.Is(err, rpc.ErrMemoryBudget) || result.Decision == nil || result.Decision.Adjudication.Reason != rpc.ReasonResourceLimit {
		t.Fatalf("full small-entry allowance: value=%v result=%+v err=%v", chain, result, err)
	}
	if requests.Load() != 0 {
		t.Fatalf("rejected root performed identity or business HTTP: %d", requests.Load())
	}
	for _, entry := range held {
		entry.Release()
	}
	assertMemoryIdle(t, c)
}
