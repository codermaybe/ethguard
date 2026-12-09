package block

import (
	"testing"

	"github.com/codermaybe/ethguard/internal/jsonsafe"
	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
)

// BenchmarkBlockCanonicalHandoff includes complete source-local admission and
// the method result handoff, but excludes fixture signing and the shared gate.
func BenchmarkBlockCanonicalHandoff(b *testing.B) {
	raw, req := completeBenchmarkBlock(b, 200)
	view, err := jsonsafe.Parse(raw)
	if err != nil {
		b.Fatal(err)
	}
	b.SetBytes(int64(len(raw)))
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		document, evidence, err := AdmitBlockDocumentChecked(b.Context(), req, view, true, nil)
		if err != nil {
			b.Fatal(err)
		}
		if _, err := adjudication.NewCanonicalResultDocument(document, evidence); err != nil {
			b.Fatal(err)
		}
	}
}
