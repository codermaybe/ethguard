package ethguard_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"sort"
	"testing"
	"time"

	"github.com/codermaybe/ethguard"
	"github.com/codermaybe/ethguard/ethapi"
	"github.com/codermaybe/ethguard/internal/rpccall/methods"
	"github.com/codermaybe/ethguard/rpc"
)

// Production-path witnesses for strict transaction shapes: raw evidence stays
// original, and key order and source order cannot change the committed value.

// TestTransactionCanonicalRouteKeyOrderInvariant sends the same transaction
// with two different JSON key orders from two sources, in both upstream
// orders, and requires the same corroborated committed value. The response
// is the raw material of the affiliation votes; the key order is provider
// formatting, never a vote.
func TestTransactionCanonicalRouteKeyOrderInvariant(t *testing.T) {
	raw, signed := transactionCompatibilityFixture(t)
	reordered := transactionCompatibilityReordered(t, raw)
	if string(reordered) == string(raw) {
		t.Fatal("reordering helper produced identical bytes")
	}
	run := func(first, second json.RawMessage) json.RawMessage {
		client, nodes := fleet(t, 2)
		nodes[0].ReturnRaw(methods.MethodGetTransactionByHash, first)
		nodes[1].ReturnRaw(methods.MethodGetTransactionByHash, second)
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_, _, result, err := client.TransactionByHash(ctx, ethapi.Hash(signed.Hash().Hex()))
		if err != nil || !result.IsCorroborated() || len(result.Decision.Support) != 2 {
			t.Fatalf("reordered round: %+v, %v", result, err)
		}
		return result.Decision.Value
	}
	plain := run(raw, raw)
	mixed := run(reordered, raw)
	reversed := run(raw, reordered)
	if !bytes.Equal(plain, mixed) || !bytes.Equal(plain, reversed) {
		t.Fatalf("key order changed the committed value: %s / %s / %s", plain, mixed, reversed)
	}
}

// Pending inclusion fields must all be present and null. Both accepted and
// rejected source captures preserve the original provider bytes.
func TestTransactionCanonicalRoutePendingKeepsOriginalEvidence(t *testing.T) {
	raw, signed := transactionCompatibilityFixture(t)
	for _, tc := range []struct {
		name      string
		timestamp json.RawMessage
	}{
		{name: "explicit null", timestamp: json.RawMessage(`null`)},
		{name: "missing timestamp"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pending := transactionCompatibilityEdit(t, raw, map[string]json.RawMessage{
				"blockHash":        json.RawMessage(`null`),
				"blockNumber":      json.RawMessage(`null`),
				"blockTimestamp":   tc.timestamp,
				"transactionIndex": json.RawMessage(`null`),
			})
			client, nodes := fleet(t, 2)
			for _, node := range nodes {
				node.ReturnRaw(methods.MethodGetTransactionByHash, pending)
			}
			base, err := ethguard.WithSourceEvidence(context.Background(), 1<<20)
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(base, 5*time.Second)
			defer cancel()
			transaction, pendingFlag, result, err := client.TransactionByHash(ctx, ethapi.Hash(signed.Hash().Hex()))
			if tc.timestamp == nil {
				if transaction != nil || pendingFlag || !errors.Is(err, ethguard.ErrMalformedResponse) || result.Decision == nil || result.Decision.Status != rpc.Unknown || len(result.Decision.Value) != 0 || len(result.Decision.Support) != 0 || result.Decision.Extensions != nil {
					t.Fatalf("missing timestamp was repaired: transaction=%v pending=%v result=%+v err=%v", transaction, pendingFlag, result, err)
				}
			} else {
				if err != nil || !pendingFlag || !result.IsCorroborated() {
					t.Fatalf("pending round: %v %v %v", pendingFlag, result.IsCorroborated(), err)
				}
				if !bytes.Contains(result.Decision.Value, []byte(`"blockTimestamp":null`)) {
					t.Fatalf("committed value lost the explicit timestamp: %s", result.Decision.Value)
				}
			}
			captured := businessEvidence(result, methods.MethodGetTransactionByHash)
			if len(captured) != 2 {
				t.Fatalf("source captures = %d, want both original responses", len(captured))
			}
			for _, source := range captured {
				if !bytes.Equal(source.Value, pending) {
					t.Fatalf("raw evidence was rewritten: %s, want %s", source.Value, pending)
				}
			}
		})
	}
}

// transactionCompatibilityReordered re-marshals the fixture's top-level
// fields in reverse sorted order.
func transactionCompatibilityReordered(t *testing.T, raw json.RawMessage) json.RawMessage {
	t.Helper()
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		t.Fatal(err)
	}
	keys := make([]string, 0, len(fields))
	for key := range fields {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	var b bytes.Buffer
	b.WriteByte('{')
	for i := len(keys) - 1; i >= 0; i-- {
		if i != len(keys)-1 {
			b.WriteByte(',')
		}
		key, err := json.Marshal(keys[i])
		if err != nil {
			t.Fatal(err)
		}
		b.Write(key)
		b.WriteByte(':')
		b.Write(fields[keys[i]])
	}
	b.WriteByte('}')
	return json.RawMessage(b.Bytes())
}
