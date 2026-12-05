package jsonsafe

import (
	"bytes"
	"encoding/json"
	"errors"
	"runtime"
	"testing"
)

func TestMalformedLargeJSONDoesNotDecodePayload(t *testing.T) {
	// Inputs are built outside the measurement. The former Token fallback
	// decoded a complete large string before discovering its invalid suffix,
	// or allocated scalar tokens for every member of an unfinished dense array.
	largeString := bytes.Repeat([]byte{'a'}, 8<<20)
	largeString[0], largeString[len(largeString)-1] = '"', '"'
	trailing := append(append([]byte(nil), largeString...), ' ', '?')
	dense := append([]byte{'['}, bytes.Repeat([]byte("0,"), (4<<20)-1)...)
	dense = append(dense, '0')
	brokenDense := append(append([]byte(nil), dense...), ',', '?', ']')
	for _, test := range []struct {
		name     string
		raw      []byte
		trailing bool
	}{
		{"large string with invalid suffix", trailing, true},
		{"unterminated large string", largeString[:len(largeString)-1], false},
		{"unterminated dense array", dense, false},
		{"dense array with invalid final element", brokenDense, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			runtime.GC()
			var before, after runtime.MemStats
			runtime.ReadMemStats(&before)
			err := Validate(test.raw)
			runtime.ReadMemStats(&after)
			var syntax *json.SyntaxError
			if !errors.As(err, &syntax) || errors.Is(err, ErrTrailingData) != test.trailing {
				t.Fatalf("error = %v, want syntax with trailing=%v", err, test.trailing)
			}
			if allocated := after.TotalAlloc - before.TotalAlloc; allocated > 1<<20 {
				t.Fatalf("malformed %d-byte input allocated %d bytes", len(test.raw), allocated)
			}
			runtime.KeepAlive(test.raw)
		})
	}
}
