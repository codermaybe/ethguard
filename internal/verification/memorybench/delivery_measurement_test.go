//go:build linux

package memorybench_test

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"math/big"
	"net/http"
	"os"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/codermaybe/ethguard"
	"github.com/codermaybe/ethguard/ethadapter"
	"github.com/codermaybe/ethguard/ethapi"
	"github.com/codermaybe/ethguard/rpc"
	"github.com/ethereum/go-ethereum/core/types"
)

const (
	deliveryPeers    = 2 // Both sources must validate, so early stop cannot vary the work.
	deliveryCalls    = 3
	deliveryEvidence = 512 << 10
	deliveryRawItem  = 64 << 10
)

type deliveryReport struct {
	Mode, FixtureSHA, OfficialSHA, BlockHash             string
	RawBytes, Transactions, Operations, Sources          int
	Requests, ReferenceRequests, IdentityRequests        uint64
	AllocBytes, Allocs, HeapStart, HeapMax, RSSMax       uint64
	NativeAllocBytes, NativeAllocs                       uint64
	HeapHeldAfterGC, HeapReleasedAfterGC, Samples        uint64
	WallNS, CPUNS, NativeWallNS, NativeCPUNS             int64
	PendingBefore, PendingAtReturn                       uint64
	EvidenceMinBytes, EvidenceMaxBytes, EvidenceRawBytes int
	EvidenceDropped, EvidenceTruncated                   uint64
	MemoryAtConversion, MemoryAtReturn, MemoryAfterClose ethguard.MemoryStatus
}

type deliveryHeld struct {
	native *ethapi.Block
	geth   *types.Block
	result ethguard.CallResult
	err    error
}

