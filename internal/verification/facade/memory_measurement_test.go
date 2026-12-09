package ethguard_test

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/codermaybe/ethguard"
	"github.com/codermaybe/ethguard/ethapi"
	"github.com/codermaybe/ethguard/internal/verification/testkit/wstest"
	"github.com/codermaybe/ethguard/rpc"
)

const measurementPositiveLimit = uint64(64 << 30)
const measurementInterval = 2 * time.Millisecond

// Keep this explicit registry identical to scripts/memory-budget-measure.py.
var measurementCases = []string{
	"block-native-n1-k1-observe-same",
	"block-adapter-n3-k1-enforce-same",
	"block-native-n3-k2-enforce-distinct",
	"block-adapter-n5-k2-observe-distinct",
	"subscriptions-n3-observe",
	"subscriptions-n3-enforce",
	"http-n1-k4-observe-slow",
	"http-n3-k40-enforce-admission",
	"http-n5-k1-enforce-slow",
	"http-n5-k12-observe-cancel",
	"ws-n1-observe-fragmented",
	"ws-n1-enforce-fragmented",
	"ws-n1-observe-long-error",
	"ws-n1-enforce-long-error",
	"ws-n1-observe-long-path",
}

type measurementScenario struct {
	Core          *ethguard.Client
	FixtureSHA256 string
	Parameters    map[string]any
	Run           func(*measurementRecorder)
	Finish        func()
}

type measurementSample struct {
	ElapsedNanoseconds int64                 `json:"elapsed_nanoseconds"`
	Checkpoint         string                `json:"checkpoint,omitempty"`
	HeapAlloc          uint64                `json:"heap_alloc"`
	HeapInuse          uint64                `json:"heap_inuse"`
	RSS                uint64                `json:"rss"`
	Memory             ethguard.MemoryStatus `json:"memory"`
}

type measurementOperation struct {
	DurationNanoseconds int64  `json:"duration_nanoseconds"`
	Outcome             string `json:"outcome"`
}

type measurementRecorder struct {
	mu         sync.Mutex
	core       *ethguard.Client
	start      time.Time
	samples    []measurementSample
	operations []measurementOperation
	rssError   string
}

func (r *measurementRecorder) Record(duration time.Duration, err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.operations = append(r.operations, measurementOperation{int64(duration), measurementOutcome(err)})
}

func measurementOutcome(err error) string {
	var protocol rpc.ProtocolError
	switch {
	case err == nil:
		return "success"
	case errors.Is(err, context.Canceled):
		return "canceled"
	case errors.Is(err, context.DeadlineExceeded):
		return "deadline"
	case errors.Is(err, rpc.ErrMemoryBudget):
		return "resource-rejection"
	case errors.Is(err, ethguard.ErrConflict):
		return "conflict"
	case errors.Is(err, ethguard.ErrInsufficientSupport):
		return "insufficient-support"
	case errors.As(err, &protocol):
		return "protocol-error"
	default:
		return "other-error"
	}
}

func (r *measurementRecorder) Checkpoint(name string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var mem runtime.MemStats
	runtime.ReadMemStats(&mem)
	rss, err := measurementRSS()
	if err != nil && r.rssError == "" {
		r.rssError = err.Error()
	}
	r.samples = append(r.samples, measurementSample{
		ElapsedNanoseconds: time.Since(r.start).Nanoseconds(), Checkpoint: name,
		HeapAlloc: mem.HeapAlloc, HeapInuse: mem.HeapInuse, RSS: rss, Memory: r.core.Status().Memory,
	})
}

func measurementRSS() (uint64, error) {
	if runtime.GOOS != "linux" {
		return 0, errors.New("RSS sampler requires Linux /proc/self/statm")
	}
	body, err := os.ReadFile("/proc/self/statm")
	if err != nil {
		return 0, err
	}
	fields := strings.Fields(string(body))
	if len(fields) < 2 {
		return 0, errors.New("invalid /proc/self/statm")
	}
	pages, err := strconv.ParseUint(fields[1], 10, 64)
	return pages * uint64(os.Getpagesize()), err
}

func measurementFixtureHash(parts ...[]byte) string {
	h := sha256.New()
	for _, part := range parts {
		var size [8]byte
		binary.BigEndian.PutUint64(size[:], uint64(len(part)))
		_, _ = h.Write(size[:])
		_, _ = h.Write(part)
	}
	return hex.EncodeToString(h.Sum(nil))
}

