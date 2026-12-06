package block

// Step 0 benchmarks for the frozen 3853cbe production tree. These fixtures
// exercise admission and allocation; they are not captured Ethereum blocks.
import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"runtime"
	"runtime/pprof"
	"strings"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/trie"

	"github.com/codermaybe/ethguard/internal/jsonsafe"
	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/internal/rpccall/fieldprojection"
	"github.com/codermaybe/ethguard/rpc"
)

// memoryBudgetBlock builds signed, distinct transactions, a matching trie and
// header, and exact-size JSON. Most bytes are signed transaction input, not
// unknown padding. One provider extension fills the remaining space. Salt
// changes the header timestamp and all containing-block declarations together.
func memoryBudgetBlock(tb testing.TB, size, salt int) (json.RawMessage, rpc.Request, json.RawMessage) {
	tb.Helper()
	count := 4
	if size >= 1<<20 {
		count = 64
	}
	data := bytes.Repeat([]byte{0xab}, (size-size/16)/(2*count)-1024)
	key, err := crypto.HexToECDSA("deadbeefdeadbeefdeadbeefdeadbeefdeadbeefdeadbeefdeadbeefdeadbeef")
	if err != nil {
		tb.Fatal(err)
	}
	to := common.HexToAddress("0xbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb")
	txs := make(types.Transactions, count)
	gas := uint64(21000 + 16*len(data))
	for i := range txs {
		txs[i], err = types.SignTx(types.NewTransaction(uint64(i), to, big.NewInt(1), gas, big.NewInt(1), data), types.NewEIP155Signer(big.NewInt(1)), key)
		if err != nil {
			tb.Fatal(err)
		}
	}
	head := &types.Header{
		UncleHash: types.EmptyUncleHash, TxHash: types.DeriveSha(txs, trie.NewStackTrie(nil)),
		Difficulty: big.NewInt(1), Number: big.NewInt(8), Time: uint64(12 + salt),
		GasLimit: 100000000, GasUsed: uint64(count) * gas,
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(marshalBlockBenchmarkValue(tb, head), &fields); err != nil {
		tb.Fatal(err)
	}
	rows := make([]json.RawMessage, count)
	for i, tx := range txs {
		var row map[string]json.RawMessage
		if err := json.Unmarshal(marshalBlockBenchmarkValue(tb, tx), &row); err != nil {
			tb.Fatal(err)
		}
		// Geth emits these as null for legacy transactions. They belong to
		// other branches; this fixture reserves unknown data for its one
		// explicit benchmarkExtension member.
		delete(row, "maxFeePerGas")
		delete(row, "maxPriorityFeePerGas")
		row["from"] = marshalBlockBenchmarkValue(tb, crypto.PubkeyToAddress(key.PublicKey).Hex())
		row["blockHash"] = marshalBlockBenchmarkValue(tb, head.Hash().Hex())
		row["blockNumber"] = json.RawMessage(`"0x8"`)
		row["blockTimestamp"] = marshalBlockBenchmarkValue(tb, fmt.Sprintf("0x%x", head.Time))
		row["transactionIndex"] = marshalBlockBenchmarkValue(tb, fmt.Sprintf("0x%x", i))
		rows[i] = marshalBlockBenchmarkValue(tb, row)
	}
	fields["transactions"] = marshalBlockBenchmarkValue(tb, rows)
	fields["uncles"] = json.RawMessage(`[]`)
	fields["size"] = marshalBlockBenchmarkValue(tb, fmt.Sprintf("0x%x", types.NewBlockWithHeader(head).WithBody(types.Body{Transactions: txs}).Size()))
	fields["benchmarkExtension"] = json.RawMessage(`""`)
	remaining := size - len(marshalBlockBenchmarkValue(tb, fields))
	if remaining < 1 {
		tb.Fatalf("fixture exceeds requested %d bytes", size)
	}
	fields["benchmarkExtension"] = marshalBlockBenchmarkValue(tb, string(bytes.Repeat([]byte{'a'}, remaining)))
	raw := marshalBlockBenchmarkValue(tb, fields)
	if len(raw) != size {
		tb.Fatalf("fixture length %d, want %d", len(raw), size)
	}
	req := rpc.Request{Method: "eth_getBlockByHash", Params: []any{head.Hash().Hex(), true}}
	full, err := AdmitBlock(tb.Context(), req, raw, true, nil)
	if err != nil {
		tb.Fatalf("fixture admission: %v", err)
	}
	delivered, err := full.Transactions()
	if err != nil || len(delivered) != count {
		tb.Fatalf("fixture transaction delivery: %d, %v", len(delivered), err)
	}
	canonical, err := Encode(raw)
	if err != nil || !bytes.Equal(full.canonical, canonical) {
		tb.Fatalf("fixture admission/encoding disagree: %v", err)
	}
	tb.Logf("fixture raw=%d canonical=%d transactions=%d input-per-tx=%d extension=%d sha256=%x canonical-sha256=%x salt=%d", len(raw), len(canonical), count, len(data), remaining, sha256.Sum256(raw), sha256.Sum256(canonical), salt)
	return raw, req, canonical
}

func memoryBudgetObservations(tb testing.TB, raw, canonical json.RawMessage, differentExtensions bool) []rpc.Observation {
	tb.Helper()
	obs := make([]rpc.Observation, 5)
	marker := []byte(`"benchmarkExtension":"`)
	at := bytes.Index(raw, marker) + len(marker)
	if at < len(marker) || at >= len(raw) {
		tb.Fatal("missing fixture extension")
	}
	for i := range obs {
		body := bytes.Clone(raw) // Independent source-owned buffers even when equal.
		if differentExtensions {
			body[at] = byte('a' + i)
		}
		encoded, err := Encode(body)
		if err != nil || !bytes.Equal(encoded, canonical) {
			tb.Fatalf("source %d changed canonical Core: %v", i, err)
		}
		obs[i] = rpc.Observation{
			Attempted: true, Source: rpc.SourceRef{ID: fmt.Sprintf("memory-%d", i)},
			Response: rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeCompleted}, Answer: rpc.Answer{Kind: rpc.AnswerResult, Result: body}},
		}
	}
	return obs
}

