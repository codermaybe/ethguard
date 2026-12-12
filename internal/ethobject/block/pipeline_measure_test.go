//go:build linux

package block_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"runtime"
	"runtime/debug"
	"runtime/metrics"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/codermaybe/ethguard"
	"github.com/codermaybe/ethguard/ethapi"
	"github.com/codermaybe/ethguard/internal/client/values"
	objectblock "github.com/codermaybe/ethguard/internal/ethobject/block"
	"github.com/codermaybe/ethguard/rpc"
)

type selection struct {
	Scenario, Layer, ExtensionContract string
	Shape                              string
	Bytes                              int
	Members                            int
}

func selected(tb testing.TB) selection {
	tb.Helper()
	s := selection{Scenario: os.Getenv("ETHGUARD_RESPONSE_SCENARIO"), Layer: os.Getenv("ETHGUARD_RESPONSE_LAYER"), Members: 1}
	s.ExtensionContract = "complete"
	s.Shape = os.Getenv("ETHGUARD_RESPONSE_SHAPE")
	if s.Shape == "" {
		s.Shape = "calldata"
	}
	s.Bytes = fixtureSize(tb)
	if s.Scenario == "" {
		s.Scenario = "same"
	}
	if s.Layer == "" {
		s.Layer = "public"
	}
	if n := os.Getenv("ETHGUARD_RESPONSE_MEMBERS"); n != "" {
		var err error
		s.Members, err = strconv.Atoi(n)
		if err != nil {
			tb.Fatal(err)
		}
	}
	if s.Members != 1 && s.Members != 3 {
		tb.Fatal("members must be 1 or 3")
	}
	if s.Layer != "source" && s.Layer != "typed" && s.Layer != "public" {
		tb.Fatal("layer must be source, typed, or public")
	}
	switch s.Scenario {
	case "same", "unknown":
	case "variants", "candidates", "overlap", "overlap-candidates":
		if s.Members != 3 {
			tb.Fatal("variants/candidates/overlap require N3")
		}
	default:
		tb.Fatal("unknown pipeline scenario")
	}
	if s.Layer != "public" && s.Members != 1 {
		tb.Fatal("source and typed layers process exactly one source; use N1")
	}
	if strings.HasPrefix(s.Scenario, "overlap") && s.Layer != "public" {
		tb.Fatal("overlap is a public-call scenario")
	}
	return s
}

type operation struct {
	Value  any
	Result ethguard.CallResult
	Err    error
}
type workload struct {
	s         selection
	f         fixture
	p         *provider
	c         *ethguard.Client
	canonical json.RawMessage
}

func prepare(tb testing.TB, s selection) *workload {
	tb.Helper()
	w := &workload{s: s, f: makeFixture(tb, s.Shape, s.Scenario, s.Bytes, s.Members)}
	if s.Layer == "public" {
		w.p = startProvider(tb, w.f, s.Members)
		var err error
		w.c, err = ethguard.Open(ethguard.Config{ChainID: 1, Endpoints: w.p.Endpoints})
		if err != nil {
			tb.Fatal(err)
		}
		tb.Cleanup(w.c.Close)
		// The provider child owns all raw response storage during measured
		// public calls. Retain only hash/count/digests for result validation.
		w.f.Blocks = nil
		w.f.Header = nil
	} else if s.Layer == "typed" {
		admitted, err := objectblock.AdmitBlock(tb.Context(), rpc.Request{Method: "eth_getBlockByHash", Params: []any{string(w.f.Hash), true}}, w.f.Blocks[0], true, nil)
		if err != nil {
			tb.Fatal(err)
		}
		w.canonical = admitted.Canonical()
		w.f.Blocks = nil
		w.f.Header = nil
	}
	// One complete warmup, with result checking, is excluded from all metrics.
	for _, op := range w.run(tb.Context()) {
		w.check(tb, op)
	}
	w.waitRetired(tb)
	if w.p != nil {
		w.p.waitIdle()
	}
	return w
}

func (w *workload) waitRetired(tb testing.TB) {
	tb.Helper()
	if w.c == nil {
		return
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		m := w.c.Status().Memory
		if m.InFlightLight == 0 && m.InFlightHeavy == 0 && m.WaitingCalls == 0 && m.ActiveSyncWrites == 0 && m.ActiveSubscriptions == 0 && m.SubscriptionBytes == 0 {
			return
		}
		if time.Now().After(deadline) {
			tb.Fatalf("public work did not retire: %+v", m)
		}
		time.Sleep(time.Millisecond)
	}
}

