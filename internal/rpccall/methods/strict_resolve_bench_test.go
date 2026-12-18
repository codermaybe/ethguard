package methods

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/codermaybe/ethguard/internal/ethobject/receipt"
	"github.com/codermaybe/ethguard/internal/jsonsafe"
	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/internal/verification/testkit/adjudicationfixture"
	"github.com/codermaybe/ethguard/rpc"
)

// BenchmarkStrictResolveReceipt keeps the original receipt baseline's
// encoding and normalization work. The encoded bytes determine the cluster.
func BenchmarkStrictResolveReceipt(b *testing.B) {
	raw := benchmarkReceipt(b)
	observations := []rpc.Observation{
		{Attempted: true, Source: rpc.SourceRef{Name: "a", ID: "a"}, Response: rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeCompleted}, Answer: rpc.Answer{Kind: rpc.AnswerResult, Result: raw}}},
		{Attempted: true, Source: rpc.SourceRef{Name: "b", ID: "b"}, Response: rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeCompleted}, Answer: rpc.Answer{Kind: rpc.AnswerResult, Result: raw}}},
		{Attempted: true, Source: rpc.SourceRef{Name: "c", ID: "c"}, Response: rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeCompleted}, Answer: rpc.Answer{Kind: rpc.AnswerResult, Result: raw}}},
	}
	b.Run("canonical-bytes", func(b *testing.B) {
		policy := adjudicationfixture.Strict(func(raw json.RawMessage) (json.RawMessage, error) {
			encoded, err := receipt.Encode(raw)
			if err != nil {
				return nil, err
			}
			_, err = normalizeReceiptObject(raw)
			return encoded, err
		})
		frozen, err := freezeRequestForTest(rpc.Request{})
		if err != nil {
			b.Fatal(err)
		}
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			slots := make([]adjudication.SlotObservation, len(observations))
			for j, observation := range observations {
				view, err := jsonsafe.Parse(observation.Response.Answer.Result)
				if err != nil {
					b.Fatal(err)
				}
				slots[j] = policy.Process(context.Background(), frozen.Request(), observation, view, nil)
			}
			decision, err := adjudication.Resolve(policy, &adjudication.Corroboration{Floor: 2}, false, slots)
			if err != nil || decision.Decision.Status != rpc.Corroborated {
				b.Fatalf("decision = %+v err %v", decision, err)
			}
		}
	})
}
