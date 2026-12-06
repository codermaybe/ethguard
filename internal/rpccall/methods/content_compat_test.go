package methods

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/codermaybe/ethguard/internal/diagnostics/rpcsample"
	"github.com/codermaybe/ethguard/rpc"
)

func TestRealShapesAgreeAfterPruneAndCaseFold(t *testing.T) {
	blocks := sampleResults(t, "block-receipt-tx", "block-filled-number")
	left, err := normalizeBlockIdentity(blocks[0])
	if err != nil {
		t.Fatal(err)
	}
	right, err := normalizeBlockIdentity(blocks[1])
	if err != nil {
		t.Fatal(err)
	}
	if left != right {
		t.Fatalf("block identity diverged: %s vs %s", left, right)
	}
	withVendor := injectField(t, blocks[0], "vendorExtension", `"nope"`)
	folded := legalAddressVariant(t, withVendor)
	got, err := normalizeBlockIdentity(folded)
	if err != nil {
		t.Fatal(err)
	}
	if got != left {
		t.Fatalf("vendor field or hex case changed block identity: %s vs %s", got, left)
	}

	receipts := sampleResults(t, "block-receipt-tx", "receipt-one")
	receiptKey := mustNormalize(t, normalizeReceiptObject, receipts[0])
	if mustNormalize(t, normalizeReceiptObject, receipts[1]) != receiptKey {
		t.Fatal("receipt sources diverged after pruning")
	}
	if mustNormalize(t, normalizeReceiptObject, legalAddressVariant(t, injectField(t, receipts[0], "vendorExtension", "1"))) != receiptKey {
		t.Fatal("vendor field or hex case changed the receipt key")
	}

	txs := sampleResults(t, "block-receipt-tx", "tx-one")
	txKey := mustNormalize(t, normalizeTransactionByHash, txs[0])
	if mustNormalize(t, normalizeTransactionByHash, txs[1]) != txKey {
		t.Fatal("transaction sources diverged after pruning")
	}
	if !bytes.Contains(txs[0], []byte(`"blockTimestamp"`)) || !bytes.Contains(txs[1], []byte(`"blockTimestamp"`)) {
		t.Fatal("capture lost blockTimestamp; both sources carried it")
	}
	if mustNormalize(t, normalizeTransactionByHash, legalAddressVariant(t, injectField(t, txs[0], "vendorExtension", `"extra"`))) != txKey {
		t.Fatal("vendor field or hex case changed the transaction key")
	}
}

func TestMissingRequiredFieldsStayOutOfAdmission(t *testing.T) {
	receipt := deleteField(t, sampleResults(t, "block-receipt-tx", "receipt-one")[0], "logs")
	req := rpc.Request{Method: MethodGetTransactionReceipt, Params: []any{txHash(t, sampleResults(t, "block-receipt-tx", "receipt-one")[0])}}
	_, err := processCanonicalRawForTest(context.Background(), processReceipt, req, receipt, nil)
	if !errors.Is(err, rpc.ErrMalformedResponse) {
		t.Fatalf("err = %v, want ErrMalformedResponse", err)
	}
	if errors.Is(err, rpc.ErrConflict) || errors.Is(err, rpc.ErrNoValidResponse) || errors.Is(err, rpc.ErrInvalidRequest) {
		t.Fatalf("missing field swallowed as %v", err)
	}
	// A comparison value requires the same complete official shape.
	if _, err := normalizeReceiptObject(receipt); err == nil {
		t.Fatal("incomplete official receipt acquired a comparison value")
	}

	tx := deleteField(t, sampleResults(t, "block-receipt-tx", "tx-one")[0], "from")
	txReq := rpc.Request{Method: MethodGetTransactionByHash, Params: []any{txHash(t, sampleResults(t, "block-receipt-tx", "tx-one")[0])}}
	_, err = processCanonicalRawForTest(context.Background(), processTransactionByHash, txReq, tx, nil)
	if !errors.Is(err, rpc.ErrMalformedResponse) {
		t.Fatalf("tx err = %v, want ErrMalformedResponse", err)
	}
}

