package block

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"math/big"
	"strings"
	"testing"

	"github.com/codermaybe/ethguard/internal/jsonsafe"
	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/internal/rpcschema/codec"
	"github.com/codermaybe/ethguard/internal/rpcschema/conformance"
	"github.com/codermaybe/ethguard/internal/rpcschema/spec"
	"github.com/codermaybe/ethguard/rpc"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/trie"
)

func TestFullBlockDocumentHandoffPreservesCanonicalValue(t *testing.T) {
	raw, req := completeBlock(t)
	full, err := AdmitBlock(t.Context(), req, raw, true, nil)
	if err != nil {
		t.Fatal(err)
	}
	view, err := jsonsafe.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	document, evidence, err := AdmitBlockDocumentChecked(t.Context(), req, view, true, nil)
	if err != nil {
		t.Fatal(err)
	}
	copied := document
	raw[0] = 'x'
	result, err := adjudication.NewCanonicalResultDocument(document, evidence)
	if err != nil || !bytes.Equal(result.Value(), full.Canonical()) || !bytes.Equal(result.Evidence(), full.UncleEvidence()) {
		t.Fatalf("document changed admitted value or evidence: %v", err)
	}
	if again, err := adjudication.NewCanonicalResultDocument(copied, nil); !again.IsZero() || !errors.Is(err, rpc.ErrInvalidCanonicalResult) {
		t.Fatalf("copied document transferred the value twice: %v", err)
	}
}

func TestFullBlockDocumentFailureDoesNotExposeWriterOutput(t *testing.T) {
	raw, req := completeBlock(t)
	for _, tc := range []struct {
		name string
		raw  json.RawMessage
		req  rpc.Request
		want string
	}{
		{"shape", json.RawMessage(`{}`), req, "block header"},
		{"binding", raw, rpc.Request{Params: []any{common.HexToHash("0xbeef").Hex(), true}}, "block hash does not match requested hash"},
		{"signature", mutateBlock(t, raw, func(_ map[string]json.RawMessage, tx map[string]json.RawMessage) {
			tx["r"] = json.RawMessage(`"0x0"`)
		}), req, "transaction 0:"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			view, err := jsonsafe.Parse(tc.raw)
			if err != nil {
				t.Fatal(err)
			}
			document, evidence, err := AdmitBlockDocumentChecked(t.Context(), tc.req, view, true, nil)
			if !errors.Is(err, rpc.ErrMalformedResponse) || !strings.Contains(err.Error(), tc.want) || evidence != nil {
				t.Fatalf("failed document admission changed attribution or returned evidence: %s, %v", evidence, err)
			}
			if value, ok := document.Take(); ok || value != nil {
				t.Fatal("failed admission exposed unverified canonical bytes")
			}
		})
	}
}

func TestFullBlockLaterTransactionShapePrecedesEarlierProtocolFailure(t *testing.T) {
	raw, req := completeBenchmarkBlock(t, 2)
	var fields map[string]json.RawMessage
	var rows []map[string]json.RawMessage
	mustPipelineJSON(t, raw, &fields)
	mustPipelineJSON(t, fields["transactions"], &rows)
	rows[0]["r"] = json.RawMessage(`"0x0"`)
	fields["transactions"] = marshalBlockBenchmarkValue(t, rows)
	raw = marshalBlockBenchmarkValue(t, fields)
	// With the later transaction intact, the first mutation must reach the
	// protocol stage. The combined case below cannot pass on a shape-only
	// fixture that never had an earlier protocol failure to prioritize.
	if full, err := AdmitBlock(t.Context(), req, raw, true, nil); full != nil || !errors.Is(err, rpc.ErrMalformedResponse) || !strings.Contains(err.Error(), "transaction 0:") || strings.Contains(err.Error(), "block shape") {
		t.Fatalf("first transaction mutation did not establish a protocol failure: %v", err)
	}
	delete(rows[1], "from")
	fields["transactions"] = marshalBlockBenchmarkValue(t, rows)
	raw = marshalBlockBenchmarkValue(t, fields)
	view, err := jsonsafe.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	// The retained pre-pipeline Project + typed constructor is an independent
	// shape oracle. Union diagnostics need not expose the missing inner field.
	_, shapeErr := prepareBlockChecked(view)
	if shapeErr == nil {
		t.Fatal("later transaction mutation did not establish a complete-shape failure")
	}
	full, err := AdmitBlock(t.Context(), req, raw, true, nil)
	if full != nil || !errors.Is(err, rpc.ErrMalformedResponse) || err.Error() != malformed("block shape", shapeErr).Error() {
		t.Fatalf("earlier protocol check overtook complete shape validation: %v", err)
	}
	// Header validation still precedes even the full-block shape check.
	fields["hash"] = marshalBlockBenchmarkValue(t, common.HexToHash("0xdead").Hex())
	if _, err := AdmitBlock(t.Context(), req, marshalBlockBenchmarkValue(t, fields), true, nil); err == nil || !strings.Contains(err.Error(), "block header") {
		t.Fatalf("body shape overtook header failure: %v", err)
	}
}

