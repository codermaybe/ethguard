package values

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/codermaybe/ethguard/ethapi"
	"github.com/codermaybe/ethguard/internal/jsonsafe"
	"github.com/codermaybe/ethguard/rpc"
)

func TestDecoderNullSafetyBoundaries(t *testing.T) {
	blockHash := ethapi.Hash("0x" + strings.Repeat("11", 32))
	decoders := []struct {
		name      string
		decode    func(json.RawMessage) error
		nullClass error
	}{
		{"block", func(raw json.RawMessage) error { _, err := DecodeBlock(raw); return err }, rpc.ErrNotFound},
		{"block-evidence", func(raw json.RawMessage) error { _, err := DecodeBlockWithEvidence(raw, nil); return err }, rpc.ErrNotFound},
		{"block-admitted", func(raw json.RawMessage) error { _, err := DecodeBlockAdmitted(raw); return err }, rpc.ErrNotFound},
		{"block-header", func(raw json.RawMessage) error { _, err := DecodeBlockHeaderOnly(raw); return err }, rpc.ErrNotFound},
		{"receipt", func(raw json.RawMessage) error { _, err := DecodeReceipt(raw); return err }, rpc.ErrNotFound},
		{"receipt-admitted", func(raw json.RawMessage) error { _, err := DecodeReceiptAdmitted(raw); return err }, rpc.ErrNotFound},
		{"receipts", func(raw json.RawMessage) error { _, err := DecodeReceipts(raw); return err }, rpc.ErrNotFound},
		{"receipt-batch", func(raw json.RawMessage) error { _, _, err := DecodeReceiptBatch(raw); return err }, rpc.ErrNotFound},
		{"receipts-admitted", func(raw json.RawMessage) error { _, err := DecodeReceiptsAdmitted(raw); return err }, rpc.ErrNotFound},
		{"transaction", func(raw json.RawMessage) error { _, _, err := DecodeTransaction(raw); return err }, rpc.ErrNotFound},
		{"transaction-admitted", func(raw json.RawMessage) error { _, _, err := DecodeTransactionAdmitted(raw); return err }, rpc.ErrNotFound},
		{"transaction-in-block", func(raw json.RawMessage) error { _, err := DecodeTransactionInBlock(raw, blockHash, 0); return err }, rpc.ErrNotFound},
		{"transaction-in-block-admitted", func(raw json.RawMessage) error {
			_, err := DecodeTransactionInBlockAdmitted(raw, blockHash, 0)
			return err
		}, rpc.ErrNotFound},
		{"gas", func(raw json.RawMessage) error { _, err := DecodeGasEstimate(raw); return err }, rpc.ErrMalformedResponse},
		{"logs", func(raw json.RawMessage) error { _, err := DecodeLogs(raw); return err }, rpc.ErrMalformedResponse},
		{"logs-admitted", func(raw json.RawMessage) error { _, err := DecodeLogsAdmitted(raw); return err }, rpc.ErrMalformedResponse},
		{"subscription-header", func(raw json.RawMessage) error { _, err := DecodeHeader(raw); return err }, rpc.ErrMalformedResponse},
		{"subscription-log", func(raw json.RawMessage) error { _, err := DecodeLog(raw); return err }, rpc.ErrMalformedResponse},
	}
	oversized := bytes.Repeat([]byte{' '}, int(jsonsafe.MaxBodyBytes)+1)
	copy(oversized[len(oversized)-4:], "null")
	unsafe := []struct {
		name  string
		raw   json.RawMessage
		cause error
	}{
		{"vertical-tab", []byte("\vnull\v"), nil},
		{"nbsp", []byte("\u00a0null\u00a0"), nil},
		{"oversized-padded-null", oversized, jsonsafe.ErrTooLarge},
		{"empty", nil, nil},
		{"decoded-duplicate", []byte(`{"unknown":{"x":1,"\u0078":2}}`), jsonsafe.ErrDuplicateKey},
		{"too-deep", []byte(strings.Repeat("[", jsonsafe.MaxNestingDepth+1) + "0" + strings.Repeat("]", jsonsafe.MaxNestingDepth+1)), jsonsafe.ErrTooDeep},
	}
	for _, decoder := range decoders {
		t.Run(decoder.name, func(t *testing.T) {
			for _, raw := range []json.RawMessage{[]byte("null"), []byte(" \t\r\nnull \n\r\t")} {
				if err := decoder.decode(raw); !errors.Is(err, decoder.nullClass) {
					t.Fatalf("legal null class = %v, want %v", err, decoder.nullClass)
				}
			}
			for _, input := range unsafe {
				t.Run(input.name, func(t *testing.T) {
					err := decoder.decode(input.raw)
					if !errors.Is(err, rpc.ErrMalformedResponse) || errors.Is(err, rpc.ErrNotFound) {
						t.Fatalf("unsafe JSON was interpreted as a method value: %v", err)
					}
					if input.cause != nil && !errors.Is(err, input.cause) {
						t.Fatalf("safety check must precede method shape: %v, want %v", err, input.cause)
					}
				})
			}
		})
	}
}
