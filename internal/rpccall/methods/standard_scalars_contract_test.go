package methods

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/codermaybe/ethguard/internal/jsonsafe"
	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/rpc"
)

// registeredResult exercises processing and resolution together under the
// comparison and delivery rules installed for this method.
func registeredResult(t testing.TB, method string) func(json.RawMessage) (json.RawMessage, error) {
	t.Helper()
	plan, err := PlanFor(method)
	if err != nil {
		t.Fatal(err)
	}
	req := rpc.Request{Method: method}
	return func(raw json.RawMessage) (json.RawMessage, error) {
		result, err := processEngineRawForTest(t.Context(), plan.Engine, req, raw, nil)
		return result.Value(), err
	}
}

func TestStandardQuantitiesValidateOriginalSpelling(t *testing.T) {
	for _, method := range []string{
		MethodChainID, MethodBlockNumber, MethodGetBalance, MethodGetTransactionCount,
		MethodGetBlockTransactionCountByHash, MethodGetBlockTransactionCountByNumber,
		MethodEstimateGas, MethodGasPrice, MethodMaxPriorityFeePerGas, MethodBlobBaseFee, MethodPeerCount,
	} {
		t.Run(method, func(t *testing.T) {
			spec := registeredPlan(t, method)
			encode := registeredResult(t, method)
			for _, raw := range []string{`"0x0"`, `"0xabc"`, `"\u0030xabc"`} {
				input := json.RawMessage(raw)
				before := bytes.Clone(input)
				got, err := encode(input)
				if err != nil {
					t.Fatal(raw, err)
				}
				want, key := `"0xabc"`, "2748"
				if raw == `"0x0"` {
					want, key = raw, "0"
				}
				if diagnostic, err := spec.Normalize(input); err != nil || diagnostic != key || string(got) != want {
					t.Fatalf("raw=%s normalized=%s delivered=%s err=%v", raw, diagnostic, got, err)
				}
				again, err := encode(got)
				if err != nil || !bytes.Equal(got, again) {
					t.Fatal("unstable canonical scalar", err)
				}
				if !bytes.Equal(before, input) {
					t.Fatal("input mutated")
				}
			}
			for _, raw := range []string{`"0X1"`, `"0xA"`, `"0x\u0041"`, `"0x00"`, `"0x01"`, `"\u0030x01"`, `"10"`, `10`, `null`} {
				value, readErr := encode(json.RawMessage(raw))
				key, normalizeErr := spec.Normalize(json.RawMessage(raw))
				if raw == `null` && method == MethodGetBlockTransactionCountByHash {
					if readErr != nil || normalizeErr != nil || string(value) != "null" || key != "null" {
						t.Fatalf("lost null: value=%s key=%q read=%v normalize=%v", value, key, readErr, normalizeErr)
					}
					continue
				}
				if value != nil || key != "" || !errors.Is(readErr, rpc.ErrMalformedResponse) || !errors.Is(normalizeErr, rpc.ErrMalformedResponse) {
					t.Fatalf("raw=%s value=%s key=%q read=%v normalize=%v", raw, value, key, readErr, normalizeErr)
				}
			}
		})
	}
}

func TestQuantityReadOnlyBuildsDecimalKeyForMedian(t *testing.T) {
	view, err := jsonsafe.Parse(json.RawMessage(`"\u0030x10000000000000000"`))
	if err != nil {
		t.Fatal(err)
	}
	for _, process := range []adjudication.CheckedProcessor{
		standardQuantityProcessing(MethodBlockNumber),
		standardQuantityProcessing(MethodPeerCount),
		standardNullableQuantityProcessing(MethodGetBlockTransactionCountByHash, true),
	} {
		value, err := process(view)
		if err != nil || value.Key != "" || string(value.Canonical) != `"0x10000000000000000"` {
			t.Fatalf("canonical-only result = %+v, %v", value, err)
		}
	}
	for _, method := range []string{MethodEstimateGas, MethodGasPrice, MethodMaxPriorityFeePerGas, MethodBlobBaseFee} {
		plan := registeredPlan(t, method)
		if key, err := plan.Normalize(view.Raw()); err != nil || key != "18446744073709551616" {
			t.Fatalf("%s normalized=%q err=%v", method, key, err)
		}
		out, err := adjudication.ResolveObservations(t.Context(), plan.Engine, nil, false, rpc.Request{Method: method}, []rpc.Observation{
			observation(rpc.SourceRef{ID: "low"}, `"0xf"`, ""),
			observation(rpc.SourceRef{ID: "high"}, `"0x10000000000000001"`, ""),
			observation(rpc.SourceRef{ID: "middle"}, string(view.Raw()), ""),
			observation(rpc.SourceRef{ID: "highest"}, `"0x20000000000000000"`, ""),
		})
		if err != nil || out.Decision.Status != rpc.Selected || out.Decision.Representative.ID != "middle" || string(out.Decision.Value) != `"0x10000000000000000"` {
			t.Fatalf("%s median=%+v err=%v", method, out.Decision, err)
		}
	}
}