func (w *workload) one(ctx context.Context) operation {
	var op operation
	switch w.s.Layer {
	case "source":
		op.Value, op.Err = objectblock.AdmitBlock(ctx, rpc.Request{Method: "eth_getBlockByHash", Params: []any{string(w.f.Hash), true}}, w.f.Blocks[0], true, nil)
	case "typed":
		op.Value, op.Err = values.DecodeBlockAdmitted(w.canonical)
	case "public":
		op.Value, op.Result, op.Err = w.c.BlockByHash(ctx, w.f.Hash)
	}
	return op
}

func (w *workload) run(ctx context.Context) []operation {
	if !strings.HasPrefix(w.s.Scenario, "overlap") {
		return []operation{w.one(ctx)}
	}
	out := make([]operation, 2)
	var workers sync.WaitGroup
	start := make(chan struct{})
	for i := range out {
		workers.Add(1)
		go func() { defer workers.Done(); <-start; out[i] = w.one(ctx) }()
	}
	close(start)
	workers.Wait()
	return out
}

func (w *workload) check(tb testing.TB, op operation) {
	tb.Helper()
	conflict := w.s.Layer == "public" && (w.s.Scenario == "candidates" || w.s.Scenario == "overlap-candidates")
	if conflict {
		if !errors.Is(op.Err, rpc.ErrConflict) || op.Result.Decision == nil {
			tb.Fatalf("expected official declaration conflict, got %v", op.Err)
		}
		d := op.Result.Decision
		if d.Status != rpc.Unknown || len(d.Value) != 0 || d.Adjudication.Basis != 3 || d.Adjudication.Required != 2 {
			tb.Fatalf("unexpected official conflict decision: %+v", d)
		}
		if d.Extensions != nil {
			tb.Fatal("failed official decision delivered extensions")
		}
		if len(d.SourceFaults) != 0 || len(d.Sources) != 3 || len(d.Adjudication.Candidates) != 3 {
			tb.Fatalf("conflict did not retain three valid candidates: %+v", d)
		}
		seen := map[string]bool{}
		members := map[int]bool{}
		supported, dissented := 0, 0
		for _, fact := range d.Sources {
			if fact.Source.ID == "" || seen[fact.Source.ID] || !fact.Attempted || fact.Exchange.Progress != rpc.ExchangeCompleted {
				tb.Fatalf("candidate source was duplicated or incomplete: %+v", fact)
			}
			member := -1
			for i, endpoint := range w.p.Endpoints {
				if fact.Source.URL == endpoint || fact.Source.ID == endpoint {
					member = i
					break
				}
			}
			if member < 0 || members[member] {
				tb.Fatalf("candidate source is not a unique configured member: %+v", fact.Source)
			}
			seen[fact.Source.ID], members[member] = true, true
			switch fact.Relation {
			case rpc.VerdictSupported:
				supported++
			case rpc.VerdictDissented:
				dissented++
			default:
				tb.Fatalf("candidate source was not admitted: %+v", fact)
			}
		}
		if supported != 1 || dissented != 2 {
			tb.Fatalf("candidate source relations: supported=%d dissented=%d", supported, dissented)
		}
		for _, candidate := range d.Adjudication.Candidates {
			if len(candidate.Sources) != 1 || !seen[candidate.Sources[0].ID] {
				tb.Fatalf("candidate group is not a unique admitted source: %+v", candidate)
			}
			delete(seen, candidate.Sources[0].ID)
		}
		return
	}
	if op.Err != nil {
		tb.Fatalf("%s/%s failed: %v", w.s.Scenario, w.s.Layer, op.Err)
	}
	if w.s.Layer == "source" {
		canonical := w.sourceCanonical(tb, op.Value)
		block, err := ethapi.NewBlock(canonical)
		if err != nil {
			tb.Fatalf("owner block canonical result: %v", err)
		}
		op.Value = &block
	}
	block, ok := op.Value.(*ethapi.Block)
	if !ok || block == nil || block.Hash != w.f.Hash || block.Transactions.FullTransactions == nil || len(*block.Transactions.FullTransactions) != w.f.Transactions {
		tb.Fatalf("block identity/count: %T", op.Value)
	}
	if w.s.Layer == "public" {
		want := rpc.Corroborated
		if w.s.Members == 1 {
			want = rpc.Forwarded
		}
		if op.Result.Decision == nil || op.Result.Decision.Status != want {
			tb.Fatalf("public status: %+v", op.Result.Decision)
		}
		if w.s.ExtensionContract == "complete" {
			w.checkExtensions(tb, op.Result.Decision)
		}
	}
}

