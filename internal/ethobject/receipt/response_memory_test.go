package receipt

import (
	"bytes"
	"encoding/json"
	"errors"
	"math/big"
	"runtime"
	"strings"
	"testing"

	"github.com/codermaybe/ethguard/internal/jsonsafe"
	"github.com/codermaybe/ethguard/internal/protocol"
	"github.com/codermaybe/ethguard/rpc"
)

func TestRejectedReceiptArraysDoNotPreallocateResponseSlots(t *testing.T) {
	rows := append([]byte{'['}, bytes.Repeat([]byte("null,"), 1<<20)...)
	rows[len(rows)-1] = ']'
	nested := append(append([]byte(`{"logs":`), rows...), '}')
	header := &protocol.Header{Number: big.NewInt(1)}
	for _, test := range []struct {
		name string
		run  func() error
	}{
		{"nested logs", func() error { _, err := DecodeValue(nested); return err }},
		{"transaction", func() error {
			_, err := PrepareTransaction(rpc.Request{Params: []any{receiptTxHash}}, nested)
			return err
		}},
		{"block encode", func() error { _, err := EncodeBlock(rows); return err }},
		{"block prepare", func() error {
			_, err := PrepareBlock(rpc.Request{Params: []any{receiptBlkHash}}, rows)
			return err
		}},
		{"block commitment count", func() error { _, err := VerifyBlockRows(header, nil, rows); return err }},
	} {
		t.Run(test.name, func(t *testing.T) {
			runtime.GC()
			var before, after runtime.MemStats
			runtime.ReadMemStats(&before)
			err := test.run()
			runtime.ReadMemStats(&after)
			if !errors.Is(err, jsonsafe.ErrTooManyValues) {
				t.Fatalf("error = %v, want whole-document value bound before semantic validation", err)
			}
			if allocated := after.TotalAlloc - before.TotalAlloc; allocated > 4<<20 {
				t.Fatalf("invalid response allocated %d bytes before rejection", allocated)
			}
		})
	}
	runtime.KeepAlive(rows)
	runtime.KeepAlive(nested)
}

func TestReceiptVendorPayloadIsNotCopiedBeforeLogRejection(t *testing.T) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(receiptFixture(t), &fields); err != nil {
		t.Fatal(err)
	}
	fields["logs"] = json.RawMessage(`[null]`)
	fields["vendor"] = json.RawMessage(`"` + strings.Repeat("v", 4<<20) + `"`)
	raw, marshalErr := json.Marshal(fields)
	if marshalErr != nil {
		t.Fatal(marshalErr)
	}
	runtime.GC()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	_, err := DecodeValue(raw)
	runtime.ReadMemStats(&after)
	if err == nil || !strings.Contains(err.Error(), "expected a non-null object") {
		t.Fatalf("error = %v", err)
	}
	if allocated := after.TotalAlloc - before.TotalAlloc; allocated > 1<<20 {
		t.Fatalf("discarded vendor payload allocated %d bytes before rejection", allocated)
	}
	runtime.KeepAlive(raw)
}