func TestAdmitDoesNotChangeComparisonKey(t *testing.T) {
	raw := sampleResults(t, "block-receipt-tx", "receipt-one")[0]
	before := mustNormalize(t, normalizeReceiptObject, raw)
	req := rpc.Request{Method: MethodGetTransactionReceipt, Params: []any{txHash(t, raw)}}
	if _, err := processCanonicalRawForTest(context.Background(), processReceipt, req, raw, nil); err != nil {
		t.Fatal(err)
	}
	if mustNormalize(t, normalizeReceiptObject, raw) != before {
		t.Fatal("admission changed the receipt comparison key")
	}
}

func TestNullAnswersStayDistinct(t *testing.T) {
	if got, err := normalizeBlockIdentity(json.RawMessage("null")); err != nil || got != "null" {
		t.Fatalf("block null = %q, %v", got, err)
	}
	if _, err := normalizeLogs(json.RawMessage("null")); err == nil {
		t.Fatal("log null must not be a comparable answer")
	}
	if got := mustNormalize(t, normalizeReceiptObject, json.RawMessage("null")); got != "null" {
		t.Fatalf("receipt null = %q", got)
	}
	empty := mustNormalize(t, normalizeBlockReceiptList, sampleResults(t, "block-receipt-tx", "receipts-empty")[0])
	if empty == "null" {
		t.Fatal("empty receipt array collapsed into null")
	}
	if got := mustNormalize(t, normalizeTransactionByHash, json.RawMessage("null")); got != "null" {
		t.Fatalf("transaction null = %q", got)
	}
	if got := mustNormalize(t, normalizeTransactionByHash, sampleResults(t, "block-receipt-tx", "tx-one")[0]); got == "null" {
		t.Fatal("transaction object collapsed into null")
	}
}

func TestEmptyBlockUnclesAreLegalAndForeignBlockIsRejected(t *testing.T) {
	empty := sampleResults(t, "block-receipt-tx", "block-empty-hash")[0]
	filled := sampleResults(t, "block-receipt-tx", "block-filled-hash")[0]
	var head struct {
		Hash string `json:"hash"`
	}
	if err := json.Unmarshal(empty, &head); err != nil {
		t.Fatal(err)
	}
	plan := compiledPlan(t, MethodGetBlockByHash)
	if _, err := processCanonicalRawForTest(context.Background(), plan.Canonical.Process, rpc.Request{Method: MethodGetBlockByHash, Params: []any{head.Hash, true}}, empty, nil); err != nil {
		t.Fatalf("empty uncle list and empty transaction list must be legal: %v", err)
	}
	var other struct {
		Hash string `json:"hash"`
	}
	if err := json.Unmarshal(filled, &other); err != nil {
		t.Fatal(err)
	}
	_, err := processCanonicalRawForTest(context.Background(), plan.Canonical.Process, rpc.Request{Method: MethodGetBlockByHash, Params: []any{other.Hash, true}}, empty, nil)
	if !errors.Is(err, rpc.ErrMalformedResponse) {
		t.Fatalf("foreign block content err = %v, want ErrMalformedResponse", err)
	}
	if errors.Is(err, rpc.ErrConflict) || errors.Is(err, rpc.ErrNoValidResponse) || errors.Is(err, rpc.ErrInvalidRequest) {
		t.Fatalf("impersonation swallowed as %v", err)
	}
	tampered := injectField(t, empty, "uncles", `["0x`+strings.Repeat("ab", 32)+`"]`)
	_, err = processCanonicalRawForTest(context.Background(), plan.Canonical.Process, rpc.Request{Method: MethodGetBlockByHash, Params: []any{head.Hash, true}}, tampered, nil)
	if !errors.Is(err, rpc.ErrMalformedResponse) {
		t.Fatalf("non-empty uncles for an empty root: %v", err)
	}
}