func (w *workload) sourceCanonical(tb testing.TB, value any) json.RawMessage {
	tb.Helper()

	block, ok := value.(*objectblock.FullBlock)
	if !ok || block == nil {
		tb.Fatalf("owner block result has no canonical value: %T", value)
	}
	return block.Canonical()
}

func (w *workload) checkExtensions(tb testing.TB, d *rpc.Decision) {
	tb.Helper()
	type identity struct {
		Path, SHA256 string
		Bytes        int
	}
	want := map[identity]map[string]bool{}
	supported := 0
	for _, fact := range d.Sources {
		if fact.Relation != rpc.VerdictSupported {
			continue
		}
		member := -1
		for i, endpoint := range w.p.Endpoints {
			if fact.Source.URL == endpoint || fact.Source.ID == endpoint {
				member = i
				break
			}
		}
		if member < 0 {
			tb.Fatalf("unknown supporter identity: %+v", fact.Source)
		}
		supported++
		for path, value := range w.f.ExpectedUnknown[member] {
			key := identity{path, value.SHA256, value.Bytes}
			if want[key] == nil {
				want[key] = map[string]bool{}
			}
			want[key][fact.Source.ID] = true
		}
	}
	if supported == 0 {
		tb.Fatal("successful result has no observed supported source")
	}
	fields := 0
	if d.Extensions != nil {
		for _, field := range d.Extensions.Fields {
			fields++
			key := identity{field.Path, digest(field.Value), len(field.Value)}
			sources, ok := want[key]
			if !ok {
				tb.Fatalf("unexpected extension identity %s (%d bytes)", field.Path, len(field.Value))
			}
			if len(sources) != len(field.Sources) {
				tb.Fatalf("extension %s source count=%d want=%d", field.Path, len(field.Sources), len(sources))
			}
			for _, source := range field.Sources {
				if !sources[source.ID] {
					tb.Fatalf("extension %s unexpected/duplicate source %s", field.Path, source.ID)
				}
				delete(sources, source.ID)
			}
			delete(want, key)
		}
	}
	if len(want) != 0 {
		tb.Fatalf("incomplete extension delivery: %d missing variants after %d fields", len(want), fields)
	}
}

type sourceFact struct {
	ID, Relation string
	Attempted    bool
}
type decisionFact struct {
	Status                    string       `json:"status"`
	Completed                 int          `json:"completed_sources"`
	Supported                 int          `json:"supported_sources"`
	Attempted                 int          `json:"attempted_sources"`
	Sources                   []sourceFact `json:"sources"`
	Support                   []string     `json:"support"`
	ExtensionFields           int          `json:"extension_fields"`
	ExtensionValueBytes       int          `json:"extension_value_bytes"`
	ExtensionSourceReferences int          `json:"extension_source_references"`
	OfficialBytes             int          `json:"official_bytes"`
}

type outputFact struct {
	Operation      int    `json:"operation"`
	Representation string `json:"representation"`
	Bytes          int    `json:"bytes"`
	SHA256         string `json:"sha256"`
}

// Output encoding and hashing are performed after all measured windows close.
func (w *workload) output(tb testing.TB, index int, op operation) outputFact {
	tb.Helper()
	var raw json.RawMessage
	var representation string
	switch w.s.Layer {
	case "public":
		if op.Result.Decision == nil || len(op.Result.Decision.Value) == 0 {
			tb.Fatal("successful public result has no official output")
		}
		raw = op.Result.Decision.Value
		representation = "public_decision_value"
	case "source":
		raw = w.sourceCanonical(tb, op.Value)
		representation = "source_canonical"
	case "typed":
		raw = encoded(tb, op.Value)
		representation = "typed_json_marshal"
	}
	return outputFact{Operation: index, Representation: representation, Bytes: len(raw), SHA256: digest(raw)}
}

