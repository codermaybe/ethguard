package methods

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"

	"github.com/codermaybe/ethguard/internal/diagnostics/rpcsample"
	receiptobj "github.com/codermaybe/ethguard/internal/ethobject/receipt"
	"github.com/codermaybe/ethguard/rpc"
)

func TestReceiptSpellingsShareOneCanonicalValue(t *testing.T) {
	raw := sampleReceipt(t)
	reordered := reorderReceipt(t, raw)
	upper := foldReceiptHex(t, raw)
	a := rpc.SourceRef{Name: "a", ID: "a"}
	b := rpc.SourceRef{Name: "b", ID: "b"}
	first := observation(a, string(upper), `{"from":"a"}`)
	second := observation(b, string(reordered), `{"from":"b"}`)

	resolve := func(order []rpc.Observation) rpc.Decision {
		t.Helper()
		decision, err := resolveCanonical(t, receiptRequest(t), adjudication.Corroboration{Floor: 1}, order)
		if err != nil {
			t.Fatal(err)
		}
		if decision.Decision.Status != rpc.Corroborated || !bytes.Contains(decision.Decision.Value, []byte(`"from"`)) {
			t.Fatalf("decision = %s status %v", decision.Decision.Value, decision.Decision.Status)
		}
		return decision.Decision
	}
	forward := resolve([]rpc.Observation{first, second})
	backward := resolve([]rpc.Observation{second, first})
	if !bytes.Equal(forward.Value, backward.Value) {
		t.Fatalf("value changed with order:\n%s\n%s", forward.Value, backward.Value)
	}
	if forward.Representative != a || backward.Representative != b {
		t.Fatalf("representatives = %+v %+v", forward.Representative, backward.Representative)
	}
	if len(forward.Provenance) != 0 || len(backward.Provenance) != 0 {
		t.Fatal("receipt processor unexpectedly supplied admission evidence")
	}
}

func TestReceiptFromDisagreementSplitsTheCluster(t *testing.T) {
	raw := sampleReceipt(t)
	other := replaceReceiptField(t, raw, "from", `"0x0000000000000000000000000000000000000002"`)
	decision, err := resolveCanonical(t, receiptRequest(t), adjudication.Corroboration{Floor: 1}, []rpc.Observation{
		observation(rpc.SourceRef{Name: "a", ID: "a"}, string(raw), ""),
		observation(rpc.SourceRef{Name: "b", ID: "b"}, string(other), ""),
	})
	if !errors.Is(err, rpc.ErrConflict) || decision.Decision.Status != rpc.Unknown {
		t.Fatalf("from disagreement was accepted: decision=%+v err=%v", decision, err)
	}
}

func TestReceiptMissingLogsStaysInTheDenominator(t *testing.T) {
	good := string(sampleReceipt(t))
	other := string(replaceReceiptField(t, sampleReceipt(t), "gasUsed", `"0x1"`))
	incomplete := string(deleteReceiptField(t, sampleReceipt(t), "logs"))
	decision, err := resolveCanonical(t, receiptRequest(t), adjudication.Corroboration{Floor: 2}, []rpc.Observation{
		observation(rpc.SourceRef{Name: "a", ID: "a"}, good, ""),
		observation(rpc.SourceRef{Name: "b", ID: "b"}, good, ""),
		observation(rpc.SourceRef{Name: "d", ID: "d"}, other, ""),
		observation(rpc.SourceRef{Name: "c", ID: "c"}, incomplete, ""),
	})
	if !errors.Is(err, rpc.ErrConflict) {
		t.Fatalf("err = %v, want the floor to hold against the unreduced denominator", err)
	}
	if decision.Decision.Status != rpc.Unknown || len(decision.Decision.Support) != 2 {
		t.Fatalf("status %v support %d", decision.Decision.Status, len(decision.Decision.Support))
	}
	if len(decision.Decision.Faults) != 1 || !strings.Contains(decision.Decision.Faults[0].Error(), "admission:") {
		t.Fatalf("faults = %v", decision.Decision.Faults)
	}
}

func TestReceiptNullEncodesAsNull(t *testing.T) {
	decision, err := resolveCanonical(t, receiptRequest(t), adjudication.Corroboration{Floor: 1}, []rpc.Observation{
		observation(rpc.SourceRef{Name: "a", ID: "a"}, `null`, ""),
		observation(rpc.SourceRef{Name: "b", ID: "b"}, `null`, ""),
	})
	if err != nil || string(decision.Decision.Value) != "null" || decision.Decision.Status != rpc.Corroborated {
		t.Fatalf("null = %s status %v err %v", decision.Decision.Value, decision.Decision.Status, err)
	}
}

