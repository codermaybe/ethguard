//go:build linux

package memorybench_test

// Opt-in, one scenario per process. Peer subprocesses own response fixtures.
// Runtime counters include sampling; sampled maxima are not exact peaks.
import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"os"
	"runtime"
	"runtime/metrics"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/codermaybe/ethguard"
	"github.com/codermaybe/ethguard/ethapi"
	"github.com/codermaybe/ethguard/internal/jsonsafe"
	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/internal/rpccall/methods"
	"github.com/codermaybe/ethguard/rpc"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/trie"
)

type admissionFixture struct {
	raw     json.RawMessage
	config  mcServerConfig
	request rpc.Request
	public  func(context.Context, *ethguard.Client) (any, ethguard.CallResult, error)
}

func makeAdmissionFixture(t testing.TB, shape string) admissionFixture {
	t.Helper()
	if shape == "fullblock" || shape == "fullblock-conflict" {
		block := mcMakeLargeFixture(t)
		header := admissionHeader(t, block.Header)
		fixture := admissionFixture{
			raw: block.Raw,
			config: mcServerConfig{
				Routes:          map[string]json.RawMessage{"eth_chainId": json.RawMessage(`"0x1"`)},
				HeadersByHash:   map[string]json.RawMessage{string(block.Hash): header},
				HeadersByNumber: map[string]json.RawMessage{"0x8": header},
				BlocksByHash:    map[string]json.RawMessage{string(block.Hash): block.Raw},
				BlocksByNumber:  map[string]json.RawMessage{"0x8": block.Raw},
			},
			request: rpc.Request{Method: "eth_getBlockByNumber", Params: []any{"0x8", true}},
			public: func(ctx context.Context, c *ethguard.Client) (any, ethguard.CallResult, error) {
				return c.BlockByNumber(ctx, big.NewInt(8))
			},
		}
		if shape == "fullblock-conflict" {
			var fields map[string]json.RawMessage
			if err := json.Unmarshal(block.Raw, &fields); err != nil {
				t.Fatal(err)
			}
			var sizeHex string
			if err := json.Unmarshal(fields["size"], &sizeHex); err != nil {
				t.Fatal(err)
			}
			size, err := strconv.ParseUint(strings.TrimPrefix(sizeHex, "0x"), 16, 64)
			if err != nil {
				t.Fatal(err)
			}
			// The pinned hash must agree. A source's declared size is an
			// official comparison field outside the header hash.
			fixture.config.SourceBlocks = []json.RawMessage{block.Raw}
			for _, offset := range []uint64{1, 2} {
				fields["size"] = mcJSON(t, fmt.Sprintf("0x%x", size+offset))
				raw := mcJSON(t, fields)
				if len(raw) != len(block.Raw) {
					t.Fatal("conflict response length changed")
				}
				fixture.config.SourceBlocks = append(fixture.config.SourceBlocks, raw)
			}
		}
		return fixture
	}
	f := mcMakeFixtures(t)
	for _, headers := range []map[string]json.RawMessage{f.Config.HeadersByHash, f.Config.HeadersByNumber} {
		for key, raw := range headers {
			headers[key] = admissionHeader(t, raw)
		}
	}
	out := admissionFixture{config: f.Config}
	if shape == "feehistory" {
		const columns = 16384
		percentiles := make([]float64, columns)
		rewards := make([][]string, 16)
		for i := range percentiles {
			percentiles[i] = 50
		}
		fees := make([]string, 17)
		ratios := make([]json.Number, 16)
		for i := range fees {
			fees[i] = "0x1"
		}
		for i := range rewards {
			ratios[i] = "0"
			if i == len(rewards)-1 {
				ratios[i] = "0.00100000000000000001"
			}
			rewards[i] = make([]string, columns)
			for j := range rewards[i] {
				rewards[i][j] = "0x123456789abcdef0"
			}
		}
		out.raw = mcJSON(t, map[string]any{"oldestBlock": "0x1", "baseFeePerGas": fees, "gasUsedRatio": ratios, "reward": rewards})
		out.request = rpc.Request{Method: "eth_feeHistory", Params: []any{"0x10", "0x10", percentiles}}
		out.config.Routes[out.request.Method] = out.raw
		out.public = func(ctx context.Context, c *ethguard.Client) (any, ethguard.CallResult, error) {
			return c.FeeHistory(ctx, 16, big.NewInt(16), percentiles)
		}
		return out
	}
	if shape == "hashblock" {
		const count = 75000
		hashes := make([]string, count)
		txs := make(types.Transactions, count)
		for i := range hashes {
			hashes[i] = string(f.TxHash)
			txs[i] = f.TxBinary
		}
		var head types.Header
		if err := json.Unmarshal(f.Config.HeadersByHash[string(f.BlockHash)], &head); err != nil {
			t.Fatal(err)
		}
		head.TxHash = types.DeriveSha(txs, trie.NewStackTrie(nil))
		hash := head.Hash().Hex()
		fields := mcFields(t, &head)
		for key, value := range fields {
			if string(value) == "null" {
				delete(fields, key)
			}
		}
		fields["transactions"] = mcJSON(t, hashes)
		fields["uncles"] = json.RawMessage("[]")
		fields["size"] = json.RawMessage("\"0x500000\"")
		out.raw = mcJSON(t, fields)
		out.config.HeadersByHash[hash] = out.raw
		out.config.HeadersByNumber["0x10"] = out.raw
		out.config.HeadersByNumber["latest"] = out.raw
		out.request = rpc.Request{Method: "eth_getBlockByHash", Params: []any{hash, false}}
		out.public = func(ctx context.Context, c *ethguard.Client) (any, ethguard.CallResult, error) {
			result, err := c.Call(ctx, "eth_getBlockByHash", hash, false)
			return nil, result, err
		}
		return out
	}
	count, dataBytes := 1, (5<<20)/2
	if strings.HasSuffix(shape, "dense") {
		count, dataBytes = 8192, 32
	}
	logs := make([]*types.Log, count)
	for i := range logs {
		logs[i] = &types.Log{Address: common.HexToAddress(string(f.Address)), Topics: []common.Hash{common.HexToHash("0x42")}, Data: bytes.Repeat([]byte{0xab}, dataBytes), BlockNumber: 16, TxHash: f.TxBinary.Hash(), Index: uint(i)}
	}
	receipt := &types.Receipt{Type: types.LegacyTxType, Status: 1, CumulativeGasUsed: 30000, GasUsed: 30000, Logs: logs, TxHash: f.TxBinary.Hash(), BlockNumber: big.NewInt(16), EffectiveGasPrice: big.NewInt(2)}
	receipt.Bloom = types.CreateBloom(receipt)
	var head types.Header
	if err := json.Unmarshal(f.Config.HeadersByHash[string(f.BlockHash)], &head); err != nil {
		t.Fatal(err)
	}
	head.ReceiptHash = types.DeriveSha(types.Receipts{receipt}, trie.NewStackTrie(nil))
	head.Bloom = receipt.Bloom
	hash := ethapi.Hash(head.Hash().Hex())
	receipt.BlockHash = head.Hash()
	for _, log := range logs {
		log.BlockHash = head.Hash()
	}
	header := admissionHeader(t, mcJSON(t, &head))
	out.config.HeadersByHash[string(hash)] = header
	out.config.HeadersByNumber["0x10"] = header
	out.config.HeadersByNumber["latest"] = header
	if strings.HasPrefix(shape, "receipts") {
		row := mcFields(t, receipt)
		delete(row, "root")
		row["from"] = mcJSON(t, string(f.Address))
		row["to"] = row["from"]
		out.raw = mcJSON(t, []json.RawMessage{mcJSON(t, row)})
		out.request = rpc.Request{Method: "eth_getBlockReceipts", Params: []any{string(hash)}}
		out.public = func(ctx context.Context, c *ethguard.Client) (any, ethguard.CallResult, error) {
			return c.BlockReceipts(ctx, ethapi.BlockReference{BlockHash: &hash})
		}
	} else if strings.HasPrefix(shape, "logs") {
		out.raw = mcJSON(t, logs)
		out.request = rpc.Request{Method: "eth_getLogs", Params: []any{map[string]any{"blockHash": string(hash)}}}
		filter, err := ethapi.NewFilterQuery(mcJSON(t, out.request.Params[0]))
		if err != nil {
			t.Fatal(err)
		}
		out.public = func(ctx context.Context, c *ethguard.Client) (any, ethguard.CallResult, error) {
			return c.FilterLogs(ctx, filter)
		}
	} else {
		t.Fatalf("unknown shape %s", shape)
	}
	out.config.Routes[out.request.Method] = out.raw
	return out
}