type measurements struct {
	ExtensionContract string         `json:"extension_contract"`
	Scenario          string         `json:"scenario"`
	Shape             string         `json:"shape"`
	TargetBytes       int            `json:"target_bytes"`
	CanonicalBytes    []int          `json:"canonical_bytes"`
	CanonicalIDs      []string       `json:"canonical_ids"`
	RSSStart          uint64         `json:"rss_start_bytes"`
	RSSEnd            uint64         `json:"rss_end_bytes"`
	RSSSampledMax     uint64         `json:"rss_sampled_max_bytes"`
	RSSSamples        int            `json:"rss_samples"`
	StateBefore       any            `json:"state_before"`
	StatePeak         any            `json:"state_peak"`
	StateAfter        any            `json:"state_after"`
	Layer             string         `json:"layer"`
	Members           int            `json:"members"`
	MaxMemoryBytes    uint64         `json:"max_memory_bytes"`
	FixtureSHA256     []string       `json:"fixture_sha256"`
	HeaderSHA256      string         `json:"header_sha256"`
	CanonicalSHA256   string         `json:"canonical_sha256,omitempty"`
	ResponseBytes     []int          `json:"response_bytes"`
	Transactions      int            `json:"transactions"`
	Operations        int            `json:"operations"`
	Success           int            `json:"success"`
	Conflict          int            `json:"conflict"`
	ResourceRejection int            `json:"resource_rejection"`
	OtherError        int            `json:"other_error"`
	ElapsedNS         int64          `json:"elapsed_ns"`
	CallReturnNS      int64          `json:"call_return_ns"`
	UserCPUUS         int64          `json:"user_cpu_us"`
	SystemCPUUS       int64          `json:"system_cpu_us"`
	TotalAlloc        uint64         `json:"total_alloc_bytes"`
	Mallocs           uint64         `json:"mallocs"`
	GCs               uint32         `json:"gcs"`
	GCPauseNS         uint64         `json:"gc_pause_ns"`
	HeapStart         uint64         `json:"heap_start_bytes"`
	HeapEnd           uint64         `json:"heap_end_bytes"`
	HeapPeak          uint64         `json:"heap_peak_bytes"`
	HeapInusePeak     uint64         `json:"heap_inuse_peak_bytes"`
	Samples           int            `json:"heap_samples"`
	GCLiveStart       uint64         `json:"gc_live_start_bytes"`
	GCLiveEnd         uint64         `json:"gc_live_end_bytes"`
	GCLiveSampledMax  uint64         `json:"gc_live_sampled_max_bytes"`
	GCLiveSamples     int            `json:"gc_live_samples"`
	Outputs           []outputFact   `json:"outputs"`
	Decisions         []decisionFact `json:"decisions"`
	ProviderBefore    *serverStats   `json:"provider_before,omitempty"`
	ProviderAfter     *serverStats   `json:"provider_after,omitempty"`
	Notes             []string       `json:"notes"`
}

func cpuUsage() syscall.Rusage {
	var usage syscall.Rusage
	if err := syscall.Getrusage(syscall.RUSAGE_SELF, &usage); err != nil {
		panic(err)
	}
	return usage
}
func microseconds(t syscall.Timeval) int64 { return t.Sec*1_000_000 + t.Usec }

func readGCLive(samples []metrics.Sample) uint64 {
	metrics.Read(samples)
	return samples[0].Value.Uint64()
}

// readRSS samples only this process; provider child storage is excluded.
// Linux statm resident pages are not a physical-memory or exact-peak bound.
func readRSS() uint64 {
	raw, err := os.ReadFile("/proc/self/statm")
	if err != nil {
		return 0
	}
	fields := strings.Fields(string(raw))
	if len(fields) < 2 {
		return 0
	}
	pages, err := strconv.ParseUint(fields[1], 10, 64)
	if err != nil {
		return 0
	}
	return pages * uint64(os.Getpagesize())
}