func TestMemoryBudgetBlockFixture(t *testing.T) {
	// Large fixtures undergo these same checks at benchmark setup. Keep the
	// ordinary test inexpensive; the runner's smoke phase validates every case.
	raw, _, core := memoryBudgetBlock(t, 64<<10, 0)
	obs := memoryBudgetObservations(t, raw, core, true)
	got, err := collectFixtureExtensions(obs)
	if err != nil || len(got.Fields) != 5 {
		t.Fatalf("extension values=%d err=%v", len(got.Fields), err)
	}
}

func BenchmarkMemoryBudgetBlockPipeline(b *testing.B) {
	for _, size := range []int{64 << 10, 5 << 20} {
		b.Run(fmt.Sprintf("bytes-%d", size), func(b *testing.B) {
			raw, req, canonical := memoryBudgetBlock(b, size, 0)
			for _, stage := range []string{"Encode", "AdmitBlock", "AdmitThenEncode"} {
				b.Run(stage, func(b *testing.B) {
					var full *FullBlock
					var encoded json.RawMessage
					memoryBudgetHeap(b, "inputs", raw, req, canonical)
					b.SetBytes(int64(len(raw)))
					b.ReportAllocs()
					b.ResetTimer()
					for range b.N {
						var err error
						if stage != "Encode" {
							full, err = AdmitBlock(b.Context(), req, raw, true, nil)
							if err != nil {
								b.Fatal(err)
							}
						}
						if stage != "AdmitBlock" {
							encoded, err = Encode(raw)
							if err != nil {
								b.Fatal(err)
							}
						}
					}
					b.StopTimer()
					memoryBudgetHeap(b, "retained", raw, req, canonical, full, encoded)
					b.ReportMetric(float64(len(raw)), "raw-bytes/op")
					b.ReportMetric(float64(len(canonical)), "core-bytes/op")
					runtime.KeepAlive(full)
					runtime.KeepAlive(encoded)
				})
			}
		})
	}
}

