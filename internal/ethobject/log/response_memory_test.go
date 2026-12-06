package log

import (
	"bytes"
	"encoding/json"
	"errors"
	"runtime"
	"strings"
	"testing"

	"github.com/codermaybe/ethguard/internal/jsonsafe"
	"github.com/codermaybe/ethguard/rpc"
)

func TestRejectedLogArraysDoNotPreallocateResponseSlots(t *testing.T) {
	// One million short invalid elements used to allocate an entire RawMessage
	// slice, and some paths also allocated the final Log slice, before looking
	// at the first element. Build inputs outside the measured processing work.
	rows := append([]byte{'['}, bytes.Repeat([]byte("null,"), 1<<20)...)
	rows[len(rows)-1] = ']'
	topics := json.RawMessage(strings.Replace(fullLog(""), `"topics":[]`, `"topics":`+string(rows), 1))
	aliasTopics := json.RawMessage(fullLog(`,"Topics":` + string(rows)))
	for _, test := range []struct {
		name string
		run  func() error
	}{
		{"decode", func() error { _, err := Decode(rows); return err }},
		{"prepare", func() error { _, err := PrepareResponse(rpc.Request{}, rows); return err }},
		{"admission", func() error { return ValidateResponse(rpc.Request{}, rows) }},
		{"topics", func() error { return Validate(topics) }},
		{"topics alias", func() error { _, err := EncodeOne(aliasTopics); return err }},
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
	runtime.KeepAlive(topics)
	runtime.KeepAlive(aliasTopics)
}

func TestLogVendorPayloadIsNotCopiedDuringProjection(t *testing.T) {
	raw := json.RawMessage(fullLog(`,"vendor":"` + strings.Repeat("v", 4<<20) + `"`))
	runtime.GC()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	value, err := EncodeOne(raw)
	runtime.ReadMemStats(&after)
	if err != nil || value.Address == nil {
		t.Fatalf("projection = %+v, %v", value, err)
	}
	if allocated := after.TotalAlloc - before.TotalAlloc; allocated > 1<<20 {
		t.Fatalf("discarded vendor payload allocated %d bytes", allocated)
	}
	runtime.KeepAlive(raw)
}