func TestPipelineMeasuredScenario(t *testing.T) {
	if os.Getenv("ETHGUARD_RESPONSE_MEASURE") != "1" {
		t.Skip("explicit measurement only")
	}
	s := selected(t)
	w := prepare(t, s)
	m := measurements{ExtensionContract: s.ExtensionContract, Scenario: s.Scenario, Shape: s.Shape, TargetBytes: s.Bytes, CanonicalBytes: w.f.CanonicalBytes, CanonicalIDs: w.f.CanonicalSHA256, Layer: s.Layer, Members: s.Members, FixtureSHA256: w.f.SHA256, HeaderSHA256: w.f.HeaderSHA256, ResponseBytes: w.f.ResponseBytes, Transactions: w.f.Transactions, Notes: []string{"zero observational budget; no calibrated physical bound", "setup and one warmup excluded", "sampled peaks may miss short transients", "CPU measures this process only; provider child excluded", "public interval includes retirement and 1ms lifecycle status polling"}}
	m.Notes = append(m.Notes,
		"gc_live_* reads /gc/heap/live:bytes, the most recent completed GC's live estimate; it is not instantaneous HeapAlloc or an exact live peak",
		"gc_live_sampled_max includes start/end points and timer samples; gc_live_samples counts timer samples only; no forced GC inside the measured window",
		"CPU and allocation deltas include in-process Heap/RSS/status sampling and runtime overhead",
		"retained results stay live through output checks; capture/audit off, no subscription queue, no forced GC during measurement",
		"RSS is self /proc/statm sampling; zero indicates unavailable, timer sampling can miss transients",
		"public majority uses actual early stop; completed/supported source counts are recorded, never assumed N3",
		"successful output encoding and SHA256 checks are excluded from CPU/allocation/elapsed and begin after the RSS END marker",
	)
	if w.canonical != nil {
		m.CanonicalSHA256 = digest(w.canonical)
	}
	if s.Layer == "source" {
		m.Notes = append(m.Notes, "single-source object owner only; read extension extraction is measured in public layer")
	}
	if s.Layer == "typed" {
		m.Notes = append(m.Notes, "admitted canonical input built before measurement; unknown members excluded by official projection")
	}
	if s.Scenario == "candidates" || s.Scenario == "overlap-candidates" {
		m.Notes = append(m.Notes, "official size declaration differs; same header/hash and physical signed transactions")
	}
	if s.Layer == "public" {
		m.ProviderBefore = &serverStats{}
		w.p.control("/__stats", m.ProviderBefore)
		if strings.HasPrefix(s.Scenario, "overlap") {
			w.p.control("/__arm", nil)
		}
	}
	liveBoundary := []metrics.Sample{{Name: "/gc/heap/live:bytes"}}
	liveSampler := []metrics.Sample{{Name: "/gc/heap/live:bytes"}}
	readGCLive(liveBoundary)
	readGCLive(liveSampler)
	runtime.GC()
	runtime.GC()
	debug.FreeOSMemory()
	var before, after runtime.MemStats
	startSample := make(chan struct{})
	stopSample := make(chan struct{})
	doneSample := make(chan struct{})
	readySample := make(chan struct{})
	var peak, peakInuse, livePeak, rssPeak uint64
	rssSamples := 0
	var maxWork, maxRoots uint64
	var peakState any
	samples := 0
	go func() {
		ticker := time.NewTicker(time.Millisecond)
		defer ticker.Stop()
		close(readySample)
		<-startSample
		for {
			select {
			case <-ticker.C:
				var stats runtime.MemStats
				runtime.ReadMemStats(&stats)
				live := readGCLive(liveSampler)
				rss := readRSS()
				if rss != 0 {
					rssSamples++
					rssPeak = max(rssPeak, rss)
				}
				if w.c != nil {
					state := w.c.Status().Memory
					active := uint64(state.InFlightLight + state.InFlightHeavy + state.ActiveSyncWrites)
					waiting := uint64(state.WaitingCalls + state.ActiveSubscriptions)
					if active > maxWork || waiting > maxRoots {
						maxWork, maxRoots = max(maxWork, active), max(maxRoots, waiting)
						peakState = state
					}
				}
				samples++
				livePeak = max(livePeak, live)
				if stats.HeapAlloc > peak {
					peak = stats.HeapAlloc
				}
				if stats.HeapInuse > peakInuse {
					peakInuse = stats.HeapInuse
				}
			case <-stopSample:
				close(doneSample)
				return
			}
		}
	}()
	<-readySample
	// Markers let the parent sample /proc/PID/status only within this window.
	fmt.Printf("RESPONSE_MEASURE_BEGIN %d\n", os.Getpid())
	m.RSSStart = readRSS()
	if w.c != nil {
		m.StateBefore = w.c.Status().Memory
	}
	m.GCLiveStart = readGCLive(liveBoundary)
	runtime.ReadMemStats(&before)
	startCPU := cpuUsage()
	start := time.Now()
	close(startSample)
	results := w.run(t.Context())
	m.CallReturnNS = time.Since(start).Nanoseconds()
	w.waitRetired(t)
	elapsed := time.Since(start)
	endCPU := cpuUsage()
	runtime.ReadMemStats(&after)
	m.GCLiveEnd = readGCLive(liveBoundary)
	m.RSSEnd = readRSS()
	if w.c != nil {
		m.StateAfter = w.c.Status().Memory
	}
	close(stopSample)
	<-doneSample
	fmt.Printf("RESPONSE_MEASURE_END %d\n", os.Getpid())
	m.ElapsedNS = elapsed.Nanoseconds()
	m.UserCPUUS = microseconds(endCPU.Utime) - microseconds(startCPU.Utime)
	m.SystemCPUUS = microseconds(endCPU.Stime) - microseconds(startCPU.Stime)
	m.TotalAlloc = after.TotalAlloc - before.TotalAlloc
	m.Mallocs = after.Mallocs - before.Mallocs
	m.GCs = after.NumGC - before.NumGC
	m.GCPauseNS = after.PauseTotalNs - before.PauseTotalNs
	m.HeapStart = before.HeapAlloc
	m.HeapEnd = after.HeapAlloc
	m.HeapPeak = max(peak, before.HeapAlloc, after.HeapAlloc)
	m.HeapInusePeak = max(peakInuse, before.HeapInuse, after.HeapInuse)
	m.Samples = samples
	m.GCLiveSampledMax = max(livePeak, m.GCLiveStart, m.GCLiveEnd)
	m.GCLiveSamples = samples
	m.RSSSampledMax, m.RSSSamples = max(rssPeak, m.RSSStart, m.RSSEnd), rssSamples
	m.StatePeak = peakState
	for index, op := range results {
		m.Operations++
		switch {
		case op.Err == nil:
			m.Success++
			m.Outputs = append(m.Outputs, w.output(t, index, op))
		case errors.Is(op.Err, rpc.ErrConflict):
			m.Conflict++
		case errors.Is(op.Err, rpc.ErrMemoryBudget):
			m.ResourceRejection++
		default:
			m.OtherError++
		}
		if d := op.Result.Decision; d != nil {
			fact := decisionFact{Status: d.Status.String(), OfficialBytes: len(d.Value)}
			for _, source := range d.Sources {
				fact.Sources = append(fact.Sources, sourceFact{ID: source.Source.ID, Relation: source.Relation.String(), Attempted: source.Attempted})
				if source.Attempted {
					fact.Attempted++
				}
				if source.Exchange.Progress == rpc.ExchangeCompleted {
					fact.Completed++
				}
				if source.Relation == rpc.VerdictSupported {
					fact.Supported++
				}
			}
			for _, source := range d.Support {
				fact.Support = append(fact.Support, source.ID)
			}
			if d.Extensions != nil {
				fact.ExtensionFields = len(d.Extensions.Fields)
				for _, field := range d.Extensions.Fields {
					fact.ExtensionValueBytes += len(field.Value)
					fact.ExtensionSourceReferences += len(field.Sources)
				}
			}
			m.Decisions = append(m.Decisions, fact)
		}
	}
	if s.Layer == "public" {
		w.p.waitIdle()
		m.ProviderAfter = &serverStats{}
		w.p.control("/__stats", m.ProviderAfter)
	}
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	fmt.Printf("RESPONSE_MEASURE_JSON %s\n", raw)
	for _, op := range results {
		w.check(t, op)
	}
	if strings.HasPrefix(s.Scenario, "overlap") && (m.ProviderAfter.MaxActive < 2 || m.ProviderAfter.BarrierTimeouts != 0 || m.ProviderAfter.BarrierReleases < 1) {
		t.Fatalf("provider did not observe overlapping calls: %+v", m.ProviderAfter)
	}
	runtime.KeepAlive(results)
}

func BenchmarkPipelineScenario(b *testing.B) {
	s := selected(b)
	w := prepare(b, s)
	var held []operation
	b.ReportAllocs()
	b.SetBytes(int64(w.f.ResponseBytes[0]))
	b.ResetTimer()
	for range b.N {
		if strings.HasPrefix(s.Scenario, "overlap") {
			b.StopTimer()
			w.p.control("/__arm", nil)
			b.StartTimer()
		}
		held = w.run(b.Context())
		w.waitRetired(b)
	}
	b.StopTimer()
	if w.p != nil {
		w.p.waitIdle()
	}
	for _, op := range held {
		w.check(b, op)
	}
	runtime.KeepAlive(held)
}
