package subscription

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"

	"github.com/codermaybe/ethguard/internal/verification/testkit/protocoloracle"
	"github.com/codermaybe/ethguard/rpc"
)

// Content proof pins admission stages, error order, and signed transaction output
// independently of the block admission and encoding implementations.
func TestContentBlockAdmissionContract(t *testing.T) {
	f := makeLogsBlock(t, nil, 100, 1, 1)
	for _, tc := range []struct {
		name      string
		wantError string
		malformed bool
	}{
		{name: "valid"},
		{name: "escaped"},
		{name: "extension"},
		{"missing size", "rpc: malformed response: block shape: response Block: missing required field size", true},
		{"header before shape", "rpc: malformed response: block header: header: wire hash disagrees with computed header hash", true},
		{"request hash", "rpc: malformed response: block hash does not match requested hash", true},
		{"transaction root", "rpc: malformed response: transactions root mismatch", true},
		{"signature", "rpc: malformed response: transaction 0: rpc: malformed response: transaction payload: transaction: invalid signature values", true},
		{"hash-only", "rpc: malformed response: transactions are hash-only", true},
		{"null", "ethguard: full block has no transaction list: <nil>", false},
		{"spaced null", "rpc: malformed response: block header: response Header: expected a non-null object", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw := bytes.Clone(f.block)
			var fields map[string]any
			if err := json.Unmarshal(raw, &fields); err != nil {
				t.Fatal(err)
			}
			wantHead := f.head
			switch tc.name {
			case "extension":
				fields["provider"] = map[string]any{"opaque": "kept as source evidence"}
			case "missing size":
				delete(fields, "size")
			case "header before shape":
				fields["hash"] = common.Hash{}.Hex()
				delete(fields, "size")
			case "request hash":
				wantHead = types.CopyHeader(f.head)
				wantHead.Extra = []byte("different selected head")
			case "transaction root":
				fields["transactions"] = []any{}
			case "signature":
				fields["transactions"].([]any)[0].(map[string]any)["v"] = "0x0"
			case "hash-only":
				fields["transactions"] = []any{f.txs[0].Hash().Hex()}
			}
			raw = logsJSON(t, fields)
			switch tc.name {
			case "escaped":
				raw = json.RawMessage(strings.ReplaceAll(string(raw), `"0x`, `"\u0030x`))
			case "null":
				raw = json.RawMessage(`null`)
			case "spaced null":
				raw = json.RawMessage(` null `)
			}
			got, err := verifyBlockTransactions(t.Context(), protocoloracle.Header(t, wantHead), raw, nil)
			if tc.wantError == "" {
				if err != nil {
					t.Fatalf("valid content rejected: %v", err)
				}
			} else if err == nil || err.Error() != tc.wantError {
				t.Fatalf("content error = %v, want %q", err, tc.wantError)
			}
			if errors.Is(err, rpc.ErrMalformedResponse) != tc.malformed {
				t.Fatalf("malformed classification = %v, want %v", err, tc.malformed)
			}
			if err != nil {
				if got != nil {
					t.Fatal("failed proof returned transactions")
				}
				return
			}
			if len(got) != len(f.txs) {
				t.Fatal("subscription changed transaction count")
			}
			for i, tx := range got {
				gotBytes, err := tx.MarshalBinary()
				if err != nil {
					t.Fatal(err)
				}
				wantBytes, err := f.txs[i].MarshalBinary()
				if err != nil {
					t.Fatal(err)
				}
				if !bytes.Equal(gotBytes, wantBytes) {
					t.Fatal("subscription changed canonical transaction payloads")
				}
			}
		})
	}
}

func TestContentBlockUsesOnlySuppliedSourceForUncles(t *testing.T) {
	uncle := makeLogsBlock(t, nil, 7, 1).head
	f := newLogsBlockPayloadTemplate(t, 1, false).block(t, nil, 9, uncle)
	head, raw := f.head, f.block
	calls := 0
	call := func(_ context.Context, method string, params []any) (json.RawMessage, error) {
		calls++
		if method != "eth_getUncleByBlockHashAndIndex" || len(params) != 2 || params[0] != head.Hash().Hex() || params[1] != "0x0" {
			t.Fatalf("uncle escaped the selected source context: %s %v", method, params)
		}
		return testHeader(uncle), nil
	}
	txs, err := verifyBlockTransactions(t.Context(), protocoloracle.Header(t, head), raw, call)
	if err != nil || txs == nil || len(txs) != 0 || calls != 1 {
		t.Fatalf("historical content proof: txs=%v calls=%d err=%v", txs, calls, err)
	}
	if _, err := verifyBlockTransactions(t.Context(), protocoloracle.Header(t, head), raw, nil); !errors.Is(err, rpc.ErrMalformedResponse) || !strings.Contains(err.Error(), "uncle loader unavailable") {
		t.Fatalf("uncle proof accepted without the supplied source: %v", err)
	}
}