func TestReceiptFromAnotherTransactionIsRejected(t *testing.T) {
	raw := sampleResults(t, "block-receipt-tx", "receipt-one")[0]
	// The captured tx and its receipt share a hash (txHash parses it, which
	// also verifies the fixture); substitute a different hash.
	_ = txHash(t, sampleResults(t, "block-receipt-tx", "tx-one")[0])
	other := "0x" + strings.Repeat("12", 32)
	_, err := processCanonicalRawForTest(context.Background(), processReceipt, rpc.Request{Method: MethodGetTransactionReceipt, Params: []any{other}}, raw, nil)
	if !errors.Is(err, rpc.ErrMalformedResponse) {
		t.Fatalf("err = %v, want ErrMalformedResponse", err)
	}
	if errors.Is(err, rpc.ErrConflict) || errors.Is(err, rpc.ErrNoValidResponse) || errors.Is(err, rpc.ErrInvalidRequest) {
		t.Fatalf("receipt impersonation swallowed as %v", err)
	}
	rows := json.RawMessage("[" + string(raw) + "]")
	var block struct {
		Hash   string `json:"hash"`
		Number string `json:"number"`
	}
	if err := json.Unmarshal(sampleResults(t, "block-receipt-tx", "block-filled-number")[0], &block); err != nil {
		t.Fatal(err)
	}
	_, err = processCanonicalRawForTest(context.Background(), processBlockReceipts, rpc.Request{Method: MethodGetBlockReceipts, Params: []any{block.Hash}}, json.RawMessage("[]"), nil)
	if err != nil {
		t.Fatalf("empty receipt array for a real block hash must stay legal: %v", err)
	}
	_, err = processCanonicalRawForTest(context.Background(), processBlockReceipts, rpc.Request{Method: MethodGetBlockReceipts, Params: []any{"0x" + strings.Repeat("34", 32)}}, rows, nil)
	if !errors.Is(err, rpc.ErrMalformedResponse) {
		t.Fatalf("receipts of another block: %v", err)
	}
}

func TestWireNormalizeDoesNotRejectUnknownFields(t *testing.T) {
	raw := injectField(t, sampleResults(t, "block-receipt-tx", "receipt-one")[0], "vendorExtension", `{"nested":true}`)
	key, err := normalizeReceiptObject(raw)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(key, "vendorExtension") {
		t.Fatal("prune kept an unknown field")
	}
}

func sampleResults(t *testing.T, dir, requestID string) []json.RawMessage {
	t.Helper()
	_, records, err := rpcsample.LoadBatch(filepath.Join("..", "..", "diagnostics", "rpcsample", "testdata", dir, "2026-09-23"))
	if err != nil {
		t.Fatal(err)
	}
	var out []json.RawMessage
	for _, record := range records {
		if record.RequestID != requestID {
			continue
		}
		_, body, err := rpcsample.BodyOf(record)
		if err != nil {
			t.Fatal(err)
		}
		var doc struct {
			Result json.RawMessage `json:"result"`
		}
		if err := json.Unmarshal(body, &doc); err != nil {
			t.Fatal(err)
		}
		out = append(out, doc.Result)
	}
	if len(out) < 2 {
		t.Fatalf("%s/%s: got %d results", dir, requestID, len(out))
	}
	return out
}

func mustNormalize(t *testing.T, fn func(json.RawMessage) (string, error), raw json.RawMessage) string {
	t.Helper()
	got, err := fn(raw)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func injectField(t *testing.T, raw json.RawMessage, key, value string) json.RawMessage {
	t.Helper()
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil {
		t.Fatal(err)
	}
	obj[key] = json.RawMessage(value)
	out, err := json.Marshal(obj)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func deleteField(t *testing.T, raw json.RawMessage, key string) json.RawMessage {
	t.Helper()
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil {
		t.Fatal(err)
	}
	delete(obj, key)
	out, err := json.Marshal(obj)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func legalAddressVariant(t *testing.T, raw json.RawMessage) json.RawMessage {
	t.Helper()
	var value any
	if err := json.Unmarshal(raw, &value); err != nil {
		t.Fatal(err)
	}
	upperAddresses(&value)
	out, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func upperAddresses(value *any) {
	switch item := (*value).(type) {
	case map[string]any:
		for key, child := range item {
			if text, ok := child.(string); ok && (key == "address" || key == "from" || key == "to" || key == "miner") && strings.HasPrefix(text, "0x") {
				item[key] = "0x" + strings.ToUpper(text[2:])
				continue
			}
			upperAddresses(&child)
			item[key] = child
		}
	case []any:
		for i := range item {
			upperAddresses(&item[i])
		}
	}
}

func txHash(t *testing.T, raw json.RawMessage) string {
	t.Helper()
	var doc struct {
		Hash            string `json:"hash"`
		TransactionHash string `json:"transactionHash"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	if doc.TransactionHash != "" {
		return doc.TransactionHash
	}
	return doc.Hash
}
