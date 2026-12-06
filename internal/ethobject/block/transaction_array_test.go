package block

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

func TestBlockAdmissionIgnoresUnknownTransactionAliases(t *testing.T) {
	raw, req := completeBenchmarkBlock(t, 0)
	for _, alias := range []string{`{}`, `false`, `"bad"`, `1`} {
		input := json.RawMessage(`{"Transactions":` + alias + `,` + string(raw[1:]))
		if _, err := AdmitBlock(t.Context(), req, input, true, nil); err != nil {
			t.Fatalf("unknown alias influenced official array %s: error=%v", alias, err)
		}
	}
}

func TestBlockAdmissionDoesNotMaterializeUnknownTransactionAlias(t *testing.T) {
	raw, req := completeBenchmarkBlock(t, 0)
	var smallAllocations float64
	for _, count := range []int{8, 65536} {
		input := json.RawMessage(string(raw[:len(raw)-1]) + `,"Transactions":[` + strings.Repeat("null,", count-1) + "null]}")
		before := bytes.Clone(input)
		allocated := testing.AllocsPerRun(3, func() {
			if _, err := AdmitBlock(t.Context(), req, input, true, nil); err != nil {
				t.Fatalf("unknown array influenced official transactions: %v", err)
			}
		})
		if !bytes.Equal(input, before) {
			t.Fatal("block admission mutated transaction source bytes")
		}
		if count == 8 {
			smallAllocations = allocated
		} else if allocated > smallAllocations+32 {
			t.Fatalf("unvalidated array grew allocation count from %.0f to %.0f", smallAllocations, allocated)
		}
	}
}

func TestFullBlockTransactionDeliveryRejectsBeforeArrayAllocation(t *testing.T) {
	var smallAllocations float64
	for _, count := range []int{8, 65536} {
		full := &FullBlock{canonical: json.RawMessage(`{"transactions":[` + strings.Repeat("null,", count-1) + "null]}")}
		allocated := testing.AllocsPerRun(3, func() {
			if _, err := full.Transactions(); err == nil {
				t.Fatal("invalid first transaction accepted")
			}
		})
		if count == 8 {
			smallAllocations = allocated
		} else if allocated > smallAllocations+2 {
			t.Fatalf("delivery grew unchecked array allocation count from %.0f to %.0f", smallAllocations, allocated)
		}
	}
}

func BenchmarkBlockTransactionAliasAdmission(b *testing.B) {
	raw, req := completeBenchmarkBlock(b, 0)
	input := json.RawMessage(string(raw[:len(raw)-1]) + `,"Transactions":[` + strings.Repeat("null,", 65535) + "null]}")
	b.SetBytes(int64(len(input)))
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := AdmitBlock(b.Context(), req, input, true, nil); err != nil {
			b.Fatalf("unknown array influenced official transactions: %v", err)
		}
	}
}
