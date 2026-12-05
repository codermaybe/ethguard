package native

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"runtime/pprof"
	"strings"
	"testing"
)

// BenchmarkMemoryBudgetWSSReceive measures the actual native frame reader,
// including frame allocations, message growth and UTF-8 validation. Wire
// construction and the reusable connection reader are outside the timer.
// It deliberately excludes sockets, TLS, streamrpc demux and rpcwire decode;
// BenchmarkCallRoundTrip supplies the separate small loopback reference.
func BenchmarkMemoryBudgetWSSReceive(b *testing.B) {
	for _, size := range []int{64 << 10, 5 << 20} {
		prefix := []byte(`{"jsonrpc":"2.0","id":7,"result":"0x`)
		payload := append(prefix, bytes.Repeat([]byte{'a'}, size-len(prefix)-2)...)
		payload = append(payload, '"', '}')
		if len(payload) != size || !json.Valid(payload) {
			b.Fatal("invalid message fixture")
		}
		fragments := []int{size, 16 << 10}
		if size > 64<<10 {
			fragments = append(fragments, 64<<10)
		}
		for _, fragment := range fragments {
			b.Run(fmt.Sprintf("bytes-%d/fragment-%d", size, fragment), func(b *testing.B) {
				memoryBudgetReceiveCase(b, payload, fragment)
			})
		}
	}
}
func memoryBudgetReceiveCase(b *testing.B, payload []byte, fragment int) {
	var wire []byte
	frames := 0
	for at := 0; at < len(payload); at += fragment {
		end := min(at+fragment, len(payload))
		opcode := byte(opContinuation)
		if at == 0 {
			opcode = opText
		}
		wire = append(wire, rawServerFrame(end == len(payload), opcode, payload[at:end])...)
		frames++
	}
	input := bytes.NewReader(wire)
	buffer := bufio.NewReaderSize(input, 4096)
	reader := newFrameReader(buffer, clientSide, int64(len(payload)))
	read := func() ([]byte, error) {
		input.Reset(wire)
		buffer.Reset(input)
		reader.err = nil
		opcode, data, err := reader.readMessage(nil)
		if err == nil && opcode != opText {
			b.Fatalf("opcode=%d", opcode)
		}
		return data, err
	}
	checked, err := read()
	if err != nil || !bytes.Equal(checked, payload) {
		b.Fatalf("fixture: %v", err)
	}
	checked = nil //nolint:ineffassign,wastedassign // Exclude the validation output from the input-only heap profile below.
	b.Logf("fixture payload=%d wire=%d frames=%d fragment=%d sha256=%x", len(payload), len(wire), frames, fragment, sha256.Sum256(wire))
	var output []byte
	memoryBudgetHeap(b, "inputs", payload, wire, input, buffer, reader)
	b.SetBytes(int64(len(payload)))
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		output, err = read()
		if err != nil {
			b.Fatal(err)
		}
	}
	b.StopTimer()
	if !bytes.Equal(output, payload) {
		b.Fatal("assembled message mismatch")
	}
	memoryBudgetHeap(b, "retained", payload, wire, input, buffer, reader, output)
	b.ReportMetric(float64(len(payload)), "message-bytes/op")
	b.ReportMetric(float64(len(wire)), "wire-bytes/op")
	b.ReportMetric(float64(frames), "frames/op")
	b.ReportMetric(float64(cap(output)), "message-cap-bytes/op")
	runtime.KeepAlive(output)
}

// MEMORY_BUDGET_HEAP_DIR is a test-harness switch, not Client configuration.
// Use only with -benchtime=1x -count=1, in a separate profiling invocation.
// Two explicit GCs intentionally remove temporary garbage and drain pools.
// These are retained-heap checkpoints, never the transient maximum or RSS.
func memoryBudgetHeap(b *testing.B, stage string, keep ...any) {
	b.Helper()
	dir := os.Getenv("MEMORY_BUDGET_HEAP_DIR")
	if dir == "" {
		return
	}
	if err := os.MkdirAll(dir, 0755); err != nil {
		b.Fatal(err)
	}
	runtime.GC()
	runtime.GC()
	var stats runtime.MemStats
	runtime.ReadMemStats(&stats)
	name := strings.NewReplacer("/", "_", "\\", "_", ":", "_").Replace(b.Name()) + "-" + stage
	file, err := os.Create(filepath.Join(dir, name+".pprof"))
	if err != nil {
		b.Fatal(err)
	}
	if err := pprof.WriteHeapProfile(file); err != nil {
		_ = file.Close()
		b.Fatal(err)
	}
	if err := file.Close(); err != nil {
		b.Fatal(err)
	}
	b.Logf("heap-checkpoint=%s HeapAlloc=%d HeapInuse=%d HeapSys=%d NumGC=%d MemProfileRate=%d", name, stats.HeapAlloc, stats.HeapInuse, stats.HeapSys, stats.NumGC, runtime.MemProfileRate)
	runtime.KeepAlive(keep)
}