func TestReceiptCanonicalBytesDisagreeWithinCluster(t *testing.T) {
	injected := adjudication.Strict(normalizeReceiptObject, adjudication.WithQuorum(1), adjudication.WithCanonicalObject(func(raw json.RawMessage) (json.RawMessage, error) {
		encoded, err := receiptobj.Encode(raw)
		if err != nil {
			return nil, err
		}
		if bytes.Contains(raw, []byte(`"mark"`)) {
			return append(json.RawMessage(nil), append(encoded, ' ')...), nil
		}
		return encoded, nil
	}))
	body := sampleReceipt(t)
	marked := injectReceiptField(t, body, "mark", "1")
	decision, err := injected.(adjudication.CorroboratingResolver).ResolveCorroborated(adjudication.Corroboration{Floor: 1}, []rpc.Observation{
		observation(rpc.SourceRef{Name: "a", ID: "a"}, string(marked), ""),
		observation(rpc.SourceRef{Name: "b", ID: "b"}, string(body), ""),
	})
	if !errors.Is(err, rpc.ErrInvalidCanonicalResult) || !strings.Contains(err.Error(), "result encoding disagrees within cluster") {
		t.Fatalf("err = %v", err)
	}
	if decision.Decision.Status != rpc.Unknown || len(decision.Decision.Value) != 0 {
		t.Fatalf("decision = %s status %v", decision.Decision.Value, decision.Decision.Status)
	}
}