func BenchmarkMemoryBudgetCollectExtensions(b *testing.B) {
	for _, size := range []int{64 << 10, 5 << 20} {
		b.Run(fmt.Sprintf("bytes-%d", size), func(b *testing.B) {
			raw, _, canonical := memoryBudgetBlock(b, size, 0)
			for _, different := range []bool{false, true} {
				name := "5-identical"
				if different {
					name = "5-different-extensions"
				}
				b.Run(name, func(b *testing.B) {
					obs := memoryBudgetObservations(b, raw, canonical, different)
					memoryBudgetHeap(b, "inputs", raw, canonical, obs)
					var result rpc.ExtensionSet
					b.SetBytes(int64(5 * len(raw)))
					b.ReportAllocs()
					b.ResetTimer()
					for range b.N {
						var err error
						result, err = collectFixtureExtensions(obs)
						if err != nil || len(result.Fields) == 0 {
							b.Fatalf("collection: %v", err)
						}
					}
					b.StopTimer()
					wantVersions := 1
					if different {
						wantVersions = 5
					}
					if len(result.Fields) != wantVersions {
						b.Fatalf("extension versions=%d, want %d", len(result.Fields), wantVersions)
					}
					memoryBudgetHeap(b, "retained", raw, canonical, obs, result)
					b.ReportMetric(float64(5*len(raw)), "source-bytes/op")
					b.ReportMetric(float64(len(result.Fields)), "extension-values/op")
					runtime.KeepAlive(result)
				})
			}
		})
	}
}

func BenchmarkMemoryBudgetStrictCanonical(b *testing.B) {
	for _, size := range []int{64 << 10, 5 << 20} {
		for _, distinct := range []bool{false, true} {
			name := "5-same-core"
			if distinct {
				name = "5-distinct-cores"
			}
			b.Run(fmt.Sprintf("bytes-%d/%s", size, name), func(b *testing.B) {
				raw, _, canonical := memoryBudgetBlock(b, size, 0)
				obs := memoryBudgetObservations(b, raw, canonical, true)
				cobs := make([]adjudication.CanonicalObservation, len(obs))
				for i := range obs {
					value := canonical
					if distinct && i != 0 {
						obs[i].Response.Answer.Result, _, value = memoryBudgetBlock(b, size, i)
					}
					processed, err := adjudication.NewCanonicalResult(value, nil)
					if err != nil {
						b.Fatal(err)
					}
					cobs[i], err = adjudication.NewCanonicalObservation(obs[i], processed)
					if err != nil {
						b.Fatal(err)
					}
				}
				resolver := adjudication.CanonicalStrict("memory-benchmark-block")
				policy := adjudication.Corroboration{Floor: 3}
				var result adjudication.Outcome
				memoryBudgetHeap(b, "inputs", raw, canonical, obs, cobs)
				b.SetBytes(int64(5 * len(canonical)))
				b.ReportAllocs()
				b.ResetTimer()
				for range b.N {
					var err error
					result, err = resolver.ResolveCanonicalCorroborated(policy, cobs)
					if distinct {
						if !errors.Is(err, rpc.ErrConflict) || result.Decision.Status != rpc.Unknown || len(result.Decision.Support) != 1 {
							b.Fatalf("distinct outcome: status=%v support=%d err=%v", result.Decision.Status, len(result.Decision.Support), err)
						}
					} else if err != nil || result.Decision.Status != rpc.Corroborated || len(result.Decision.Support) != 5 {
						b.Fatalf("same-core outcome: status=%v support=%d err=%v", result.Decision.Status, len(result.Decision.Support), err)
					}
				}
				b.StopTimer()
				memoryBudgetHeap(b, "retained", raw, canonical, obs, cobs, result)
				b.ReportMetric(float64(5*len(canonical)), "canonical-bytes/op")
				runtime.KeepAlive(result)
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

// All supplied fixture sources have the same admitted official value.
func collectFixtureExtensions(observations []rpc.Observation) (rpc.ExtensionSet, error) {
	samples := make([]adjudication.ExtensionSample, len(observations))
	for i, observation := range observations {
		view, err := jsonsafe.Parse(observation.Response.Answer.Result)
		if err != nil {
			return rpc.ExtensionSet{}, err
		}
		samples[i], err = fieldprojection.Extract("eth_getBlockByHash", observation.Source, view)
		if err != nil {
			return rpc.ExtensionSet{}, err
		}
	}
	return adjudication.CollectExtensions(samples)
}
