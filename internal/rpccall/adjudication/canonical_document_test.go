package adjudication_test

import (
	"errors"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/codermaybe/ethguard/internal/jsonsafe"
	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/internal/rpcschema/response"
	"github.com/codermaybe/ethguard/rpc"
)

func TestCanonicalDocumentHandoff(t *testing.T) {
	input := []byte(`"0x1"`)
	view, err := jsonsafe.Parse(input)
	if err != nil {
		t.Fatal(err)
	}
	document, err := response.CanonicalResultDocument("eth_blockNumber", view)
	if err != nil {
		t.Fatal(err)
	}
	copied := document
	input[3] = '2'
	evidence := []byte(`{"source":1}`)
	result, err := adjudication.NewCanonicalResultDocument(document, evidence)
	if err != nil {
		t.Fatal(err)
	}
	evidence[10] = '2'
	got := result.Value()
	if string(got) != `"0x1"` || string(result.Evidence()) != `{"source":1}` {
		t.Fatalf("handoff aliased input: %s %s", got, result.Evidence())
	}
	got[3] = '3'
	if string(result.Value()) != `"0x1"` {
		t.Fatal("getter aliases stored value")
	}
	if reused, err := adjudication.NewCanonicalResultDocument(copied, nil); !errors.Is(err, rpc.ErrInvalidCanonicalResult) || !reused.IsZero() {
		t.Fatalf("copied token reused: %+v %v", reused, err)
	}
}

func TestCanonicalDocumentRejectsZeroAndIndependentEvidence(t *testing.T) {
	if got, err := adjudication.NewCanonicalResultDocument(response.CanonicalDocument{}, nil); !got.IsZero() || !errors.Is(err, rpc.ErrInvalidCanonicalResult) {
		t.Fatalf("zero document accepted: %v", err)
	}
	view, err := jsonsafe.Parse([]byte(`null`))
	if err != nil {
		t.Fatal(err)
	}
	document, err := response.CanonicalResultDocument("eth_getTransactionReceipt", view)
	if err != nil {
		t.Fatal(err)
	}
	for _, evidence := range []string{`{`, `null true`, `[1,]`} {
		got, err := adjudication.NewCanonicalResultDocument(document, []byte(evidence))
		if !got.IsZero() || !errors.Is(err, rpc.ErrInvalidCanonicalResult) {
			t.Fatalf("bad evidence accepted: %s %v", evidence, err)
		}
	}
	got, err := adjudication.NewCanonicalResultDocument(document, []byte(`null`))
	if err != nil || string(got.Value()) != "null" || string(got.Evidence()) != "null" {
		t.Fatalf("evidence failure consumed document: %v", err)
	}
}

func TestCanonicalDocumentConcurrentCopiesHaveOneOwner(t *testing.T) {
	view, err := jsonsafe.Parse([]byte(`[]`))
	if err != nil {
		t.Fatal(err)
	}
	document, err := response.CanonicalResultDocument("eth_getLogs", view)
	if err != nil {
		t.Fatal(err)
	}
	var owners atomic.Int32
	var wg sync.WaitGroup
	for i := range 32 {
		wg.Go(func() {
			if i%2 == 0 {
				value, ok := document.Take()
				if ok {
					owners.Add(1)
					if string(value) != "[]" {
						t.Errorf("bad transferred value: %s", value)
					}
					value[0] = '{' // No losing consumer may retain this buffer.
				} else if value != nil {
					t.Error("consumed document retained bytes")
				}
				return
			}
			got, err := adjudication.NewCanonicalResultDocument(document, nil)
			if err == nil {
				owners.Add(1)
				if string(got.Value()) != "[]" {
					t.Errorf("bad result: %s", got.Value())
				}
			} else if !errors.Is(err, rpc.ErrInvalidCanonicalResult) || !got.IsZero() {
				t.Errorf("bad losing result: %v", err)
			}
		})
	}
	wg.Wait()
	if owners.Load() != 1 {
		t.Fatalf("%d owners", owners.Load())
	}
}

func TestCanonicalDocumentWriterRejectsInvalidRoots(t *testing.T) {
	for _, tc := range []struct{ method, raw string }{
		{"unknown", `null`}, {"eth_getLogs", `null`}, {"eth_getLogs", `[null]`}, {"eth_blockNumber", `"0x01"`}, {"eth_feeHistory", `{}`},
	} {
		view, err := jsonsafe.Parse([]byte(tc.raw))
		if err != nil {
			t.Fatal(err)
		}
		document, err := response.CanonicalResultDocument(tc.method, view)
		if err == nil {
			t.Fatalf("writer accepted %s %s", tc.method, tc.raw)
		}
		if raw, ok := document.Take(); ok || raw != nil {
			t.Fatal("failed writer retained bytes")
		}
	}
}

// Compare the generated-writer handoff cost, including the single-use state.
// This isolates JSON scanning from network, protocol and final typed delivery.
func BenchmarkCanonicalDocumentHandoff(b *testing.B) {
	for _, tc := range []struct{ name, method, raw string }{
		{"scalar", "eth_blockNumber", `"0x1"`},
		{"data5MiB", "eth_call", `"0x` + strings.Repeat("ab", (5<<20)/2) + `"`},
	} {
		view, err := jsonsafe.Parse([]byte(tc.raw))
		if err != nil {
			b.Fatal(err)
		}
		b.Run(tc.name, func(b *testing.B) {
			b.Run("Owned", func(b *testing.B) {
				b.ReportAllocs()
				for b.Loop() {
					raw, err := response.CanonicalResult(tc.method, view)
					if err != nil {
						b.Fatal(err)
					}
					result, err := adjudication.NewCanonicalResultOwned(raw, nil)
					if err != nil {
						b.Fatal(err)
					}
					runtime.KeepAlive(result)
				}
			})
			b.Run("Document", func(b *testing.B) {
				b.ReportAllocs()
				for b.Loop() {
					document, err := response.CanonicalResultDocument(tc.method, view)
					if err != nil {
						b.Fatal(err)
					}
					result, err := adjudication.NewCanonicalResultDocument(document, nil)
					if err != nil {
						b.Fatal(err)
					}
					runtime.KeepAlive(result)
				}
			})
		})
	}
}
