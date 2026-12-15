package client

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/codermaybe/ethguard/ethapi"
	"github.com/codermaybe/ethguard/internal/rpccall/methods"
	"github.com/codermaybe/ethguard/rpc"
)

func TestTransactionCountProjectionKeepsAdmittedDecisionAndWireEvidence(t *testing.T) {
	maximum := `"0x` + strings.Repeat("f", strconv.IntSize/4) + `"`
	overflow := `"0x1` + strings.Repeat("0", strconv.IntSize/4) + `"`
	hash := ethapi.Hash("0x" + strings.Repeat("1", 64))
	for _, test := range []struct {
		name    string
		wire    string
		value   string
		want    uint
		wantErr error
	}{
		{name: "absent", wire: `null`, value: `null`, wantErr: rpc.ErrNotFound},
		{name: "zero", wire: `"0x0"`, value: `"0x0"`},
		{name: "escaped", wire: `"\u0030x2a"`, value: `"0x2a"`, want: 42},
		{name: "maximum", wire: maximum, value: maximum, want: ^uint(0)},
		{name: "overflow", wire: overflow, value: overflow, wantErr: rpc.ErrMalformedResponse},
	} {
		t.Run(test.name, func(t *testing.T) {
			reply := func(_ context.Context, method string, _ ...any) rpc.Response {
				if method != methods.MethodGetBlockTransactionCountByHash {
					t.Errorf("unexpected method %s", method)
				}
				return sampleResult(json.RawMessage(test.wire))
			}
			client := sampleClient(t, time.Second, reply, reply)
			ctx, err := WithSourceEvidence(t.Context(), 4096)
			if err != nil {
				t.Fatal(err)
			}
			ctx, capture := WithResult(ctx)
			count, result, err := client.TransactionCount(ctx, hash)
			if count != test.want || !errors.Is(err, test.wantErr) {
				t.Fatalf("count = %d, %v; want %d, %v", count, err, test.want, test.wantErr)
			}
			published, ok, captureErr := capture.Result()
			if !ok || captureErr != nil {
				t.Fatalf("missing result capture: %v", captureErr)
			}
			for _, delivery := range []CallResult{result, published} {
				if !errors.Is(delivery.Err, err) || !delivery.IsCorroborated() || string(delivery.Decision.Value) != test.value || len(delivery.Decision.Support) != 2 {
					t.Fatalf("count projection lost decision or error: %+v", delivery)
				}
				if delivery.SourceEvidence == nil || len(delivery.SourceEvidence.Raw) != 2 {
					t.Fatalf("missing source evidence: %+v", delivery.SourceEvidence)
				}
				for _, record := range delivery.SourceEvidence.Raw {
					if record.Method != methods.MethodGetBlockTransactionCountByHash || string(record.Value) != test.wire || record.Error != "" {
						t.Fatalf("projection changed raw source evidence: %+v", record)
					}
				}
			}
		})
	}
}