// This test is an opt-in experiment, never part of an ordinary unit-test run.
// Each selected case must run in its own process, as the Python runner does.
func TestMemoryMeasurement(t *testing.T) {
	name := os.Getenv("ETHGUARD_MEMORY_CASE")
	if name == "" {
		t.Skip("use scripts/memory-budget-measure.py for isolated measurement")
	}
	if !slices.Contains(measurementCases, name) {
		t.Fatalf("unknown measurement case %q", name)
	}
	if runtime.GOMAXPROCS(0) != 2 || os.Getenv("GOGC") != "100" || os.Getenv("GOMEMLIMIT") != "off" {
		t.Fatal("measurement requires GOMAXPROCS=2 GOGC=100 GOMEMLIMIT=off")
	}
	scenario, ok := objectMeasurementScenario(t, name)
	if !ok {
		scenario = transportMeasurementScenario(t, name)
	}
	if scenario.Core == nil || len(scenario.FixtureSHA256) != 64 || scenario.Run == nil || scenario.Finish == nil {
		t.Fatal("incomplete measurement scenario")
	}
	runtime.GC()
	recorder := &measurementRecorder{core: scenario.Core, start: time.Now(), samples: make([]measurementSample, 0, 4096)}
	recorder.Checkpoint("baseline")
	stop, stopped := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(stopped)
		ticker := time.NewTicker(measurementInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				recorder.Checkpoint("")
			case <-stop:
				return
			}
		}
	}()
	// Even a fixture assertion failure retains the samples and outcome record.
	defer func() {
		close(stop)
		<-stopped
		recorder.Checkpoint("final")
		recorder.write(t, name, scenario)
	}()
	defer func() {
		scenario.Finish()
		recorder.Checkpoint("finish-returned")
		measurementWait(t, "actual memory retirement", 10*time.Second, func() bool {
			return measurementRetired(scenario.Core.Status().Memory)
		})
		recorder.Checkpoint("retired")
	}()
	scenario.Run(recorder)
}

func measurementRetired(m ethguard.MemoryStatus) bool {
	return m.Closed && m.ActiveBytes == 0 && m.ResidentBytes == 0 && m.EvidenceActiveBytes == 0 &&
		m.ObservedRoots == 0 && m.ActiveWorkItems == 0 && m.ResidentOwners == 0 && m.EvidenceOwners == 0 &&
		m.LocalActivities == 0 && m.Entries == 0 && m.Waiters == 0
}

func measurementWait(t *testing.T, what string, timeout time.Duration, ready func() bool) {
	t.Helper()
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	tick := time.NewTicker(time.Millisecond)
	defer tick.Stop()
	for !ready() {
		select {
		case <-tick.C:
		case <-deadline.C:
			t.Fatalf("timed out waiting for %s", what)
		}
	}
}

