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
	OutputSHA                                            []string
	RawBytes, Operations                                 int
	AllocBytes, Allocs                                   uint64
	WallNS, CPUNS                                        int64
	HeapStart, HeapMax, InuseMax, LiveMax, RSSMax        uint64
	Samples                                              int
	Requests                                             uint64
	Supports, Validated, Unassessed, Completed, Canceled []int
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
	if mode != "source1" && mode != "public1" && mode != "public3" && mode != "overlap3" {
		t.Fatal("invalid measurement mode")
	}
	fixture := makeAdmissionFixture(t, shape)
	report := admissionMeasure{Shape: shape, Mode: mode, FixtureSHA: fmt.Sprintf("%x", sha256.Sum256(fixture.raw)), RawBytes: len(fixture.raw), Operations: 1}
	plan, err := methods.PlanFor(fixture.request.Method)
	if err != nil {
		t.Fatal(err)
	}
	var server *mcServer
	var client *ethguard.Client
	var beforeCounts map[string]uint64
	type heldResult struct {
		value     any
		result    ethguard.CallResult
		canonical adjudication.CanonicalResult
		err       error
	}
	run := func() *heldResult {
		held := new(heldResult)
		if mode == "source1" {
			view, e := jsonsafe.Parse(fixture.raw)
			if e != nil {
				held.err = e
				return held
			}
			held.canonical, held.err = plan.Canonical.Process(t.Context(), fixture.request, view, nil)
		} else {
			held.value, held.result, held.err = fixture.public(t.Context(), client)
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
	if warm := run(); warm.err != nil {
		t.Fatalf("warmup: %v; decision: %+v", warm.err, warm.result.Decision)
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
		report.Requests = server.Counts()[fixture.request.Method] - beforeCounts[fixture.request.Method]
	}
	for _, h := range held {
		if h.err != nil {
			t.Fatalf("measurement: %v", h.err)
		}
		var raw json.RawMessage
		if mode == "source1" {
			raw = h.canonical.Value()
			report.Validated = append(report.Validated, 1)
			report.Supports = append(report.Supports, 1)
			report.Unassessed = append(report.Unassessed, 0)
		} else {
			if h.result.Decision == nil {
				t.Fatal("missing decision")
			}
			d := h.result.Decision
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
