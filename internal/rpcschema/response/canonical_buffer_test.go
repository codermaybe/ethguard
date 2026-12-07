package response

import (
	"bytes"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/codermaybe/ethguard/internal/jsonsafe"
)

func canonicalWorkloads(t testing.TB) map[string][]byte {
	t.Helper()
	fixture, err := os.ReadFile("testdata/canonical-block.json")
	if err != nil {
		t.Fatal(err)
	}
	var block map[string]json.RawMessage
	if err := json.Unmarshal(fixture, &block); err != nil {
		t.Fatal(err)
	}
	var rows []map[string]json.RawMessage
	if err := json.Unmarshal(block["transactions"], &rows); err != nil {
		t.Fatal(err)
	}
	encode := func(value any) []byte {
		raw, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	out := map[string][]byte{}
	rows[0]["input"] = encode("0x" + strings.Repeat("ab", 32<<10))
	block["transactions"] = encode(rows)
	out["data-rich"] = encode(block)
	rows[0]["input"] = json.RawMessage(`"0x"`)
	dense := make([]map[string]json.RawMessage, 96)
	for i := range dense {
		dense[i] = rows[0]
	}
	block["transactions"] = encode(dense)
	out["dense"] = encode(block)
	block["transactions"] = json.RawMessage(`[]`)
	block["vendor"] = encode(strings.Repeat("unknown", 32<<10))
	out["large-unknown-small-core"] = encode(block)
	return out
}

func TestCanonicalBufferStrategies(t *testing.T) {
	for name, raw := range canonicalWorkloads(t) {
		t.Run(name, func(t *testing.T) {
			input, err := jsonsafe.Parse(raw)
			if err != nil {
				t.Fatal(err)
			}
			want, err := CanonicalBlock(input)
			if err != nil {
				t.Fatal(err)
			}
			got, err := estimatedCanonicalBlock(input)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(got, want) {
				t.Fatal("buffer strategy changed canonical bytes")
			}
			if len(want) != cap(want) {
				t.Fatal("production does not allocate exact capacity")
			}
			if bytes.Contains(got, []byte("unknown")) {
				t.Fatal("unknown subtree reached output")
			}
		})
	}
}

func TestCanonicalBufferCountOverflow(t *testing.T) {
	maximum := int(^uint(0) >> 1)
	out := projectionBuffer{size: maximum - 1}
	if err := out.append([]byte{'a'}); err != nil {
		t.Fatal(err)
	}
	if out.size != maximum {
		t.Fatal("exact count boundary changed")
	}
	if err := out.append([]byte{'b'}); err == nil {
		t.Fatal("count overflow accepted")
	}
	if out.size != maximum || out.bytes != nil {
		t.Fatal("overflow modified output")
	}
}

var canonicalBufferSink json.RawMessage

func BenchmarkCanonicalBlockBuffers(b *testing.B) {
	for _, name := range []string{"data-rich", "dense", "large-unknown-small-core"} {
		raw := canonicalWorkloads(b)[name]
		input, err := jsonsafe.Parse(raw)
		if err != nil {
			b.Fatal(err)
		}
		for _, strategy := range []struct {
			name  string
			write func(jsonsafe.Value) (json.RawMessage, error)
		}{
			{"exact", CanonicalBlock}, {"bounded-estimate-tighten", estimatedCanonicalBlock},
		} {
			b.Run(name+"/"+strategy.name, func(b *testing.B) {
				out, err := strategy.write(input)
				if err != nil {
					b.Fatal(err)
				}
				b.SetBytes(int64(len(raw)))
				b.ReportAllocs()
				b.ResetTimer()
				for range b.N {
					out, err := strategy.write(input)
					if err != nil {
						b.Fatal(err)
					}
					canonicalBufferSink = out
				}
				b.StopTimer()
				b.ReportMetric(float64(len(raw)), "raw-B")
				b.ReportMetric(float64(len(out)), "canonical-B")
				b.ReportMetric(float64(cap(out)), "retained-cap-B")
			})
		}
	}
}