func TestFullBlockBindingPrecedesTransactionProtocolFailure(t *testing.T) {
	raw, req := completeBlock(t)
	raw = mutateBlock(t, raw, func(_ map[string]json.RawMessage, tx map[string]json.RawMessage) {
		tx["r"] = json.RawMessage(`"0x0"`)
	})
	for _, byHash := range []bool{true, false} {
		request := req
		request.Params = []any{"0x9", true}
		want := "block number does not match requested number"
		if byHash {
			request.Params[0] = common.HexToHash("0xbeef").Hex()
			want = "block hash does not match requested hash"
		}
		if _, err := AdmitBlock(t.Context(), request, raw, byHash, nil); err == nil || !strings.Contains(err.Error(), want) || strings.Contains(err.Error(), "invalid signature") {
			t.Fatalf("transaction protocol overtook request binding: %v", err)
		}
	}
}

func TestFullBlockCanonicalPipelineMatchesRetainedOracleForEveryTransactionBranch(t *testing.T) {
	branches := map[string]map[string]json.RawMessage{}
	err := fs.WalkDir(spec.VectorsFS(), "vectors/eth_getTransactionByHash", func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() || !strings.HasSuffix(path, ".io") {
			return nil
		}
		vectors, err := conformance.ParseVector(spec.VectorsFS(), path)
		if err != nil {
			return err
		}
		for _, vector := range vectors {
			if len(vector.Error) != 0 {
				continue
			}
			var fields map[string]json.RawMessage
			mustPipelineJSON(t, vector.Result, &fields)
			branches[string(fields["type"])] = fields
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	rows := make([]map[string]json.RawMessage, 5)
	txs := make(types.Transactions, len(rows))
	for i := range rows {
		rows[i] = branches[fmt.Sprintf(`"0x%x"`, i)]
		if rows[i] == nil {
			t.Fatalf("no official vector for transaction type %d", i)
		}
		txs[i] = new(types.Transaction)
		if err := txs[i].UnmarshalJSON(marshalBlockBenchmarkValue(t, rows[i])); err != nil {
			t.Fatal(err)
		}
	}
	head := &types.Header{UncleHash: types.EmptyUncleHash, TxHash: types.DeriveSha(txs, trie.NewStackTrie(nil)), Difficulty: big.NewInt(1), Number: big.NewInt(8), GasLimit: 30000000, Time: 12}
	for i, row := range rows {
		row["blockHash"] = marshalBlockBenchmarkValue(t, head.Hash().Hex())
		row["blockNumber"], row["blockTimestamp"] = json.RawMessage(`"0x8"`), json.RawMessage(`"0xc"`)
		row["transactionIndex"] = marshalBlockBenchmarkValue(t, fmt.Sprintf("0x%x", i))
		row["vendor"] = json.RawMessage(`{ "preserve":1e0 }`)
	}
	var fields map[string]json.RawMessage
	mustPipelineJSON(t, marshalBlockBenchmarkValue(t, head), &fields)
	fields["transactions"] = marshalBlockBenchmarkValue(t, rows)
	fields["uncles"], fields["size"] = json.RawMessage(`[]`), json.RawMessage(`"0x123"`)
	fields["vendor"] = json.RawMessage(`[ { "n":1e0 } ]`)
	raw := marshalBlockBenchmarkValue(t, fields)
	before := bytes.Clone(raw)
	view, err := jsonsafe.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	model, err := prepareBlockChecked(view)
	if err != nil {
		t.Fatal(err)
	}
	want, err := codec.MarshalNoEscape(model) // Retained typed encoder oracle.
	if err != nil {
		t.Fatal(err)
	}
	full, err := AdmitBlock(t.Context(), rpc.Request{Params: []any{head.Hash().Hex(), true}}, raw, true, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(want, full.Canonical()) || !bytes.Equal(before, raw) {
		t.Fatal("per-transaction pipeline changed canonical bytes or mutated source bytes")
	}
	for i := range raw {
		raw[i] = 'x'
	}
	if !bytes.Equal(want, full.Canonical()) {
		t.Fatal("source mutation reached privately owned canonical output")
	}
	got, err := full.Transactions()
	if err != nil || len(got) != len(txs) {
		t.Fatalf("independent content delivery failed: %v", err)
	}
	for i := range txs {
		want, err := txs[i].MarshalBinary()
		if err != nil {
			t.Fatal(err)
		}
		actual, err := got[i].MarshalBinary()
		if err != nil || !bytes.Equal(actual, want) {
			t.Fatalf("transaction branch %d changed signed payload: %v", i, err)
		}
	}
}

func TestFullBlockWithdrawalShapePresenceAndUnknownMembers(t *testing.T) {
	withdrawal := &types.Withdrawal{Index: 1, Validator: 2, Address: common.HexToAddress("0x1234"), Amount: 3}
	root := types.DeriveSha(types.Withdrawals{withdrawal}, trie.NewStackTrie(nil))
	for _, tc := range []struct {
		name, withdrawals, failure string
		fork                       bool
	}{
		{"before fork absent", "", "", false},
		{"before fork null", "null", "block shape", false},
		{"before fork array", "[]", "withdrawals supplied before withdrawals fork", false},
		{"fork absent", "", "withdrawals missing for header commitment", true},
		{"fork null", "null", "block shape", true},
		{"fork empty", "[]", "withdrawals root mismatch", true},
		{"fork null item", "[null]", "block shape", true},
		{"fork unknown", `[{"index":"0x1","validatorIndex":"0x2","address":"0x0000000000000000000000000000000000001234","amount":"0x3","vendor":{ "n":1e0 }}]`, "", true},
		{"fork protocol width", `[{"index":"0x1","validatorIndex":"0x2","address":"0x0000000000000000000000000000000000001234","amount":"0x10000000000000000"}]`, "block body", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			head := &types.Header{UncleHash: types.EmptyUncleHash, TxHash: types.EmptyTxsHash, Difficulty: big.NewInt(1), Number: big.NewInt(8), GasLimit: 30000000, Time: 12}
			if tc.fork {
				head.WithdrawalsHash = &root
			}
			var fields map[string]json.RawMessage
			mustPipelineJSON(t, marshalBlockBenchmarkValue(t, head), &fields)
			fields["transactions"], fields["uncles"], fields["size"] = json.RawMessage(`[]`), json.RawMessage(`[]`), json.RawMessage(`"0x123"`)
			if tc.withdrawals != "" {
				fields["withdrawals"] = json.RawMessage(tc.withdrawals)
			}
			raw := marshalBlockBenchmarkValue(t, fields)
			full, err := AdmitBlock(t.Context(), rpc.Request{Params: []any{head.Hash().Hex(), true}}, raw, true, nil)
			if tc.failure != "" {
				if full != nil || !errors.Is(err, rpc.ErrMalformedResponse) || !strings.Contains(err.Error(), tc.failure) {
					t.Fatalf("withdrawal failure changed: %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			want, err := Encode(raw)
			if err != nil || !bytes.Equal(full.Canonical(), want) {
				t.Fatalf("withdrawal canonical representation changed: %v", err)
			}
		})
	}
}

func mustPipelineJSON(t *testing.T, raw json.RawMessage, value any) {
	t.Helper()
	if err := json.Unmarshal(raw, value); err != nil {
		t.Fatal(err)
	}
}
