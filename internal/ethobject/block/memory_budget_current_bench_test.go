package block

import (
	"bytes"
	"encoding/json"
	"fmt"
	"runtime"
	"testing"

	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/internal/rpccall/fieldprojection"
	"github.com/codermaybe/ethguard/rpc"
)

// These comparisons reuse Step 0's immutable fixtures and keep setup outside
// measurement. They measure cumulative allocation, never a hard peak bound.
func BenchmarkMemoryBudgetSinglePass(b *testing.B) {
	for _, size := range []int{64 << 10, 5 << 20} {
		b.Run(fmt.Sprintf("bytes-%d", size), func(b *testing.B) {
			raw, req, want := memoryBudgetBlock(b, size, 0)
			var result adjudication.CanonicalResult
			b.ReportAllocs()
			b.SetBytes(int64(len(raw)))
			b.ResetTimer()
			for range b.N {
				full, err := AdmitBlock(b.Context(), req, raw, true, nil)
				if err != nil {
					b.Fatal(err)
				}
				result, err = adjudication.NewCanonicalResult(full.Canonical(), full.UncleEvidence())
				if err != nil {
					b.Fatal(err)
				}
			}
			b.StopTimer()
			if !bytes.Equal(result.Value(), want) {
				b.Fatal("canonical value changed")
			}
			runtime.KeepAlive(result)
		})
	}
}

func BenchmarkMemoryBudgetBoundedExtensions(b *testing.B) {
	for _, size := range []int{64 << 10, 5 << 20} {
		b.Run(fmt.Sprintf("bytes-%d", size), func(b *testing.B) {
			raw, _, canonical := memoryBudgetBlock(b, size, 0)
			observations := memoryBudgetObservations(b, raw, canonical, true)
			projector, err := fieldprojection.NewSchemaProjector("eth_getBlockByHash")
			if err != nil {
				b.Fatal(err)
			}
			classifier := projector.(adjudication.ExtensionClassifier)
			members := make([]rpc.SourceRef, len(observations))
			for i, observation := range observations {
				members[i] = observation.Source
			}
			basis := adjudication.FreezeBasis(members, adjudication.Corroboration{Mode: rpc.CorroborationMajority, Floor: 3})
			var evaluation adjudication.Evaluation
			b.ReportAllocs()
			b.SetBytes(int64(len(raw) * len(observations)))
			b.ResetTimer()
			for range b.N {
				samples := make([]adjudication.FieldSample, len(observations))
				for i, observation := range observations {
					samples[i], err = adjudication.ExtractExtensions(observation.Source, observation.Response.Answer.Result, classifier, adjudication.DefaultExtensionLimits())
					if err != nil {
						b.Fatal(err)
					}
				}
				evaluation, err = adjudication.EvaluateExtensions(samples, basis)
				if err != nil {
					b.Fatal(err)
				}
			}
			b.StopTimer()
			// Large per-provider fixture extensions exceed the single-value
			// ceiling. They cannot form agreement or retain the original body.
			if len(evaluation.Accepted) != 0 {
				b.Fatal("distinct extensions formed agreement")
			}
			retained := 0
			for _, field := range evaluation.Diagnostics.Residuals {
				retained += cap(field.Value)
			}
			b.ReportMetric(float64(retained), "retained-value-bytes/op")
			runtime.KeepAlive(evaluation)
		})
	}
}

func BenchmarkMemoryBudgetInternedCandidates(b *testing.B) {
	for _, size := range []int{64 << 10, 5 << 20} {
		b.Run(fmt.Sprintf("bytes-%d", size), func(b *testing.B) {
			raw, _, canonical := memoryBudgetBlock(b, size, 0)
			observations := memoryBudgetObservations(b, raw, canonical, true)
			results := make([]adjudication.CanonicalResult, len(observations))
			for i := range results {
				var err error
				results[i], err = adjudication.NewCanonicalResult(canonical, nil)
				if err != nil {
					b.Fatal(err)
				}
			}
			resolver := adjudication.CanonicalStrict(adjudication.RuleCompareMethodSpecific)
			rule := adjudication.Corroboration{Mode: rpc.CorroborationMajority, Floor: 3}
			var value json.RawMessage
			b.ReportAllocs()
			b.SetBytes(int64(len(canonical) * len(observations)))
			b.ResetTimer()
			for range b.N {
				var table adjudication.CandidateTable
				processed := make([]adjudication.CanonicalObservation, len(observations))
				for i, observation := range observations {
					paired, err := adjudication.NewCanonicalObservation(observation, results[i])
					if err != nil {
						b.Fatal(err)
					}
					processed[i], err = table.Retain(paired)
					if err != nil {
						b.Fatal(err)
					}
				}
				outcome, err := resolver.ResolveCanonicalCorroborated(rule, processed)
				if err != nil || outcome.Decision.Status != rpc.Corroborated || len(outcome.Decision.Support) != len(observations) {
					b.Fatalf("resolution: %v", err)
				}
				value = outcome.Decision.Value
			}
			b.StopTimer()
			if !bytes.Equal(value, canonical) {
				b.Fatal("canonical delivery changed")
			}
			runtime.KeepAlive(value)
		})
	}
}