type admissionMeasure struct {
	Shape, Mode, FixtureSHA                              string
	SourceSHAs                                           []string
	OutputSHA                                            []string
	RawBytes, Operations                                 int
	AllocBytes, Allocs                                   uint64
	WallNS, CPUNS                                        int64
	HeapStart, HeapMax, InuseMax, LiveMax, RSSMax        uint64
	Samples                                              int
	Requests                                             uint64
	ReferenceRequests                                    uint64
	Supports, Validated, Unassessed, Completed, Canceled []int
	Basis, Required, Candidates                          []int
	Statuses                                             []rpc.Status
	Reasons                                              []rpc.DecisionReason
	MemoryAtReturn, MemoryAfterClose                     ethguard.MemoryStatus
}

func admissionCPU() int64 {
	var r syscall.Rusage
	if syscall.Getrusage(syscall.RUSAGE_SELF, &r) != nil {
		return 0
	}
	return r.Utime.Nano() + r.Stime.Nano()
}

func TestAdmissionMemory(t *testing.T) {
	shape := os.Getenv("ETHGUARD_ADMISSION_SHAPE")
	if shape == "" {
		t.Skip("opt-in memory measurement")
	}
	mode := os.Getenv("ETHGUARD_ADMISSION_MODE")
	if mode != "source1" && mode != "public1" && mode != "public3" && mode != "public3-capture" && mode != "overlap3" {
		t.Fatal("invalid measurement mode")
	}
	fixture := makeAdmissionFixture(t, shape)
	report := admissionMeasure{Shape: shape, Mode: mode, FixtureSHA: fmt.Sprintf("%x", sha256.Sum256(fixture.raw)), RawBytes: len(fixture.raw), Operations: 1}
	conflict := shape == "fullblock-conflict"
	if conflict {
		if mode == "source1" || mode == "public1" {
			t.Fatal("conflict fixture requires three sources")
		}
		for _, raw := range fixture.config.SourceBlocks {
			report.SourceSHAs = append(report.SourceSHAs, fmt.Sprintf("%x", sha256.Sum256(raw)))
		}
	}
	expectedError := func(err error) bool {
		if conflict {
			return errors.Is(err, rpc.ErrConflict)
		}
		return err == nil
	}
	plan, err := methods.PlanFor(fixture.request.Method)
	if err != nil {
		t.Fatal(err)
	}
	var sourceRequest rpc.Request
	if mode == "source1" {
		frozen, err := adjudication.FreezeRequest(fixture.request, adjudication.RequestLimits{
			MaxBytes: jsonsafe.MaxBodyBytes,
			MaxItems: 2 * jsonsafe.MaxValues,
			MaxDepth: jsonsafe.MaxNestingDepth,
		})
		if err != nil {
			t.Fatal(err)
		}
		sourceRequest = frozen.Request()
	}
	var server *mcServer
	var client *ethguard.Client
	var beforeCounts map[string]uint64
	type heldResult struct {
		capture *ethguard.ResultCapture
		value   any
		result  ethguard.CallResult
		slot    adjudication.SlotObservation
		err     error
	}
	run := func() *heldResult {
		held := new(heldResult)
		if mode == "source1" {
			view, e := jsonsafe.Parse(fixture.raw)
			if e != nil {
				held.err = e
				return held
			}
			obs := rpc.Observation{Attempted: true, Source: rpc.SourceRef{ID: "bench"}, Response: rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeCompleted}, Answer: rpc.Answer{Kind: rpc.AnswerResult, Result: fixture.raw}}}
			held.slot = plan.Engine.Process(t.Context(), sourceRequest, obs, view, nil)
			if held.slot.Value == nil {
				held.err = held.slot.Source.Answer.Interpretation.Cause
			}
		} else {
			ctx := t.Context()
			if mode == "public3-capture" {
				ctx, held.capture = ethguard.WithResult(ctx)
			}
			held.value, held.result, held.err = fixture.public(ctx, client)
		}
		return held
	}
	if mode != "source1" {
		n := 1
		if mode != "public1" {
			n = 3
		}
		server = mcStartServer(t, fixture.config, n)
		client, err = ethguard.Open(ethguard.Config{ChainID: 1, Endpoints: server.Endpoints})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(client.Close)
		fixture.raw = nil
		fixture.config = mcServerConfig{}
	}
	if warm := run(); !expectedError(warm.err) {
		t.Fatalf("warmup: unexpected outcome for %s: %v", shape, warm.err)
	}
	if server != nil {
		beforeCounts = server.Counts()
	}
	if mode == "overlap3" {
		report.Operations = 3
	}
	held := make([]*heldResult, report.Operations)
	runtime.GC()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	report.HeapStart = before.HeapAlloc
	done := make(chan struct{})
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		tick := time.NewTicker(2 * time.Millisecond)
		defer tick.Stop()
		live := []metrics.Sample{{Name: "/gc/heap/live:bytes"}}
		sample := func() {
			var stats runtime.MemStats
			runtime.ReadMemStats(&stats)
			report.HeapMax = max(report.HeapMax, stats.HeapAlloc)
			report.InuseMax = max(report.InuseMax, stats.HeapInuse)
			metrics.Read(live)
			report.LiveMax = max(report.LiveMax, live[0].Value.Uint64())
			if data, e := os.ReadFile("/proc/self/statm"); e == nil {
				fields := strings.Fields(string(data))
				if len(fields) > 1 {
					pages, _ := strconv.ParseUint(fields[1], 10, 64)
					report.RSSMax = max(report.RSSMax, pages*uint64(os.Getpagesize()))
				}
			}
			report.Samples++
		}
		sample()
		for {
			select {
			case <-tick.C:
				sample()
			case <-done:
				sample()
				return
			}
		}
	}()
	start, cpu := time.Now(), admissionCPU()
	var group sync.WaitGroup
	for i := range held {
		group.Go(func() { held[i] = run() })
	}
	group.Wait()
	report.WallNS = time.Since(start).Nanoseconds()
	report.CPUNS = admissionCPU() - cpu
	close(done)
	<-stopped
	runtime.ReadMemStats(&after)
	report.AllocBytes = after.TotalAlloc - before.TotalAlloc
	report.Allocs = after.Mallocs - before.Mallocs
	if server != nil {
		report.MemoryAtReturn = client.Status().Memory
		afterCounts := server.Counts()
		method := fixture.request.Method
		if shape == "fullblock" || conflict {
			method = "eth_getBlockByHash"
			report.ReferenceRequests = afterCounts[fixture.request.Method] - beforeCounts[fixture.request.Method]
		}
		report.Requests = afterCounts[method] - beforeCounts[method]
		if report.Requests < uint64(report.Operations) {
			t.Fatalf("wire business requests = %d, want at least %d", report.Requests, report.Operations)
		}
	}
	for _, h := range held {
		if !expectedError(h.err) {
			t.Fatalf("measurement: %v", h.err)
		}
		var raw json.RawMessage
		if mode == "source1" {
			outcome, err := adjudication.Resolve(plan.Engine, &adjudication.Corroboration{Floor: 1}, false, []adjudication.SlotObservation{h.slot})
			if err != nil {
				t.Fatalf("resolve source1: %v", err)
			}
			raw = outcome.Decision.Value
			report.Validated = append(report.Validated, 1)
			report.Supports = append(report.Supports, 1)
			report.Unassessed = append(report.Unassessed, 0)
		} else {
			if h.result.Decision == nil {
				t.Fatal("missing decision")
			}
			d := h.result.Decision
			if h.capture != nil {
				captured, published, err := h.capture.Result()
				if err != nil || !published || !expectedError(captured.Err) || captured.Decision == nil ||
					!bytes.Equal(captured.Decision.Value, d.Value) {
					t.Fatalf("capture did not retain the official result: published=%v err=%v", published, err)
				}
			}
			raw = d.Value
			report.Supports = append(report.Supports, len(d.Support))
			valid, unassessed, completed, canceled := 0, 0, 0, 0
			for _, source := range d.Sources {
				if source.Exchange.Progress == rpc.ExchangeCompleted {
					completed++
				}
				if errors.Is(source.Exchange.Cause, context.Canceled) || errors.Is(source.Exchange.Cause, rpc.ErrDecisionComplete) || errors.Is(source.Answer.Interpretation.Cause, rpc.ErrDecisionComplete) {
					canceled++
				}
				if source.Answer.Interpretation.State == rpc.InterpretationValidated {
					valid++
				}
				if source.Answer.Interpretation.State == rpc.InterpretationUnassessed {
					unassessed++
				}
			}
			report.Validated = append(report.Validated, valid)
			a := d.Adjudication
			report.Basis = append(report.Basis, a.Basis)
			report.Required = append(report.Required, a.Required)
			report.Candidates = append(report.Candidates, len(a.Candidates))
			report.Statuses = append(report.Statuses, d.Status)
			report.Reasons = append(report.Reasons, a.Reason)
			if conflict {
				block, ok := h.value.(*ethapi.Block)
				if !ok || block != nil || len(raw) != 0 || d.Status != rpc.Unknown ||
					a.Reason != rpc.ReasonConflictingCandidates || a.Basis != 3 || a.Required != 2 ||
					valid != 3 || completed != 3 || len(a.Candidates) != 3 {
					t.Fatalf("conflict expected three distinct valid candidates and no official value: type=%T bytes=%d status=%v adjudication=%+v valid=%d completed=%d", h.value, len(raw), d.Status, a, valid, completed)
				}
			}
			report.Unassessed = append(report.Unassessed, unassessed)
			report.Completed = append(report.Completed, completed)
			report.Canceled = append(report.Canceled, canceled)
		}
		report.OutputSHA = append(report.OutputSHA, fmt.Sprintf("%x", sha256.Sum256(raw)))
	}
	if client != nil {
		client.Close()
		report.MemoryAfterClose = client.Status().Memory
	}
	runtime.KeepAlive(held)
	encoded, err := json.Marshal(report)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("ADMISSION_MEASUREMENT %s", encoded)
}

// Geth's JSON includes null for optional header members whose official schema
// permits absence but not null. Fixture setup supplies the strict wire shape.
func admissionHeader(t testing.TB, raw json.RawMessage) json.RawMessage {
	t.Helper()
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		t.Fatal(err)
	}
	for key, value := range fields {
		if string(value) == "null" {
			delete(fields, key)
		}
	}
	return mcJSON(t, fields)
}
