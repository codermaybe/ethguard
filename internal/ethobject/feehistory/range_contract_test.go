package feehistory

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/codermaybe/ethguard/rpc"
)

func TestValidateForRequestKeepsObjectChecksBeforeCount(t *testing.T) {
	for _, tt := range []struct {
		name  string
		count int
		value string
		want  string
	}{
		{"malformed response before request", 0, `{"broken":`, "feeHistory: malformed response"},
		{"required base fee", 1, `{"oldestBlock":"0x1","gasUsedRatio":[0.5]}`, "baseFeePerGas must have gasUsedRatio length plus one"},
		{"ratio gate", 1, `{"oldestBlock":"0x1","baseFeePerGas":["0x1","0x2"],"gasUsedRatio":[2]}`, "gasUsedRatio[0]"},
		{"oldest before count", 2, `{"oldestBlock":"bad","baseFeePerGas":["0x1","0x2"],"gasUsedRatio":[0.5]}`, "oldestBlock:"},
		{"array relation before count", 2, `{"oldestBlock":"0x1","gasUsedRatio":[0.5],"baseFeePerGas":[]}`, "baseFeePerGas must have gasUsedRatio length plus one"},
		{"count after object", 2, `{"oldestBlock":"0x1","gasUsedRatio":[0.5],"baseFeePerGas":["0x1","0x2"]}`, "gasUsedRatio length 1 does not match requested block count 2"},
		{"valid request", 1, `{"oldestBlock":"0x1","gasUsedRatio":[0.5],"baseFeePerGas":["0x1","0x2"]}`, ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			err := ValidateForRequest(rpc.Request{Params: []any{tt.count}}, json.RawMessage(tt.value))
			if tt.want == "" {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("ValidateForRequest = %v; want %q", err, tt.want)
			}
		})
	}
}
