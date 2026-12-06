package methods

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/rpc"
)

func TestTransactionInBlockPolicyRejectsPendingWithoutAdmission(t *testing.T) {
	pending := sampleResults(t, "block-receipt-tx", "tx-one")[0]
	for _, key := range []string{"blockHash", "blockNumber", "blockTimestamp", "transactionIndex"} {
		pending = injectField(t, pending, key, "null")
	}
	spec := transactionInBlockSpec()
	request := rpc.Request{Method: spec.Method, Params: []any{"0x0000000000000000000000000000000000000000000000000000000000000001", "0x0"}}
	if _, err := spec.Normalize(pending); !errors.Is(err, rpc.ErrMalformedResponse) {
		t.Fatalf("pending contributed a block/index key: %v", err)
	}
	if _, err := processCanonicalRawForTest(context.Background(), spec.ProcessCanonical, request, pending, nil); !errors.Is(err, rpc.ErrMalformedResponse) {
		t.Fatalf("pending contributed a block/index Value: %v", err)
	}
	decision, err := resolveCanonical(t, request, adjudication.Corroboration{Floor: 2}, []rpc.Observation{
		{Attempted: true, Source: rpc.SourceRef{ID: "a"}, Response: rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeCompleted}, Answer: rpc.Answer{Kind: rpc.AnswerResult, Result: pending}}},
		{Attempted: true, Source: rpc.SourceRef{ID: "b"}, Response: rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeCompleted}, Answer: rpc.Answer{Kind: rpc.AnswerResult, Result: pending}}},
	})
	if err == nil || len(decision.Decision.Value) != 0 || len(decision.Decision.Support) != 0 {
		t.Fatalf("pending bypassed admission via policy: %+v, %v", decision, err)
	}
	if value, err := processCanonicalRawForTest(context.Background(), spec.ProcessCanonical, request, json.RawMessage("null"), nil); err != nil || string(value.Value()) != "null" {
		t.Fatalf("root null must remain valid: %s, %v", value.Value(), err)
	}
	if _, err := processCanonicalRawForTest(context.Background(), spec.ProcessCanonical, request, pending, nil); !errors.Is(err, rpc.ErrMalformedResponse) {
		t.Fatalf("pending was admitted for an immutable block/index: %v", err)
	}
}