func TestDeliveryMemory(t *testing.T) {
	size := mcLargeBytes
	switch os.Getenv("ETHGUARD_ADMISSION_SHAPE") {
	case "fullblock-delivery":
	case "fullblock-delivery-smoke":
		// Keep race instrumentation below the per-attempt transport timeout.
		size = 256 << 10
	default:
		t.Skip("opt-in delivery measurement")
	}
	mode := os.Getenv("ETHGUARD_ADMISSION_MODE")
	switch mode {
	case "native", "native-evidence", "native-head", "geth", "geth-head", "geth-head-evidence":
	default:
		t.Fatalf("invalid delivery mode %q", mode)
	}
	geth := strings.HasPrefix(mode, "geth")
	withHead := strings.Contains(mode, "-head")
	withEvidence := strings.HasSuffix(mode, "-evidence")
	ctx, cancel := context.WithTimeout(t.Context(), 40*time.Second)
	defer cancel()
	fixture := mcMakeSizedBlock(t, size)
	fixtureSHA := sha256.Sum256(fixture.Raw)
	prefixSHA := sha256.Sum256(fixture.Raw[:deliveryRawItem])
	report := deliveryReport{Mode: mode, FixtureSHA: fmt.Sprintf("%x", fixtureSHA), BlockHash: string(fixture.Hash),
		RawBytes: fixture.RawBytes, Transactions: fixture.Transactions, Operations: deliveryCalls, Sources: deliveryPeers}
	var head types.Header
	if err := json.Unmarshal(fixture.Header, &head); err != nil {
		t.Fatal(err)
	}
	firstHead := head.Hash().Hex()
	head.ParentHash = head.Hash()
	head.Number = big.NewInt(9)
	head.Time += 12
	secondHead := head.Hash().Hex()
	second := admissionHeader(t, mcJSON(t, &head))
	server := mcStartServer(t, mcServerConfig{
		Routes:          map[string]json.RawMessage{"eth_chainId": json.RawMessage(`"0x1"`)},
		HeadersByHash:   map[string]json.RawMessage{firstHead: fixture.Header, secondHead: second},
		HeadersByNumber: map[string]json.RawMessage{"0x8": fixture.Header, "0x9": second, "latest": second},
		BlocksByHash:    map[string]json.RawMessage{firstHead: fixture.Raw},
		HeadEvents:      []json.RawMessage{fixture.Header, second},
	}, deliveryPeers)
	fixture.Raw, fixture.Header = nil, nil
	var endpoints []string
	for _, endpoint := range server.Endpoints {
		endpoints = append(endpoints, "ws"+strings.TrimPrefix(endpoint, "http"))
	}
	client, err := ethguard.Open(ethguard.Config{ChainID: 1, Endpoints: endpoints})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(client.Close)
	var closeHead func() error
	if withHead {
		sub, err := client.SubscribeNewHead(ctx)
		if err != nil {
			t.Fatal(err)
		}
		closeHead = sub.Close
		defer func() { _ = closeHead() }()
		for i, hash := range []string{firstHead, secondHead} {
			server.pushDeliveryHead(t, ctx, i)
			waitDeliveryHead(t, ctx, client, uint64(i+1), hash)
		}
		report.PendingBefore = 2
	}
	read := func(h *deliveryHeld) {
		callCtx := ctx
		if withEvidence {
			callCtx, h.err = ethguard.WithSourceEvidence(ctx, deliveryEvidence)
			if h.err != nil {
				return
			}
		}
		h.native, h.result, h.err = client.BlockByHash(callCtx, fixture.Hash)
	}
	convert := func(h *deliveryHeld) {
		if h.err == nil {
			h.geth, _, h.err = ethadapter.ToGethBlock(h.native, nil)
		}
	}
	var warm deliveryHeld
	read(&warm)
	if geth {
		convert(&warm)
	}
	checkDelivery(t, &warm, fixture, geth)
	warm = deliveryHeld{}
	beforeCounts := server.Counts()
	held := make([]deliveryHeld, deliveryCalls)
	runtime.GC()
	var before, nativeEnd, end runtime.MemStats
	runtime.ReadMemStats(&before)
	report.HeapStart = before.HeapAlloc
	stop := sampleDelivery(&report)
	var workers sync.WaitGroup
	start, cpu := time.Now(), admissionCPU()
	for i := range held {
		workers.Go(func() { read(&held[i]) })
	}
	workers.Wait()
	report.NativeWallNS, report.NativeCPUNS = time.Since(start).Nanoseconds(), admissionCPU()-cpu
	runtime.ReadMemStats(&nativeEnd)
	// Pin the phase boundary: the native calls have returned, so no Heavy
	// slot covers the concurrent adapter conversions below. The caller keeps
	// its decisions/evidence and delivered values until the final checkpoint.
	state := client.Status()
	report.MemoryAtConversion = state.Memory
	if state.Memory.InFlightHeavy != 0 || state.Memory.WaitingCalls != 0 {
		stop()
		t.Fatalf("native calls still counted: %+v", state.Memory)
	}
	if geth {
		for i := range held {
			workers.Go(func() { convert(&held[i]) })
		}
		workers.Wait()
	}
	report.WallNS, report.CPUNS = time.Since(start).Nanoseconds(), admissionCPU()-cpu
	stop()
	runtime.ReadMemStats(&end)
	report.AllocBytes, report.Allocs = end.TotalAlloc-before.TotalAlloc, end.Mallocs-before.Mallocs
	report.NativeAllocBytes, report.NativeAllocs = nativeEnd.TotalAlloc-before.TotalAlloc, nativeEnd.Mallocs-before.Mallocs
	state = client.Status()
	report.MemoryAtReturn = state.Memory
	if withHead {
		if len(state.Subscriptions) != 1 || state.Subscriptions[0].PendingNative != 2 || state.Subscriptions[0].LastBlockHash != secondHead || report.MemoryAtReturn.SubscriptionBytes == 0 {
			t.Fatalf("unread Head events did not overlap delivery: %+v", state.Subscriptions)
		}
		report.PendingAtReturn = state.Subscriptions[0].PendingNative
	}
	afterCounts := server.Counts()
	report.Requests = afterCounts["eth_getBlockByHash"] - beforeCounts["eth_getBlockByHash"]
	report.ReferenceRequests = afterCounts["eth_getBlockByNumber"] - beforeCounts["eth_getBlockByNumber"]
	report.IdentityRequests = afterCounts["eth_chainId"] - beforeCounts["eth_chainId"]
	if report.Requests != deliveryCalls*deliveryPeers || report.ReferenceRequests != 0 || report.IdentityRequests != 0 {
		t.Fatalf("unexpected measured requests: business=%d reference=%d identity=%d", report.Requests, report.ReferenceRequests, report.IdentityRequests)
	}
	for i := range held {
		h := &held[i]
		checkDelivery(t, h, fixture, geth)
		digest := fmt.Sprintf("%x", sha256.Sum256(h.result.Decision.Value))
		if i == 0 {
			report.OfficialSHA = digest
		} else if report.OfficialSHA != digest {
			t.Fatal("official result differs between calls")
		}
		e := h.result.SourceEvidence
		if !withEvidence {
			if e != nil {
				t.Fatal("unexpected source evidence")
			}
			continue
		}
		if e == nil || e.Limit != deliveryEvidence || e.Bytes > e.Limit || !e.Truncated || len(e.Raw) != deliveryPeers {
			t.Fatalf("unexpected evidence summary for call %d", i)
		}
		for _, raw := range e.Raw {
			if raw.Method != "eth_getBlockByHash" || !raw.Truncated || len(raw.Value) != deliveryRawItem || sha256.Sum256(raw.Value) != prefixSHA {
				t.Fatalf("wrong retained source material: method=%s bytes=%d truncated=%t", raw.Method, len(raw.Value), raw.Truncated)
			}
			report.EvidenceRawBytes += len(raw.Value)
		}
		if i == 0 || e.Bytes < report.EvidenceMinBytes {
			report.EvidenceMinBytes = e.Bytes
		}
		report.EvidenceMaxBytes = max(report.EvidenceMaxBytes, e.Bytes)
		report.EvidenceDropped += e.Dropped
		report.EvidenceTruncated++
	}
	if geth {
		for i := range held {
			held[i].native = nil
		}
	}
	runtime.GC()
	runtime.ReadMemStats(&end)
	report.HeapHeldAfterGC = end.HeapAlloc
	runtime.KeepAlive(held)
	if closeHead != nil {
		if err := closeHead(); err != nil {
			t.Fatal(err)
		}
	}
	client.Close()
	report.MemoryAfterClose = client.Status().Memory
	if report.MemoryAfterClose != (ethguard.MemoryStatus{}) {
		t.Fatalf("live resources after close: %+v", report.MemoryAfterClose)
	}
	runtime.GC()
	runtime.ReadMemStats(&end)
	report.HeapReleasedAfterGC = end.HeapAlloc
	t.Logf("ADMISSION_MEASUREMENT %s", mcJSON(t, report))
}

