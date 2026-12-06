package accesslist

import (
	"testing"

	"github.com/codermaybe/ethguard/ethapi"
	"github.com/codermaybe/ethguard/internal/jsonsafe"
	"github.com/codermaybe/ethguard/internal/rpcschema/response"
)

// BenchmarkAccessListCostDecomposition is a diagnostic-only split of the
// encode path for cost attribution; none of its variants is a production
// behavior. shape+model runs the per-item shape/presence pass, generated
// scalar constructors and item assembly; constructor runs the generated result
// constructor alone over the raw document; marshal measures only the final
// serialization of a pre-built result.
func BenchmarkAccessListCostDecomposition(b *testing.B) {
	value := benchAccessList(b, 64)
	view, err := jsonsafe.Parse(value)
	if err != nil {
		b.Fatal(err)
	}
	if _, err := Encode(value); err != nil {
		b.Fatal(err)
	}
	result, err := ethapi.NewAccessListResult(value)
	if err != nil {
		b.Fatal(err)
	}
	b.Run("concrete-projection", func(b *testing.B) {
		b.ReportAllocs()
		b.ResetTimer()
		for range b.N {
			if _, err := response.ProjectResult("eth_createAccessList", view); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("constructor", func(b *testing.B) {
		b.ReportAllocs()
		b.ResetTimer()
		for range b.N {
			if _, err := ethapi.NewAccessListResult(value); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("marshal", func(b *testing.B) {
		b.ReportAllocs()
		b.ResetTimer()
		for range b.N {
			if _, err := result.MarshalJSON(); err != nil {
				b.Fatal(err)
			}
		}
	})
}
