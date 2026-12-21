package client

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/codermaybe/ethguard/ethapi"
	"github.com/codermaybe/ethguard/internal/rpccall/methods"
	"github.com/codermaybe/ethguard/rpc"
)

func TestTransactionSenderReadsAgainWithIndependentCapture(t *testing.T) {
	raw, err := os.ReadFile("../ethobject/transaction/testdata/tx-one-mainnet-1559.json")
	if err != nil {
		t.Fatal(err)
	}
	var block struct{ BlockHash ethapi.Hash }
	if err := json.Unmarshal(raw, &block); err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	reply := func(_ context.Context, method string, _ ...any) rpc.Response {
		if method != methods.MethodGetTransactionByBlockHashAndIndex {
			t.Errorf("unexpected method %s", method)
		}
		if calls.Add(1) <= 2 {
			return sampleResult(raw)
		}
		return sampleResult(json.RawMessage(`null`))
	}
	client := sampleClient(t, time.Second, reply, reply)
	ctx, first := WithResult(t.Context())
	tx, result, err := client.TransactionInBlock(ctx, block.BlockHash, 0)
	if err != nil || tx == nil || !result.IsCorroborated() || calls.Load() != 2 {
		t.Fatalf("indexed read: %+v, %v, calls=%d", result, err, calls.Load())
	}
	ctx, second := WithResult(t.Context())
	sender, lookup, err := client.TransactionSender(ctx, tx, block.BlockHash, 0)
	if sender != "" || !errors.Is(err, rpc.ErrNotFound) || !lookup.IsCorroborated() || calls.Load() != 4 {
		t.Fatalf("fresh sender read: %s, %+v, %v, calls=%d", sender, lookup, err, calls.Load())
	}
	captured, ok, captureErr := second.Result()
	if !ok || captureErr != nil || !sameErrorIdentity(captured.Err, err) || !captured.IsCorroborated() || string(captured.Decision.Value) != "null" {
		t.Fatalf("sender capture: %+v, %v", captured, captureErr)
	}
	original, ok, captureErr := first.Result()
	if !ok || captureErr != nil || original.Err != nil || !original.IsCorroborated() || string(original.Decision.Value) != string(result.Decision.Value) {
		t.Fatalf("indexed read capture changed: %+v, %v", original, captureErr)
	}
}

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
