package client

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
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

// A test-only allowance above the metadata floor, not a production estimate.
const clientResidentBaseline = uint64(1 << 20)

func clientResidentPolicy() *runtime.CallMemoryPolicy {
	policy := nativeMemoryPolicy(1)
	// Small explicit accounting values isolate ownership and admission behavior.
	policy.CapacityBytes, policy.BaselineBytes, policy.EvidenceBytes = clientResidentBaseline+110*clientMemoryUnit, clientResidentBaseline, 10*clientMemoryUnit
	policy.MaxCalls, policy.MaxWaiters, policy.MaxResidents = 4, 2, 2
	policy.WaitTimeout = time.Second
	setClientTestAmount(&policy.Small, 20*clientMemoryUnit)
	setClientTestAmount(&policy.Dynamic, 80*clientMemoryUnit)
	setClientTestAmount(&policy.Heavy, 90*clientMemoryUnit)
	return policy
}

func TestMemoryResidentHTTPCallsRespectActualOwnerLifetime(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	entered, unblock := make(chan struct{}, 2), make(chan struct{})
	var unblockOnce sync.Once
	defer unblockOnce.Do(func() { close(unblock) })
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
			entered <- struct{}{}
			select {
			case <-unblock:
			case <-request.Context().Done():
				return
			}
			result = `"0x0102"`
		default:
			t.Errorf("unexpected method %s", input.Method)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":%s}`, input.ID, result)
	}))
	t.Cleanup(server.Close)
	c, err := openWithCallMemory(Config{ChainID: 1, Endpoints: []string{server.URL}}, clientResidentPolicy())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)
	address := ethapi.Address("0x" + strings.Repeat("0", 40))
	done := make(chan error, 1)
	go func() {
		code, _, err := c.PendingCodeAt(ctx, address)
		if err == nil && (len(code) != 2 || code[0] != 1 || code[1] != 2) {
			t.Errorf("unexpected first code: %x", code)
		}
		done <- err
	}()
	memoryReceive(t, entered)
	before := c.runtime.CallMemoryUsage()
	if owner, err := c.runtime.TryAcquireResident(ctx, 30*clientMemoryUnit, 0); owner != nil || !errors.Is(err, rpc.ErrMemoryBudget) || c.runtime.CallMemoryUsage() != before {
		t.Fatalf("resident allocation displaced the in-flight HTTP root: %v / %v", owner, err)
	}
	unblockOnce.Do(func() { close(unblock) })
	if err := memoryReceive(t, done); err != nil {
		t.Fatal(err)
	}
	owner, err := c.runtime.TryAcquireResident(ctx, 30*clientMemoryUnit, 0)
	if err != nil || owner == nil {
		t.Fatalf("completed HTTP root did not release capacity: %v", err)
	}
	defer owner.Release()
	code, result, err := c.PendingCodeAt(ctx, address)
	if code != nil || !errors.Is(err, rpc.ErrMemoryBudget) || result.Decision == nil || result.Decision.Adjudication.Reason != rpc.ReasonResourceLimit {
		t.Fatalf("resident-constrained native call: code=%x result=%+v err=%v", code, result, err)
	}
	if codeCalls.Load() != 1 || chainCalls.Load() != 1 {
		t.Fatalf("impossible call contacted identity or business HTTP: code=%d chain=%d", codeCalls.Load(), chainCalls.Load())
	}
	chain, _, err := c.ChainID(ctx)
	if err != nil || chain == nil || chain.Int64() != 1 {
		t.Fatalf("resident erased basic-call progress: %v / %v", chain, err)
	}
	if u := c.runtime.CallMemoryUsage(); u.ResidentReservedBytes != 30*clientMemoryUnit || u.ReservedBytes != 0 || u.TotalReservedBytes != clientResidentBaseline+40*clientMemoryUnit || u.CallCapacityBytes != 70*clientMemoryUnit {
		t.Fatalf("completed small root changed resident ownership: %+v", u)
	}
	owner.Release()
	code, _, err = c.PendingCodeAt(ctx, address)
	if err != nil || len(code) != 2 || code[0] != 1 || code[1] != 2 || codeCalls.Load() != 2 || chainCalls.Load() != 2 {
		t.Fatalf("released resident did not reopen HTTP admission: code=%x calls=%d chain=%d err=%v", code, codeCalls.Load(), chainCalls.Load(), err)
	}
	assertMemoryIdle(t, c)
	if u := c.runtime.CallMemoryUsage(); u.Residents != 0 || u.ResidentReservedBytes != 0 || u.TotalReservedBytes != clientResidentBaseline+10*clientMemoryUnit {
		t.Fatalf("HTTP ownership cleanup lost fixed baseline/evidence: %+v", u)
	}
}

func TestMemoryResidentFullEvidenceLeavesHTTPBusinessCapacity(t *testing.T) {
	url, requests := memoryHTTP(t, nil)
	policy := clientResidentPolicy()
	policy.CapacityBytes = clientResidentBaseline + 50*clientMemoryUnit // B, E=10*clientMemoryUnit and two complete 20*clientMemoryUnit-byte roots.
	c, err := openWithCallMemory(Config{ChainID: 1, Endpoints: []string{url}}, policy)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)
	holder, _, err := c.runtime.BeginCall(t.Context(), runtime.CallEntryNativeRead, methods.MethodChainID)
	if err != nil {
		t.Fatal(err)
	}
	defer holder.Release()
	if ok, err := holder.TryReserveEvidence(10 * clientMemoryUnit); !ok || err != nil {
		t.Fatalf("fill optional evidence: %v / %v", ok, err)
	}
	chain, result, err := c.ChainID(t.Context())
	if err != nil || chain == nil || chain.Int64() != 1 || result.Decision == nil || result.Decision.Status != rpc.Forwarded || requests.Load() != 2 {
		t.Fatalf("full optional evidence changed ordinary HTTP delivery: value=%v result=%+v requests=%d err=%v", chain, result, requests.Load(), err)
	}
	if u := c.runtime.CallMemoryUsage(); u.ReservedBytes != 20*clientMemoryUnit || u.EvidenceReservedBytes != 10*clientMemoryUnit || u.TotalReservedBytes != clientResidentBaseline+30*clientMemoryUnit || u.CallCapacityBytes != 40*clientMemoryUnit || u.Entries != 1 {
		t.Fatalf("business cleanup returned the other root's evidence: %+v", u)
	}
	holder.Release()
	assertMemoryIdle(t, c)
	if u := c.runtime.CallMemoryUsage(); u.EvidenceReservedBytes != 0 || u.TotalReservedBytes != clientResidentBaseline+10*clientMemoryUnit {
		t.Fatalf("evidence escaped its root owner: %+v", u)
	}
}
