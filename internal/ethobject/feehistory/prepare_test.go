package feehistory

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/codermaybe/ethguard/rpc"
)

func TestPreparedFeeHistoryPreservesAdmissionOrder(t *testing.T) {
	for _, tc := range []struct {
		name, raw, want string
		count, width    int
	}{
		{"field shape before count", `{"oldestBlock":"bad","gasUsedRatio":null}`, "malformed response", 0, 0},
		{"count before schema", `{"oldestBlock":"bad","gasUsedRatio":[2],"baseFeePerGas":[]}`, "does not match requested block count", 2, 0},
		{"reward binding before dimensions", `{"oldestBlock":"bad","gasUsedRatio":[2],"baseFeePerGas":[]}`, "reward absent", 1, 1},
		{"reward width before dimensions", `{"oldestBlock":"bad","gasUsedRatio":[2],"baseFeePerGas":[],"reward":[[]]}`, "width 0", 1, 1},
		{"dimensions before schema", `{"oldestBlock":"bad","gasUsedRatio":[2],"baseFeePerGas":[]}`, "baseFeePerGas must", 1, 0},
		{"complete schema after dimensions", `{"oldestBlock":"bad","gasUsedRatio":[0.5],"baseFeePerGas":["0x1","0x2"]}`, "oldestBlock:", 1, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := PrepareResponse(rpc.Request{Params: []any{tc.count}}, json.RawMessage(tc.raw), tc.width)
			if err == nil || !strings.Contains(err.Error(), tc.want) || len(got) != 0 {
				t.Fatalf("output=%s error=%v, want %q", got, err, tc.want)
			}
		})
	}
}

func TestBorrowedFeeHistoryMatchesTypedModelAndOwnsOutput(t *testing.T) {
	for _, raw := range []json.RawMessage{
		json.RawMessage(`{"oldestBlock":"0x1","gasUsedRatio":[],"baseFeePerGas":["0x1"],"reward":[],"blobGasUsedRatio":[]}`),
		json.RawMessage(`{"oldestBlock":"0x\u0031","gasUsedRatio":[0.30000000000000001],"baseFeePerGas":["0x1","0x2"],"reward":[[]],"blobGasUsedRatio":[1e-7],"Reward":[null],"vendor":"<>&"}`),
	} {
		model, err := parseFeeHistory(raw)
		if err != nil {
			t.Fatal(err)
		}
		want, err := model.MarshalJSON()
		if err != nil {
			t.Fatal(err)
		}
		got, err := Encode(raw)
		if err != nil || !bytes.Equal(got, want) {
			t.Fatalf("borrowed=%s typed=%s error=%v", got, want, err)
		}
		if len(model.GasUsedRatio) != 0 {
			prepared, err := PrepareResponse(rpc.Request{Params: []any{len(model.GasUsedRatio)}}, raw, 0)
			if err != nil || !bytes.Equal(prepared, want) {
				t.Fatalf("prepared=%s typed=%s error=%v", prepared, want, err)
			}
		}
		for i := range raw {
			raw[i] = 'x'
		}
		if !bytes.Equal(got, want) {
			t.Fatal("canonical feeHistory retained source bytes")
		}
	}
}
