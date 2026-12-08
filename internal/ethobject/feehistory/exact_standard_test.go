package feehistory

import (
	"bytes"
	"encoding/json"
	"fmt"
	"testing"

	"github.com/codermaybe/ethguard/ethapi"
	"github.com/codermaybe/ethguard/rpc"
)

func TestPreparedFeeHistorySharesExactSchemaNumbers(t *testing.T) {
	for _, ratio := range []string{"0.30000000000000001", "0.1234567890123456789", "0.0000001", "1e-1000000000", "-0", "1.00000000000000000001", "-1e-1000000000"} {
		t.Run(ratio, func(t *testing.T) {
			raw := json.RawMessage(fmt.Sprintf(`{"oldestBlock":"0x1","baseFeePerGas":["0x1","0x2"],"gasUsedRatio":[%s],"blobGasUsedRatio":[%s]}`, ratio, ratio))
			model, schemaErr := ethapi.NewFeeHistoryResult(raw)
			prepared, err := PrepareResponse(rpc.Request{Params: []any{1, "latest", []any{}}}, raw, 0)
			if schemaErr != nil {
				if err == nil {
					t.Fatalf("prepared out-of-range ratio: %s", prepared)
				}
				return
			}
			want, marshalErr := model.MarshalJSON()
			if err != nil || marshalErr != nil || !bytes.Equal(prepared, want) {
				t.Fatalf("PrepareResponse = %s, %v; schema encoding = %s, %v", prepared, err, want, marshalErr)
			}
			key, err := Normalize(raw)
			if err != nil {
				t.Fatal(err)
			}
			again, err := Normalize(prepared)
			if err != nil || key != again {
				t.Fatalf("exact comparison key changed: %s -> %s (%v)", key, again, err)
			}
		})
	}
}
