package adjudication

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/codermaybe/ethguard/rpc"
)

func BenchmarkExtractExtensionsBorrowedPayload(b *testing.B) {
	largeString := strings.Repeat("a", 4<<20)
	for _, fixture := range []struct {
		name string
		raw  string
	}{
		{"core-string", `{"core":"` + largeString + `","vendor":1}`},
		{"oversized-extension", `{"vendor":"` + largeString + `","other":1}`},
		{"scalar-array", `{"vendor":[` + strings.Repeat(`1234567,`, 65535) + `1234567]}`},
	} {
		raw := json.RawMessage(fixture.raw)
		source := rpc.SourceRef{ID: "a"}
		limits := DefaultExtensionLimits()
		for _, variant := range []struct {
			name string
			run  func() (FieldSample, error)
		}{
			{"borrowed", func() (FieldSample, error) {
				return ExtractExtensions(source, raw, extensionTestClassifier{}, limits)
			}},
			{"decoded-reference", func() (FieldSample, error) {
				return extractExtensionsReference(source, raw, extensionTestClassifier{}, limits)
			}},
		} {
			b.Run(fixture.name+"/"+variant.name, func(b *testing.B) {
				b.ReportAllocs()
				b.SetBytes(int64(len(raw)))
				for i := 0; i < b.N; i++ {
					if _, err := variant.run(); err != nil {
						b.Fatal(err)
					}
				}
			})
		}
	}
}

func BenchmarkAggregateFieldsBudgetBeforeDecode(b *testing.B) {
	for _, fixture := range []struct {
		name, raw string
		limits    FieldAggregationLimits
	}{
		{"array-leaf-limit", `[` + strings.Repeat(`1234567,`, 65535) + `1234567]`, FieldAggregationLimits{MaxPathBytes: 1024, MaxLeaves: 1, MaxValueBytes: 16 << 10, MaxSourceRefs: 4, MaxProjectionBytes: 1024}},
		{"oversized-string", `"` + strings.Repeat("a", 4<<20) + `"`, FieldAggregationLimits{MaxPathBytes: 1024, MaxLeaves: 1, MaxValueBytes: 16 << 10, MaxSourceRefs: 4, MaxProjectionBytes: 1024}},
	} {
		observations := []rpc.Observation{aggregateObservation("a", fixture.raw)}
		b.Run(fixture.name, func(b *testing.B) {
			b.ReportAllocs()
			b.SetBytes(int64(len(fixture.raw)))
			for i := 0; i < b.N; i++ {
				if _, err := AggregateFieldsWithLimits(observations, 1, fixture.limits); err == nil {
					b.Fatal("payload unexpectedly fit the diagnostic allowance")
				}
			}
		})
	}
}