func (r *measurementRecorder) write(t *testing.T, name string, scenario measurementScenario) {
	t.Helper()
	counts := make(map[string]int)
	durations := make([]int64, 0, len(r.operations))
	for _, operation := range r.operations {
		counts[operation.Outcome]++
		durations = append(durations, operation.DurationNanoseconds)
	}
	slices.Sort(durations)
	var p95 int64
	if len(durations) != 0 {
		p95 = durations[(len(durations)*95+99)/100-1]
	}
	expected, ok := scenario.Parameters["expected_outcomes"].(map[string]int)
	if !ok {
		t.Error("scenario must declare expected_outcomes as map[string]int")
	} else {
		for category, count := range expected {
			if counts[category] != count {
				t.Errorf("%s outcomes: got %d want %d", category, counts[category], count)
			}
		}
		for category, count := range counts {
			if expected[category] != count {
				t.Errorf("unexpected %s outcomes: got %d want %d", category, count, expected[category])
			}
		}
	}
	var heapAlloc, heapInuse, rss uint64
	var intervalMin, intervalMax, intervalTotal int64
	for i, sample := range r.samples {
		heapAlloc, heapInuse, rss = max(heapAlloc, sample.HeapAlloc), max(heapInuse, sample.HeapInuse), max(rss, sample.RSS)
		if i != 0 {
			interval := sample.ElapsedNanoseconds - r.samples[i-1].ElapsedNanoseconds
			if i == 1 || interval < intervalMin {
				intervalMin = interval
			}
			intervalMax, intervalTotal = max(intervalMax, interval), intervalTotal+interval
		}
	}
	if r.rssError != "" {
		t.Errorf("RSS sampling unavailable: %s", r.rssError)
	}
	if memory := r.core.Status().Memory; memory.EverOverflow || memory.CurrentOverflow || memory.PeakTotalBytes < heapAlloc {
		t.Errorf("nominal coverage/overflow: peak=%d heap=%d currentOverflow=%t everOverflow=%t", memory.PeakTotalBytes, heapAlloc, memory.CurrentOverflow, memory.EverOverflow)
	}
	report := map[string]any{
		"schema_version": 1, "case": name, "passed": !t.Failed(),
		"fixture_sha256": scenario.FixtureSHA256, "parameters": scenario.Parameters,
		"go_version": runtime.Version(), "goos": runtime.GOOS, "goarch": runtime.GOARCH,
		"gomaxprocs": runtime.GOMAXPROCS(0), "gogc": os.Getenv("GOGC"), "gomemlimit": os.Getenv("GOMEMLIMIT"),
		"input_manifest_sha256":           os.Getenv("ETHGUARD_MEMORY_MANIFEST_SHA256"),
		"commit":                          os.Getenv("ETHGUARD_MEMORY_COMMIT"),
		"configured_interval_nanoseconds": int64(measurementInterval),
		"sample_count":                    len(r.samples), "actual_interval_min_nanoseconds": intervalMin,
		"actual_interval_max_nanoseconds":  intervalMax,
		"actual_interval_mean_nanoseconds": intervalTotal / int64(max(1, len(r.samples)-1)),
		"elapsed_nanoseconds":              time.Since(r.start).Nanoseconds(),
		"operations":                       r.operations, "outcomes": counts, "operation_count": len(r.operations),
		"p95_nanoseconds": p95, "p95_scope": "all recorded operations, descriptive only",
		"resource_rejection_rate": float64(counts["resource-rejection"]) / float64(max(1, len(r.operations))),
		"baseline":                r.samples[0], "final": r.samples[len(r.samples)-1],
		"heap_alloc_peak": heapAlloc, "heap_inuse_peak": heapInuse, "rss_peak": rss,
		"samples": r.samples,
		"scope":   "whole process includes retained fixtures, in-process servers, consumers and sampler; nominal ledger is not a heap/RSS bound; sampling can miss short peaks",
	}
	path := os.Getenv("ETHGUARD_MEMORY_OUTPUT")
	if path == "" {
		t.Error("ETHGUARD_MEMORY_OUTPUT is required")
		return
	}
	body, err := json.MarshalIndent(report, "", "  ")
	if err == nil {
		err = os.MkdirAll(filepath.Dir(path), 0750)
	}
	if err == nil {
		err = os.WriteFile(path, append(body, '\n'), 0600)
	}
	if err != nil {
		t.Errorf("write measurement report: %v", err)
	}
}

func transportMeasurementScenario(t *testing.T, name string) measurementScenario {
	t.Helper()
	if name == "http-n3-k40-enforce-admission" {
		return admissionMeasurementScenario(t)
	}
	if strings.HasPrefix(name, "http-") {
		return slowHTTPMeasurementScenario(t, name)
	}
	return websocketMeasurementScenario(t, name)
}

func measurementOpen(t *testing.T, endpoints []string, capacity uint64) *ethguard.Client {
	t.Helper()
	core, err := ethguard.Open(ethguard.Config{Endpoints: endpoints, MaxMemoryBytes: capacity})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(core.Close)
	return core
}

type measurementHTTPFleet struct {
	servers []*httptest.Server
	active  atomic.Int32
}

func newMeasurementHTTPFleet(t *testing.T, n int, reply func(http.ResponseWriter, *http.Request, string, json.RawMessage)) *measurementHTTPFleet {
	t.Helper()
	fleet := new(measurementHTTPFleet)
	for range n {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			fleet.active.Add(1)
			defer fleet.active.Add(-1)
			var request struct {
				ID     json.RawMessage `json:"id"`
				Method string          `json:"method"`
			}
			if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
				t.Errorf("HTTP fixture request: %v", err)
				return
			}
			reply(w, r, request.Method, request.ID)
		}))
		fleet.servers = append(fleet.servers, server)
		t.Cleanup(server.Close)
	}
	return fleet
}

