package methods

import (
	"bytes"
	"encoding/json"
	"errors"
	"github.com/codermaybe/ethguard/ethapi"
	"strings"
	"testing"
)

func TestStandardQuantitiesValidateOriginalSpelling(t *testing.T) {
	methods := map[string]bool{MethodChainID: true, MethodBlockNumber: true, MethodGetBalance: true, MethodGetTransactionCount: true, MethodEstimateGas: true, MethodGasPrice: true, MethodMaxPriorityFeePerGas: true, MethodBlobBaseFee: true, MethodPeerCount: true}
	for _, spec := range Specs() {
		if !methods[spec.Method] {
			continue
		}
		t.Run(spec.Method, func(t *testing.T) {
			for _, raw := range []string{`"0x0"`, `"0xabc"`, `"\u0030xabc"`} {
				input := json.RawMessage(raw)
				before := bytes.Clone(input)
				got, err := spec.Encode(input)
				if err != nil {
					t.Fatal(raw, err)
				}
				again, err := spec.Encode(got)
				if err != nil || !bytes.Equal(got, again) {
					t.Fatal("unstable canonical scalar", err)
				}
				if !bytes.Equal(before, input) {
					t.Fatal("input mutated")
				}
			}
			for _, raw := range []string{`"0X1"`, `"0xA"`, `"0x00"`, `"0x01"`, `"10"`, `10`, `null`} {
				if _, err := spec.Encode(json.RawMessage(raw)); err == nil {
					t.Fatalf("nonofficial quantity accepted: %s", raw)
				}
			}
		})
	}
}
func TestStandardDataKeepsLeadingZeroesAndRejectsRepairs(t *testing.T) {
	encode := standardDataEncoding(ethapi.NewCallResult, 0)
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
func TestScalarEncodingAlwaysUsesGeneratedRoot(t *testing.T) {
	rootErr := errors.New("root rejected")
	root := func(json.RawMessage) (ethapi.Quantity, error) { return "", rootErr }
	for _, raw := range []string{`true`, `"0x1"`} {
		if _, err := standardQuantityEncoding(root)(json.RawMessage(raw)); !errors.Is(err, rootErr) {
			t.Fatal(err)
		}
	}
}
func BenchmarkStandardScalarEncoding(b *testing.B) {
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
			var encode func(json.RawMessage) (json.RawMessage, error)
			for _, spec := range Specs() {
				if spec.Method == fixture.method {
					encode = spec.Encode
				}
			}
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
