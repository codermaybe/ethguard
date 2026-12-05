package ethapi_test

import (
	"bytes"
	"runtime"
	"testing"

	"github.com/codermaybe/ethguard/ethapi"
)

func TestInvalidTransactionArrayDoesNotPreallocateTypedSlots(t *testing.T) {
	// A small wire scalar must fail before either union branch allocates a
	// typed slot for every element. The former []RawMessage and sized typed
	// slices allocated tens of MiB even though the first null is invalid.
	raw := append([]byte{'['}, bytes.Repeat([]byte("null,"), 1<<20)...)
	raw[len(raw)-1] = ']'
	runtime.GC()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	_, err := ethapi.NewBlockTransactions(raw)
	runtime.ReadMemStats(&after)
	if err == nil {
		t.Fatal("null transaction array accepted")
	}
	if allocated := after.TotalAlloc - before.TotalAlloc; allocated > 4<<20 {
		t.Fatalf("invalid array allocated %d bytes before rejection", allocated)
	}
	runtime.KeepAlive(raw)
}

func TestFixedWidthNativeRejectsOversizedStringBeforeDecode(t *testing.T) {
	raw := append([]byte{'"'}, bytes.Repeat([]byte{'f'}, 8<<20)...)
	raw = append(raw, '"')
	runtime.GC()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	_, err := ethapi.NewHash(raw)
	runtime.ReadMemStats(&after)
	if err == nil {
		t.Fatal("oversized hash accepted")
	}
	if allocated := after.TotalAlloc - before.TotalAlloc; allocated > 1<<20 {
		t.Fatalf("invalid fixed-width string allocated %d bytes", allocated)
	}
	if len(err.Error()) > 256 {
		t.Fatal("invalid input was copied into diagnostic")
	}
	runtime.KeepAlive(raw)
}