func (f *measurementHTTPFleet) endpoints() []string {
	endpoints := make([]string, len(f.servers))
	for i, server := range f.servers {
		endpoints[i] = server.URL
	}
	return endpoints
}

func (f *measurementHTTPFleet) finish(t *testing.T, core *ethguard.Client) {
	core.Close()
	for _, server := range f.servers {
		server.CloseClientConnections()
		server.Close()
	}
	measurementWait(t, "HTTP handlers", 5*time.Second, func() bool { return f.active.Load() == 0 })
}

func slowHTTPMeasurementScenario(t *testing.T, name string) measurementScenario {
	n, k, capacity, cancelCount := 1, 4, uint64(0), 0
	if name == "http-n5-k1-enforce-slow" {
		n, k, capacity = 5, 1, measurementPositiveLimit
	} else if name == "http-n5-k12-observe-cancel" {
		n, k, cancelCount = 5, 12, 8
	} else if name != "http-n1-k4-observe-slow" {
		t.Fatalf("unknown HTTP measurement %q", name)
	}
	fixture := []byte(`"0x1"`)
	fleet := newMeasurementHTTPFleet(t, n, func(w http.ResponseWriter, r *http.Request, method string, id json.RawMessage) {
		if method != "eth_chainId" {
			t.Errorf("unexpected HTTP method %q", method)
			return
		}
		_, _ = fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":`, id)
		w.(http.Flusher).Flush()
		timer := time.NewTimer(120 * time.Millisecond)
		defer timer.Stop()
		select {
		case <-timer.C:
			_, _ = w.Write(fixture)
			_, _ = w.Write([]byte("}"))
		case <-r.Context().Done():
		}
	})
	core := measurementOpen(t, fleet.endpoints(), capacity)
	expected := map[string]int{"success": k - cancelCount}
	if cancelCount != 0 {
		expected["canceled"] = cancelCount
	}
	return measurementScenario{
		Core: core, FixtureSHA256: measurementFixtureHash(fixture),
		Parameters: map[string]any{"n": n, "k": k, "total": k, "load": "one simultaneous bounded burst", "capacity_bytes": capacity,
			"body_delay_ms": 120, "canceled_calls": cancelCount, "expected_outcomes": expected},
		Run: func(rec *measurementRecorder) {
			var workers sync.WaitGroup
			start := make(chan struct{})
			for i := range k {
				workers.Go(func() {
					<-start
					ctx, cancel := context.WithCancel(t.Context())
					defer cancel()
					var timer *time.Timer
					if i < cancelCount {
						timer = time.AfterFunc(35*time.Millisecond, cancel)
						defer timer.Stop()
					}
					began := time.Now()
					value, _, err := core.ChainID(ctx)
					rec.Record(time.Since(began), err)
					if i < cancelCount {
						if !errors.Is(err, context.Canceled) {
							t.Errorf("canceled HTTP operation: %v", err)
						}
					} else if err != nil || value == nil || value.Uint64() != 1 {
						t.Errorf("HTTP success: value=%v err=%v", value, err)
					}
				})
			}
			close(start)
			workers.Wait()
			rec.Checkpoint("calls-returned")
		},
		Finish: func() { fleet.finish(t, core) },
	}
}