func TestContentBlockSupplierDecodePermit(t *testing.T) {
	payload := newLogsBlockPayloadTemplate(t, 1, false, 1)
	uncles := []*types.Header{makeLogsBlock(t, nil, 7, 1).head, makeLogsBlock(t, nil, 8, 2).head}
	fetchErr := errors.New("uncle fetch failed")
	type testCase struct {
		name   string
		count  int
		err    error
		reason ContentReason
	}
	run := func(t *testing.T, consumer string, tc testCase) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		block := payload.block(t, nil, 9, uncles[:tc.count]...)
		header := protocoloracle.Header(t, block.head)
		source, _ := newHeadSource("a")
		epochs, err := NewEpochGate([]string{source.ID()})
		if err != nil {
			t.Fatal(err)
		}
		epoch, err := epochs.Open(source.ID())
		if err != nil {
			t.Fatal(err)
		}
		supplier := ObjectSupplier{Epoch: epoch, Acquisition: ByHash, RequestID: 1}
		head := &HeadSubscription{epochs: epochs}
		budget := NewMemoryBudget(0)
		slot := make(chan int, 1)
		attempts, calls := 0, 0
		fetching := false
		hooks := RuntimeHooks{
			FetchGate: func(context.Context) (func(), error) {
				if len(slot) != 0 {
					t.Fatal("waiting for fetch admission with the only decode slot")
				}
				fetching = true
				return func() { fetching = false }, nil
			},
			DecodeGate: func(ctx context.Context) (func(), error) {
				if fetching {
					t.Fatal("decoding while holding fetch admission")
				}
				attempts++
				if attempts == 2 && errors.Is(tc.err, rpc.ErrMemoryBudget) {
					return nil, rpc.ErrMemoryBudget
				}
				id := attempts
				select {
				case slot <- id:
					return func() {
						if len(slot) == 0 || <-slot != id {
							t.Fatal("released an unowned decode slot")
						}
					}, nil
				case <-ctx.Done():
					return nil, ctx.Err()
				}
			},
		}
		lookup := logsFixtureLookup(t, block)
		src := &headLookupSource{source, func(ctx context.Context, method string, args ...any) (json.RawMessage, error) {
			if !fetching || len(slot) != 0 || budget.Used() == 0 {
				t.Fatalf("wrong gate or workspace ownership during %s", method)
			}
			if method != "eth_getUncleByBlockHashAndIndex" {
				if method == "eth_getBlockReceipts" && (tc.err != nil || consumer != "logs" || attempts != tc.count+1) {
					t.Fatal("fetched receipts before finishing block proof")
				}
				return lookup(ctx, method, args...)
			}
			if calls >= tc.count || len(args) != 2 || args[0] != block.head.Hash().Hex() || args[1] != fmt.Sprintf("0x%x", calls) {
				t.Fatalf("unexpected uncle lookup: %v", args)
			}
			calls++
			switch {
			case errors.Is(tc.err, fetchErr):
				return nil, fetchErr
			case errors.Is(tc.err, context.Canceled):
				// Another decoder wins the slot during the network call.
				// Cancel only once this supplier is blocked reacquiring it.
				slot <- 0
				go func() { synctest.Wait(); cancel() }()
			case errors.Is(tc.err, rpc.ErrMemoryBudget):
				return json.RawMessage(`null`), nil // Must not decode before readmission.
			}
			return testHeader(uncles[calls-1]), nil
		}}
		var reason ContentReason
		if consumer == "logs" {
			s := &LogsSubscription{policy: testLogsPolicy(), contentSubscription: &contentSubscription[LogsEvent]{
				head: head, budget: budget, hooks: hooks, life: ctx,
			}}
			got := s.fetchSupplier(ctx, src, header, supplier)
			err, reason = got.err, got.reason
			if err == nil {
				if got.supplier != supplier || len(got.logs) != 1 || string(got.logs[0].TransactionHash) != block.txs[0].Hash().Hex() || got.release == nil {
					t.Fatalf("incomplete log proof: %+v", got)
				}
				got.release()
			} else if got.logs != nil || got.release != nil {
				t.Fatal("failed proof returned logs or ownership")
			}
		} else {
			s := &ReceiptsSubscription{policy: testReceiptsPolicy(), contentSubscription: &contentSubscription[ReceiptsEvent]{
				head: head, budget: budget, hooks: hooks, life: ctx,
			}}
			got := s.fetchTransactionSupplier(ctx, src, header, supplier)
			err, reason = got.err, got.reason
			if err == nil {
				if got.supplier != supplier || len(got.txs) != 1 || got.txs[0].Hash().Hex() != block.txs[0].Hash().Hex() || got.hold == nil {
					t.Fatalf("incomplete transaction proof: %+v", got)
				}
				got.hold.drop()
			} else if got.txs != nil || got.hold != nil {
				t.Fatal("failed proof returned transactions or ownership")
			}
		}
		if !errors.Is(err, tc.err) || reason != tc.reason || calls != tc.count {
			t.Fatalf("err=%v reason=%v uncle calls=%d", err, reason, calls)
		}
		if err == nil {
			want := 1 + tc.count
			if consumer == "logs" {
				want++ // Receipt proof.
			}
			if attempts != want {
				t.Fatalf("decode admissions=%d, want %d", attempts, want)
			}
		}
		if errors.Is(tc.err, context.Canceled) && (len(slot) != 1 || <-slot != 0) {
			t.Fatal("canceled supplier released another decoder's slot")
		}
		if fetching || len(slot) != 0 || budget.Used() != 0 {
			t.Fatalf("leaked resources: fetching=%v decoding=%d bytes=%d", fetching, len(slot), budget.Used())
		}
	}
	for _, consumer := range []string{"logs", "receipts"} {
		for _, tc := range []testCase{
			{"no uncles", 0, nil, ContentVerified},
			{"two uncles", 2, nil, ContentVerified},
			{"fetch failure", 1, fetchErr, ContentInvalid},
			{"reacquire refused", 1, rpc.ErrMemoryBudget, ContentRequestFailure},
			{"reacquire canceled", 1, context.Canceled, ContentRequestCanceled},
		} {
			t.Run(consumer+"/"+tc.name, func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) { run(t, consumer, tc) })
			})
		}
	}
}