func sampleReceipt(t *testing.T) json.RawMessage {
	t.Helper()
	_, records, err := rpcsample.LoadBatch(filepath.Join("..", "..", "diagnostics", "rpcsample", "testdata", "block-receipt-tx", "2026-09-23"))
	if err != nil {
		t.Fatal(err)
	}
	for _, record := range records {
		if record.RequestID != "receipt-one" || record.Source.ID != "s1" {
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
		return append(json.RawMessage(nil), doc.Result...)
	}
	t.Fatal("receipt sample missing")
	return nil
}

func reorderReceipt(t *testing.T, raw json.RawMessage) json.RawMessage {
	t.Helper()
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil {
		t.Fatal(err)
	}
	keys := []string{"type", "to", "status", "logsBloom", "logs", "gasUsed", "from", "effectiveGasPrice", "cumulativeGasUsed", "contractAddress", "transactionIndex", "transactionHash", "blockNumber", "blockHash"}
	var buf bytes.Buffer
	buf.WriteByte('{')
	for i, key := range keys {
		if i > 0 {
			buf.WriteByte(',')
		}
		encoded, err := json.Marshal(key)
		if err != nil {
			t.Fatal(err)
		}
		buf.Write(encoded)
		buf.WriteByte(':')
		buf.Write(obj[key])
	}
	buf.WriteByte('}')
	return buf.Bytes()
}

func foldReceiptHex(t *testing.T, raw json.RawMessage) json.RawMessage {
	t.Helper()
	var obj map[string]any
	if err := json.Unmarshal(raw, &obj); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"transactionHash", "blockHash", "to", "from"} {
		obj[key] = strings.ToUpper(obj[key].(string))
	}
	out, err := json.Marshal(obj)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func replaceReceiptField(t *testing.T, raw json.RawMessage, key, value string) json.RawMessage {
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

func deleteReceiptField(t *testing.T, raw json.RawMessage, key string) json.RawMessage {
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

func injectReceiptField(t *testing.T, raw json.RawMessage, key, value string) json.RawMessage {
	t.Helper()
	return replaceReceiptField(t, raw, key, value)
}

// Real captured receipt bytes are reused in memory; these benchmarks do not
// introduce provider samples or infer resource limits.
func BenchmarkReceiptCanonicalValue(b *testing.B) {
	raw := benchmarkReceipt(b)
	for _, size := range []int{0, 100, 1000} {
		b.Run(fmt.Sprintf("logs-%d", size), func(b *testing.B) {
			var fields map[string]json.RawMessage
			if err := json.Unmarshal(raw, &fields); err != nil {
				b.Fatal(err)
			}
			var r types.Receipt
			if err := json.Unmarshal(raw, &r); err != nil {
				b.Fatal(err)
			}
			r.Logs = make([]*types.Log, size)
			for i := range r.Logs {
				r.Logs[i] = &types.Log{Address: common.HexToAddress("0x1234"), Topics: []common.Hash{common.HexToHash("0xab")}, Data: make([]byte, 32), BlockNumber: r.BlockNumber.Uint64(), TxHash: r.TxHash, TxIndex: r.TransactionIndex, BlockHash: r.BlockHash, Index: uint(i)}
			}
			r.Bloom = types.CreateBloom(&r)
			// Preserve captured RPC fields such as from and to, which geth's
			// receipt model does not serialize. Only the scaled logs and their
			// matching bloom replace fields in the original object.
			var err error
			fields["logs"], err = json.Marshal(r.Logs)
			if err != nil {
				b.Fatal(err)
			}
			fields["logsBloom"], err = json.Marshal(r.Bloom)
			if err != nil {
				b.Fatal(err)
			}
			body, err := json.Marshal(fields)
			if err != nil {
				b.Fatal(err)
			}
			if _, err := receiptobj.Encode(body); err != nil {
				b.Fatalf("invalid fixture: %v", err)
			}
			b.ReportAllocs()
			b.SetBytes(int64(len(body)))
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				if _, err := receiptobj.Encode(body); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

func benchmarkReceipt(b *testing.B) json.RawMessage {
	b.Helper()
	_, records, err := rpcsample.LoadBatch(filepath.Join("..", "..", "diagnostics", "rpcsample", "testdata", "block-receipt-tx", "2026-09-23"))
	if err != nil {
		b.Fatal(err)
	}
	for _, record := range records {
		if record.RequestID != "receipt-one" || record.Source.ID != "s1" {
			continue
		}
		_, body, err := rpcsample.BodyOf(record)
		if err != nil {
			b.Fatal(err)
		}
		var doc struct {
			Result json.RawMessage `json:"result"`
		}
		if err := json.Unmarshal(body, &doc); err != nil {
			b.Fatal(err)
		}
		return doc.Result
	}
	b.Fatal("receipt sample missing")
	return nil
}

func TestReceiptEncodingOptionalFieldsAndStatusRoot(t *testing.T) {
	raw := sampleReceipt(t)
	for _, name := range []string{"contractAddress", "to", "blobGasUsed", "blobGasPrice", "type"} {
		t.Run(name, func(t *testing.T) {
			missing := deleteReceiptField(t, raw, name)
			encoded, err := receiptobj.Encode(missing)
			if err != nil {
				t.Fatal(err)
			}
			if bytes.Contains(encoded, []byte(`"`+name+`"`)) {
				t.Fatalf("missing optional entered Value: %s", encoded)
			}
			encoded, err = receiptobj.Encode(replaceReceiptField(t, missing, name, "null"))
			if name == "contractAddress" || name == "to" {
				if err != nil || !bytes.Contains(encoded, []byte(`"`+name+`":null`)) {
					t.Fatalf("nullable address lost: %s, %v", encoded, err)
				}
			} else if err == nil {
				t.Fatalf("nonnullable %s accepted null: %s", name, encoded)
			}
		})
	}
	both := replaceReceiptField(t, raw, "root", `"0x`+strings.Repeat("ab", 32)+`"`)
	encoded, err := receiptobj.Encode(both)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(encoded, []byte(`"root"`)) || !bytes.Contains(encoded, []byte(`"status"`)) {
		t.Fatalf("both status and root must survive: %s", encoded)
	}
	rootOnly := deleteReceiptField(t, both, "status")
	encoded, err = receiptobj.Encode(rootOnly)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(encoded, []byte(`"root"`)) || bytes.Contains(encoded, []byte(`"status"`)) {
		t.Fatalf("root = %s", encoded)
	}
	if _, err := receiptobj.Encode(deleteReceiptField(t, rootOnly, "root")); err == nil {
		t.Fatal("missing status and root encoded")
	}
}

func TestReceiptBloomMismatchIsProcessingFault(t *testing.T) {
	raw := replaceReceiptField(t, sampleReceipt(t), "logsBloom", `"0x`+strings.Repeat("00", 255)+`01"`)
	decision, err := resolveCanonical(t, receiptRequest(t), adjudication.Corroboration{Floor: 1}, []rpc.Observation{
		observation(rpc.SourceRef{ID: "a"}, string(raw), ""),
	})
	if !errors.Is(err, rpc.ErrNoValidResponse) || decision.Decision.Status != rpc.Unknown || len(decision.Decision.Faults) != 1 || !strings.Contains(decision.Decision.Faults[0].Error(), "logsBloom disagrees with logs") {
		t.Fatalf("decision = %+v err %v", decision, err)
	}
}

func BenchmarkBlockReceiptsCanonicalValue(b *testing.B) {
	raw := benchmarkReceipt(b)
	for _, count := range []int{0, 1, 100, 1000} {
		b.Run(fmt.Sprintf("receipts-%d", count), func(b *testing.B) {
			rows := make([]json.RawMessage, count)
			for i := range rows {
				rows[i] = raw
			}
			body, err := json.Marshal(rows)
			if err != nil {
				b.Fatal(err)
			}
			b.ReportAllocs()
			b.SetBytes(int64(len(body)))
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				if _, err := receiptobj.EncodeBlock(body); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