func checkDelivery(t *testing.T, h *deliveryHeld, fixture mcLargeFixture, geth bool) {
	t.Helper()
	mcLargeCheck(t, &mcLargeHeld{Block: h.native, Result: h.result}, fixture, deliveryPeers, h.err)
	d := h.result.Decision
	if d.Adjudication.Basis != deliveryPeers || d.Adjudication.Required != deliveryPeers || len(d.Support) != deliveryPeers || len(d.Sources) != deliveryPeers {
		t.Fatalf("wrong delivery quorum: %+v", d.Adjudication)
	}
	for _, s := range d.Sources {
		if s.Exchange.Progress != rpc.ExchangeCompleted || s.Answer.Interpretation.State != rpc.InterpretationValidated {
			t.Fatalf("delivery source did not complete admission: %+v", s)
		}
	}
	if geth && (h.geth == nil || h.geth.Hash().Hex() != string(fixture.Hash) || len(h.geth.Transactions()) != fixture.Transactions) {
		t.Fatal("geth projection changed the block hash or transaction count")
	}
}

func (s *mcServer) pushDeliveryHead(t *testing.T, ctx context.Context, index int) {
	t.Helper()
	for _, endpoint := range s.Endpoints {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, fmt.Sprintf("%s/__memorybench_head?index=%d", endpoint, index), nil)
		if err != nil {
			t.Fatal(err)
		}
		res, err := s.control.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = res.Body.Close()
		if res.StatusCode != http.StatusNoContent {
			t.Fatalf("push head %d: %s", index, res.Status)
		}
	}
}

func waitDeliveryHead(t *testing.T, ctx context.Context, client *ethguard.Client, pending uint64, hash string) {
	t.Helper()
	tick := time.NewTicker(time.Millisecond)
	defer tick.Stop()
	for {
		state := client.Status().Subscriptions
		if len(state) == 1 && state[0].PendingNative == pending && state[0].LastBlockHash == hash {
			return
		}
		select {
		case <-ctx.Done():
			t.Fatalf("Head did not enqueue %d events: %+v", pending, state)
		case <-tick.C:
		}
	}
}

func sampleDelivery(report *deliveryReport) func() {
	done, exited := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(exited)
		tick := time.NewTicker(2 * time.Millisecond)
		defer tick.Stop()
		for {
			var mem runtime.MemStats
			runtime.ReadMemStats(&mem)
			report.HeapMax = max(report.HeapMax, mem.HeapAlloc)
			if raw, err := os.ReadFile("/proc/self/statm"); err == nil {
				fields := strings.Fields(string(raw))
				if len(fields) > 1 {
					pages, _ := strconv.ParseUint(fields[1], 10, 64)
					report.RSSMax = max(report.RSSMax, pages*uint64(os.Getpagesize()))
				}
			}
			report.Samples++
			select {
			case <-done:
				return
			case <-tick.C:
			}
		}
	}()
	return func() { close(done); <-exited }
}