func TestStandardDataKeepsLeadingZeroesAndRejectsRepairs(t *testing.T) {
	encode := registeredResult(t, MethodCall)
	for _, raw := range []string{`"0x"`, `"0x0001"`, `"\u0030x00ab"`} {
		got, err := encode(json.RawMessage(raw))
		if err != nil {
			t.Fatal(err)
		}
		var want string
		if err := json.Unmarshal([]byte(raw), &want); err != nil {
			t.Fatal(err)
		}
		var value string
		if err := json.Unmarshal(got, &value); err != nil || value != want {
			t.Fatal("DATA changed content", err)
		}
	}
	for _, raw := range []string{`"0X00"`, `"0xAB"`, `"0x1"`} {
		if _, err := encode(json.RawMessage(raw)); err == nil {
			t.Fatal("invalid DATA accepted", raw)
		}
	}
}

func TestCheckedMethodsRetainMalformedResponseClass(t *testing.T) {
	for _, tc := range []struct {
		method string
		raw    string
	}{
		{MethodChainID, `"0x01"`},
		{MethodGetBalance, `null`},
		{MethodGetTransactionCount, `"0X1"`},
		{MethodGetBlockTransactionCountByHash, `"0x01"`},
		{MethodGetBlockTransactionCountByNumber, `null`},
		{MethodEstimateGas, `true`},
		{MethodGasPrice, `"0xA"`},
		{MethodMaxPriorityFeePerGas, `null`},
		{MethodBlobBaseFee, `false`},
		{MethodBlockNumber, `"1"`},
		{MethodPeerCount, `1`},
		{MethodGetCode, `"0x0"`},
		{MethodGetStorageAt, `"0x00"`},
		{MethodNetVersion, `"-1"`},
		{MethodListening, `null`},
		{MethodCreateAccessList, `{}`},
		{MethodCreateAccessList, `{"accessList":[{"address":"0x0000000000000000000000000000000000000001"}]}`},
		{MethodSyncing, `true`},
		{MethodSyncing, `{"currentBlock":null}`},
		{MethodSimulateV1, `null`},
		{MethodCall, `true`},
	} {
		t.Run(tc.method+"/"+tc.raw, func(t *testing.T) {
			spec := registeredPlan(t, tc.method)
			value, err := processEngineRawForTest(context.Background(), spec.Engine, rpc.Request{Method: tc.method}, json.RawMessage(tc.raw), nil)
			if !errors.Is(err, rpc.ErrMalformedResponse) || value.Value() != nil || value.Evidence() != nil {
				t.Fatalf("invalid result lost malformed attribution: %+v, %v", value, err)
			}

		})
	}
}
func BenchmarkStandardScalarReadEngine(b *testing.B) {
	for _, fixture := range []struct {
		name, method, raw string
	}{
		{"quantity/plain", MethodBlockNumber, `"0xabcdef"`},
		{"quantity/large", MethodBlockNumber, `"0x` + strings.Repeat("a", 4096) + `"`},
		{"quantity/escaped", MethodBlockNumber, `"\u0030xabcdef"`},

		{"peer", MethodPeerCount, `"0xabc"`},
		{"nullable/value", MethodGetBlockTransactionCountByHash, `"0xabcdef"`},
		{"nullable/large", MethodGetBlockTransactionCountByHash, `"0x` + strings.Repeat("a", 4096) + `"`},
		{"nullable/null", MethodGetBlockTransactionCountByHash, `null`},
		{"data/small", MethodGetCode, `"0x00aabbcc"`},
		{"data/large", MethodGetCode, `"0x` + strings.Repeat("ab", 4096) + `"`},
		{"storage", MethodGetStorageAt, `"0x` + strings.Repeat("ab", 32) + `"`},
	} {
		b.Run(fixture.name, func(b *testing.B) {
			encode := registeredResult(b, fixture.method)
			raw := json.RawMessage(fixture.raw)
			if _, err := encode(raw); err != nil {
				b.Fatal(err)
			}
			b.SetBytes(int64(len(raw)))
			b.ReportAllocs()
			b.ResetTimer()
			for range b.N {
				if _, err := encode(raw); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
