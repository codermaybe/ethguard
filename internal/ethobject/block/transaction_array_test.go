package block

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/codermaybe/ethguard/internal/jsonsafe"
)

func TestTransactionArrayUsesExactDecodedMember(t *testing.T) {
	for _, raw := range []string{
		`{}`, `{"transactions":null}`, `{"transactions":[]}`,
		`{"Transactions":[null],"transactions":[]}`,
		`{"transactions":[],"Transactions":[null]}`,
		`{"transactions":[null],"Transactions":null}`,
		`{"transactions":null,"TRANSACTIONS":[{},"hash",null]}`,
		`{"transactions":[],"tranſactionſ":[1,2]}`,
		`{"transactions":[],"\u0054ransactions":[3]}`,
		`{"Transactions":{},"transactions":[]}`,
		`{"Transactions":false,"transactions":null}`,
		`{"transactions":[],"Transactions":"bad"}`,
		`{"transactions":[],"vendor":[null],"TRANSACTIONS":[{"data":[1,2]}]}`,
	} {
		t.Run(raw, func(t *testing.T) {
			var object map[string]json.RawMessage
			if err := json.Unmarshal([]byte(raw), &object); err != nil {
				t.Fatal(err)
			}
			var reference []json.RawMessage
			var wantErr error
			if selected, present := object["transactions"]; present {
				if len(selected) == 0 || selected[0] != '[' {
					wantErr = fmt.Errorf("expected array")
				} else {
					wantErr = json.Unmarshal(selected, &reference)
				}
			}
			selected, err := transactionArray(json.RawMessage(raw))
			if (err == nil) != (wantErr == nil) {
				t.Fatalf("selection error=%v, struct error=%v", err, wantErr)
			}
			if err != nil {
				return
			}
			var got []json.RawMessage
			if selected.Kind() != 0 {
				got = make([]json.RawMessage, 0)
				if err := selected.Elements(func(_ int, value jsonsafe.Value) error {
					got = append(got, value.Raw())
					return nil
				}); err != nil {
					t.Fatal(err)
				}
			}
			if (got == nil) != (reference == nil) || len(got) != len(reference) {
				t.Fatalf("selection=%s, struct=%s", got, reference)
			}
			for i := range got {
				if !bytes.Equal(got[i], reference[i]) {
					t.Fatalf("element %d=%s, want %s", i, got[i], reference[i])
				}
			}
		})
	}
}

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