func admissionMeasurementScenario(t *testing.T) measurementScenario {
	var gated atomic.Bool
	release := make(chan struct{})
	var releaseOnce sync.Once
	unblock := func() { releaseOnce.Do(func() { close(release) }) }
	t.Cleanup(unblock)
	chain, code := []byte(`"0x1"`), []byte(`"0x00"`)
	fleet := newMeasurementHTTPFleet(t, 3, func(w http.ResponseWriter, r *http.Request, method string, id json.RawMessage) {
		body := chain
		if method == "eth_getCode" {
			body = code
		} else if method != "eth_chainId" {
			t.Errorf("unexpected admission method %q", method)
			return
		}
		_, _ = fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":`, id)
		w.(http.Flusher).Flush()
		if gated.Load() {
			select {
			case <-release:
			case <-r.Context().Done():
				return
			}
		}
		_, _ = w.Write(body)
		_, _ = w.Write([]byte("}"))
	})
	probe := measurementOpen(t, fleet.endpoints(), measurementPositiveLimit)
	if _, _, err := probe.ChainID(t.Context()); err != nil {
		t.Fatal(err)
	}
	small := probe.Status().Memory.PeakActiveBytes
	address := ethapi.Address("0x" + strings.Repeat("0", 40))
	if _, _, err := probe.PendingCodeAt(t.Context(), address); err != nil {
		t.Fatal(err)
	}
	dynamic := probe.Status().Memory.PeakActiveBytes
	if small == 0 || dynamic <= small {
		t.Fatalf("public probe class amounts small=%d dynamic=%d", small, dynamic)
	}
	base := probe.Status().Memory.TotalBytes
	probe.Close()
	measurementWait(t, "probe retirement", 5*time.Second, func() bool { return measurementRetired(probe.Status().Memory) })
	capacity := base + small + dynamic
	core := measurementOpen(t, fleet.endpoints(), capacity)
	gated.Store(true)
	return measurementScenario{
		Core: core, FixtureSHA256: measurementFixtureHash(chain, code),
		Parameters: map[string]any{"n": 3, "k": 40, "total": 40, "load": "staged burst: 4 fast active, 28 ordinary queued, 8 ordinary rejected",
			"capacity_bytes": capacity, "public_probe_small_bytes": small, "public_probe_dynamic_bytes": dynamic,
			"code_reference":           "pending source-local selection; no corroborated historical reference",
			"public_probe_fixed_bytes": base, "expected_queue_peak": 28,
			"queue_rejection_note": "default same-class entry limit is checked before queue admission",
			"expected_outcomes":    map[string]int{"success": 32, "resource-rejection": 8}},
		Run: func(rec *measurementRecorder) {
			var accepted, rejected sync.WaitGroup
			defer func() {
				unblock()
				accepted.Wait()
				rejected.Wait()
			}()
			for range 4 {
				accepted.Go(func() {
					began := time.Now()
					value, _, err := core.ChainID(t.Context())
					rec.Record(time.Since(began), err)
					if err != nil || value == nil || value.Uint64() != 1 {
						t.Errorf("fast holder: %v %v", value, err)
					}
				})
			}
			measurementWait(t, "four fast roots", 5*time.Second, func() bool {
				m := core.Status().Memory
				return m.Entries == 4 && m.ActiveBytes == 4*small
			})
			for range 28 {
				accepted.Go(func() {
					began := time.Now()
					value, call, err := core.PendingCodeAt(t.Context(), address)
					rec.Record(time.Since(began), err)
					if err != nil || len(value) != 1 || value[0] != 0 || call.Decision == nil || call.Decision.Status == rpc.Corroborated {
						t.Errorf("waiter did not complete real business: %x %v", value, err)
					}
				})
			}
			measurementWait(t, "twenty-eight ordinary waiters", 500*time.Millisecond, func() bool {
				m := core.Status().Memory
				return m.Waiters == 28 && m.Entries == 32
			})
			rec.Checkpoint("queue-at-effective-limit")
			for range 8 {
				rejected.Go(func() {
					began := time.Now()
					_, _, err := core.PendingCodeAt(t.Context(), address)
					rec.Record(time.Since(began), err)
					if !errors.Is(err, rpc.ErrMemoryBudget) {
						t.Errorf("full entry accepted: %v", err)
					}
				})
			}
			rejected.Wait()
			rec.Checkpoint("entries-rejected")
			unblock()
			accepted.Wait()
			m := core.Status().Memory
			if m.WaitCount != 28 || m.PeakWaiters != 28 || m.WaitNanosecondsTotal == 0 || m.WaitNanosecondsMax == 0 || m.RejectedEntries != 8 || m.RejectedQueue != 0 || m.RejectedWaitTimeout != 0 {
				t.Errorf("admission experiment did not meet staged contract: %+v", m)
			}
			rec.Checkpoint("waiters-completed")
		},
		Finish: func() { unblock(); fleet.finish(t, core) },
	}
}

