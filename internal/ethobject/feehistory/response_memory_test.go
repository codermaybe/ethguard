package feehistory

import (
	"bytes"
	"runtime"
	"strings"
	"testing"

	"github.com/codermaybe/ethguard/rpc"
)

func TestResponseDimensionsAndLeavesRejectBeforeMaterialization(t *testing.T) {
	const count = 1 << 20
	nulls := append([]byte{'['}, bytes.Repeat([]byte("null,"), count)...)
	nulls[len(nulls)-1] = ']'
	zeros := append([]byte{'['}, bytes.Repeat([]byte("0,"), count-1)...)
	zeros[len(zeros)-1] = ']'
	base := `{"oldestBlock":"0x1","baseFeePerGas":["0x1","0x2"],"gasUsedRatio":[0.5]`
	for _, tc := range []struct {
		name, raw string
		request   bool
	}{
		{"base leaves", `{"oldestBlock":"0x1","baseFeePerGas":` + string(nulls) + `,"gasUsedRatio":` + string(zeros) + `}`, false},
		{"reward leaves", base + `,"reward":[` + string(nulls) + `]}`, false},
		{"request count", `{"oldestBlock":"0x1","baseFeePerGas":[],"gasUsedRatio":` + string(zeros) + `}`, true},
		{"selected reward alias", base + `,"reward":[["0x3"]],"Reward":[` + string(nulls) + `]}`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw := []byte(tc.raw)
			runtime.GC()
			var before, after runtime.MemStats
			runtime.ReadMemStats(&before)
			var err error
			if tc.request {
				_, err = PrepareResponse(rpc.Request{Params: []any{"0x1"}}, raw, 1)
			} else {
				_, err = Encode(raw)
			}
			runtime.ReadMemStats(&after)
			if err == nil {
				t.Fatal("invalid response accepted")
			}
			if tc.name == "selected reward alias" && !strings.Contains(err.Error(), "requested percentiles") {
				t.Fatalf("selected alias decoded before dimension refusal: %v", err)
			}
			if allocated := after.TotalAlloc - before.TotalAlloc; allocated > 4<<20 {
				t.Fatalf("refusal allocated %d bytes", allocated)
			}
			runtime.KeepAlive(raw)
		})
	}
}
