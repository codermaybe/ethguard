package rpcwire

import (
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

	"github.com/codermaybe/ethguard/rpc"
)

// The result is an Ethereum DATA-shaped string, not a block fixture. This
// isolates envelope validation, body ownership and terminal RawMessage decode.
func BenchmarkMemoryBudgetRPCWire(b *testing.B) {
	id := json.RawMessage(`7`)
	for _, size := range []int{64 << 10, 5 << 20} {
		result := append([]byte(`"0x`), bytes.Repeat([]byte{'a'}, size-4)...)
		result = append(result, '"')
		body := append([]byte(`{"jsonrpc":"2.0","id":7,"result":`), result...)
		body = append(body, '}')
		for _, stage := range []string{"CompleteCall", "CompleteCallDecode", "DecodeResponse"} {
			b.Run(fmt.Sprintf("bytes-%d/%s", size, stage), func(b *testing.B) {
				checked := CompleteCall(body, id, rpc.Exchange{Progress: rpc.ExchangeCompleted})
				if checked.Err() != nil || !bytes.Equal(checked.Answer.Result, result) {
					b.Fatalf("fixture envelope: %v", checked.Err())
				}
				checked = rpc.Response{} //nolint:wastedassign // Exclude the validation response from the input-only heap profile below.
				b.Logf("fixture result=%d envelope=%d sha256=%x", len(result), len(body), sha256.Sum256(body))
				var response rpc.Response
				var public *Response
				var target json.RawMessage
				memoryBudgetHeap(b, "inputs", body, result, id)
				b.SetBytes(int64(len(body)))
				b.ReportAllocs()
				b.ResetTimer()
				for range b.N {
					if stage == "DecodeResponse" {
						var err error
						public, err = DecodeResponse(body, id)
						if err != nil || public.Error != nil {
							b.Fatalf("decode: %v", err)
						}
						continue
					}
					response = CompleteCall(body, id, rpc.Exchange{Progress: rpc.ExchangeCompleted})
					if err := response.Err(); err != nil {
						b.Fatal(err)
					}
					if stage == "CompleteCallDecode" {
						// A fresh target per call: no caller-owned capacity reuse.
						target = nil
						if err := response.Decode(&target); err != nil {
							b.Fatal(err)
						}
					}
				}
				b.StopTimer()
				var got []byte
				switch stage {
				case "DecodeResponse":
					got = public.Result
				case "CompleteCallDecode":
					got = target
				default:
					got = response.Answer.Result
				}
				if !bytes.Equal(got, result) {
					b.Fatal("result mismatch")
				}
				memoryBudgetHeap(b, "retained", body, result, id, response, public, target)
				b.ReportMetric(float64(len(body)), "envelope-bytes/op")
				b.ReportMetric(float64(cap(got)), "result-cap-bytes/op")
				runtime.KeepAlive(got)
			})
		}
	}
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