func websocketMeasurementScenario(t *testing.T, name string) measurementScenario {
	capacity := uint64(0)
	if strings.Contains(name, "-enforce-") {
		capacity = measurementPositiveLimit
	}
	fragmented := strings.HasSuffix(name, "-fragmented")
	longError := strings.HasSuffix(name, "-long-error")
	longPath := strings.HasSuffix(name, "-long-path")
	if !fragmented && !longError && !longPath {
		t.Fatalf("unknown WebSocket measurement %q", name)
	}
	var result, protocolError []byte
	var method string
	expected := map[string]int{"success": 3}
	switch {
	case fragmented:
		method = "eth_getCode"
		result = []byte(`"0x` + strings.Repeat("ab", 128<<10) + `"`)
	case longError:
		method = "eth_chainId"
		protocolError = []byte(`{"code":-32000,"message":"measurement rejection","data":"` + strings.Repeat("x", 256<<10) + `"}`)
		expected = map[string]int{"other-error": 3}
		if capacity != 0 {
			expected = map[string]int{"resource-rejection": 3}
		}
	case longPath:
		method = "eth_feeHistory"
		result = []byte(`{"oldestBlock":"0x1","baseFeePerGas":["0x1","0x2"],"gasUsedRatio":[0.5],"` + strings.Repeat("p", 16<<10) + `":1}`)
	}
	var active atomic.Int32
	var connections sync.Map
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hijacker, ok := w.(http.Hijacker)
		if !ok {
			t.Error("WebSocket fixture cannot hijack")
			return
		}
		conn, rw, err := hijacker.Hijack()
		if err != nil {
			t.Errorf("WebSocket fixture hijack: %v", err)
			return
		}
		active.Add(1)
		connections.Store(conn, struct{}{})
		defer active.Add(-1)
		defer connections.Delete(conn)
		defer func() { _ = conn.Close() }()
		_, err = fmt.Fprintf(rw, "HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: %s\r\n\r\n", wstest.Accept(r.Header.Get("Sec-WebSocket-Key")))
		if err != nil || rw.Flush() != nil {
			return
		}
		reader := wstest.NewFrameReader(rw.Reader, 1<<20)
		for {
			opcode, body, err := reader.ReadMessage()
			if err != nil || opcode == 8 {
				return
			}
			if opcode == 9 {
				if _, err := conn.Write(wstest.ServerFrame(true, 10, body)); err != nil {
					return
				}
				continue
			}
			var request struct {
				ID     json.RawMessage `json:"id"`
				Method string          `json:"method"`
			}
			if err := json.Unmarshal(body, &request); err != nil {
				t.Errorf("WebSocket fixture request: %v", err)
				return
			}
			if request.Method != method {
				t.Errorf("WebSocket fixture method %q, want %q", request.Method, method)
				return
			}
			field, answer := "result", result
			if longError {
				field, answer = "error", protocolError
			}
			response := []byte(fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"%s":%s}`, request.ID, field, answer))
			if !fragmented {
				if _, err := conn.Write(wstest.ServerFrame(true, 1, response)); err != nil {
					return
				}
				continue
			}
			for offset := 0; offset < len(response); offset += 16 << 10 {
				end, opcode := min(offset+(16<<10), len(response)), byte(0)
				if offset == 0 {
					opcode = 1
				}
				if _, err := conn.Write(wstest.ServerFrame(end == len(response), opcode, response[offset:end])); err != nil {
					return
				}
				time.Sleep(time.Millisecond) // Deliberate wire pacing, never a retirement test.
			}
		}
	}))
	t.Cleanup(server.Close)
	closeConnections := func() { connections.Range(func(key, _ any) bool { _ = key.(net.Conn).Close(); return true }) }
	t.Cleanup(closeConnections)
	core := measurementOpen(t, []string{"ws" + strings.TrimPrefix(server.URL, "http")}, capacity)
	parameters := map[string]any{"n": 1, "k": 1, "total": 3, "load": "closed loop", "capacity_bytes": capacity,
		"method": method, "result_bytes": len(result), "error_bytes": len(protocolError), "expected_outcomes": expected}
	if fragmented {
		parameters["fragment_bytes"], parameters["fragment_delay_ms"] = 16<<10, 1
		parameters["reference"] = "pending source-local selection; no corroborated historical reference"
	}
	if longError {
		parameters["provider_protocol_error"] = map[string]any{"code": -32000, "message": "measurement rejection", "data_bytes": 256 << 10, "raw_data_bytes": (256 << 10) + 2}
		parameters["api_result"] = "ErrNoValidResponse; provider protocol error retained in Decision.Sources[0].Answer.Cause"
		if capacity != 0 {
			parameters["api_result"] = "ErrMemoryBudget from the local method response cap"
		}
	}
	if longPath {
		parameters["provider_key_bytes"], parameters["captured_path_limit_bytes"] = 16<<10, 4<<10
		parameters["path_scope"] = "source-evidence top-level provider field, not official schema or full diagnostics"
		parameters["reference"] = "pending source-local selection; no corroborated historical reference"
	}
	return measurementScenario{
		Core: core, FixtureSHA256: measurementFixtureHash(result, protocolError), Parameters: parameters,
		Run: func(rec *measurementRecorder) {
			for range 3 {
				ctx := t.Context()
				if longPath {
					var err error
					ctx, err = ethguard.WithSourceEvidence(ctx, 1<<20)
					if err != nil {
						t.Fatal(err)
					}
				}
				began := time.Now()
				switch {
				case fragmented:
					value, call, err := core.PendingCodeAt(ctx, ethapi.Address("0x"+strings.Repeat("0", 40)))
					rec.Record(time.Since(began), err)
					if err != nil || len(value) != 128<<10 || value[0] != 0xab || value[len(value)-1] != 0xab || call.Decision == nil || call.Decision.Status == rpc.Corroborated {
						t.Fatalf("fragmented business value len=%d err=%v", len(value), err)
					}
				case longError:
					value, call, err := core.ChainID(ctx)
					rec.Record(time.Since(began), err)
					if capacity != 0 {
						if !errors.Is(err, rpc.ErrMemoryBudget) {
							t.Fatalf("long error did not hit controlled local cap: %v", err)
						}
					} else {
						if !errors.Is(err, ethguard.ErrNoValidResponse) || value != nil || call.Decision == nil || call.Decision.Status != rpc.Unknown || len(call.Decision.Sources) != 1 || len(call.Decision.Support) != 0 {
							t.Fatalf("long protocol error did not retain the ChainID no-valid-response contract: %v", err)
						}
						source := call.Decision.Sources[0]
						if !source.Attempted || source.Exchange.Progress != rpc.ExchangeCompleted || source.Exchange.Cause != nil || source.Answer.Kind != rpc.AnswerProtocolError {
							t.Fatalf("long protocol error source did not complete: %+v", source)
						}
						var protocol rpc.ProtocolError
						var data rpc.ErrorDataPresence
						if !errors.As(source.Answer.Cause, &protocol) || protocol.ErrorCode() != -32000 || protocol.Error() != "measurement rejection" || !errors.As(source.Answer.Cause, &data) {
							t.Fatalf("long error source lost protocol identity/data: %v", source.Answer.Cause)
						}
						body, present := data.ErrorDataJSON()
						if !present || len(body) != (256<<10)+2 || body[0] != '"' || body[len(body)-1] != '"' {
							t.Fatalf("long error data truncated: present=%v length=%d", present, len(body))
						}
						for i, b := range body[1 : len(body)-1] {
							if b != 'x' {
								t.Fatalf("long error data changed at byte %d", i)
							}
						}
					}
				case longPath:
					value, call, err := core.FeeHistory(ctx, 1, big.NewInt(-1), nil)
					rec.Record(time.Since(began), err)
					if err != nil || value == nil || len(value.GasUsedRatio) != 1 || call.Decision == nil || call.Decision.Status == rpc.Corroborated || call.SourceEvidence == nil || !call.SourceEvidence.Truncated {
						t.Fatalf("long provider path business/capture: %v %+v", err, call.SourceEvidence)
					}
					found := false
					for _, field := range call.SourceEvidence.Fields {
						if len(field.Path) > 4<<10 {
							t.Fatal("captured path exceeded its fixed limit")
						}
						found = found || field.Path == strings.Repeat("p", 4<<10)
					}
					if !found {
						t.Fatal("actual long provider path was not captured")
					}
				}
				rec.Checkpoint("call-completed")
			}
		},
		Finish: func() {
			core.Close()
			closeConnections()
			server.Close()
			measurementWait(t, "WebSocket peer workers", 5*time.Second, func() bool { return active.Load() == 0 })
		},
	}
}
