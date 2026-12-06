package methods

import (
	"context"
	"encoding/json"
	"fmt"
	"math/big"
	"strings"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"

	"github.com/codermaybe/ethguard/rpc"
)

func TestBlockAdmissionRejectsMissingRequiredBody(t *testing.T) {
	raw, hash := admissionBlock(t, nil)
	p := compiledPlan(t, MethodGetBlockByHash)
	_, err := processCanonicalRawForTest(context.Background(), p.Canonical.Process, rpc.Request{Method: MethodGetBlockByHash, Params: []any{hash.Hex(), true}}, raw, nil)
	if err == nil || !strings.Contains(err.Error(), "transactions") {
		t.Fatalf("expected missing transactions rejection, got %v", err)
	}
}

func TestBlockAdmissionRejectsTransactionRootMismatch(t *testing.T) {
	head := &types.Header{ParentHash: common.HexToHash("0x03"), UncleHash: types.EmptyUncleHash, TxHash: common.HexToHash("0x04"), Number: big.NewInt(1), GasLimit: 1, Time: 1, Difficulty: new(big.Int)}
	raw := blockRaw(t, head, nil)
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(validHeaderFixture(t, raw), &obj); err != nil {
		t.Fatal(err)
	}
	obj["hash"], _ = json.Marshal(head.Hash())
	// An empty body cannot produce the deliberately non-empty transaction root.
	raw, _ = json.Marshal(obj)
	p := compiledPlan(t, MethodGetBlockByHash)
	_, err := processCanonicalRawForTest(context.Background(), p.Canonical.Process, rpc.Request{Method: MethodGetBlockByHash, Params: []any{head.Hash().Hex(), true}}, raw, nil)
	if err == nil || !strings.Contains(err.Error(), "transactions root") {
		t.Fatalf("expected transaction-root rejection, got %v", err)
	}
}

func TestBlockAdmissionFetchesAndBindsUnclesFromSameSource(t *testing.T) {
	uncle := &types.Header{ParentHash: common.HexToHash("0x01"), Number: big.NewInt(1), GasLimit: 1, Time: 1, Difficulty: new(big.Int)}
	uncleRaw, err := uncle.MarshalJSON()
	if err != nil {
		t.Fatal(err)
	}
	uncleRaw = validHeaderFixture(t, uncleRaw)
	head := &types.Header{ParentHash: common.HexToHash("0x02"), UncleHash: types.CalcUncleHash([]*types.Header{uncle}), TxHash: types.EmptyTxsHash, Number: big.NewInt(1), GasLimit: 1, Time: 2, Difficulty: new(big.Int)}
	raw := blockRaw(t, head, []common.Hash{uncle.Hash()})
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(validHeaderFixture(t, raw), &obj); err != nil {
		t.Fatal(err)
	}
	hash := head.Hash()
	obj["hash"], _ = json.Marshal(hash)
	raw, _ = json.Marshal(obj)
	p := compiledPlan(t, MethodGetBlockByHash)
	calls := 0
	result, err := processCanonicalRawForTest(context.Background(), p.Canonical.Process, rpc.Request{Method: MethodGetBlockByHash, Params: []any{hash.Hex(), true}}, raw, func(_ context.Context, method string, params []any) (json.RawMessage, error) {
		calls++
		if method != "eth_getUncleByBlockHashAndIndex" || len(params) != 2 || params[0] != hash.Hex() || params[1] != "0x0" {
			t.Fatalf("unexpected uncle request %s %#v", method, params)
		}
		return uncleRaw, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	wantEvidence, err := json.Marshal([]json.RawMessage{uncleRaw})
	if err != nil || string(result.Evidence()) != string(wantEvidence) || len(result.Value()) == 0 || calls != 1 {
		t.Fatalf("expected canonical value and same-source evidence from one dependency: calls=%d evidence=%s err=%v", calls, result.Evidence(), err)
	}
}

func TestBlockAdmissionUsesDeclaredIdentity(t *testing.T) {
	raw, hash := admissionBlock(t, []json.RawMessage{})
	// The plan's hash identity is a compiled fact. A caller-side method label
	// cannot silently turn the same full-block response into a number request.
	hashPlan := compiledPlan(t, MethodGetBlockByHash)
	if _, err := processCanonicalRawForTest(context.Background(), hashPlan.Canonical.Process, rpc.Request{
		Method: MethodGetBlockByNumber,
		Params: []any{hash.Hex(), true},
	}, raw, nil); err != nil {
		t.Fatalf("hash plan inferred identity from request method: %v", err)
	}

	// Number reads are rewritten to the declared hash route before admission.
	// Admission must validate that frozen hash, not the old input height.
	numberPlan := compiledPlan(t, MethodGetBlockByNumber)
	if _, err := processCanonicalRawForTest(context.Background(), numberPlan.Canonical.Process, rpc.Request{
		Method: MethodGetBlockByHash,
		Params: []any{hash.Hex(), true},
	}, raw, nil); err != nil {
		t.Fatalf("number plan inferred identity from request method: %v", err)
	}
}

func admissionBlock(t *testing.T, txs []json.RawMessage) (json.RawMessage, common.Hash) {
	head := &types.Header{ParentHash: common.HexToHash("0x03"), UncleHash: types.EmptyUncleHash, TxHash: types.EmptyTxsHash, Number: big.NewInt(1), GasLimit: 1, Time: 1, Difficulty: new(big.Int)}
	raw := blockRaw(t, head, nil)
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(validHeaderFixture(t, raw), &obj); err != nil {
		t.Fatal(err)
	}
	obj["hash"], _ = json.Marshal(head.Hash())
	if txs != nil {
		obj["transactions"], _ = json.Marshal(txs)
	} else {
		delete(obj, "transactions")
	}
	out, _ := json.Marshal(obj)
	return out, head.Hash()
}

func blockRaw(t *testing.T, head *types.Header, uncles []common.Hash) json.RawMessage {
	t.Helper()
	raw, err := head.MarshalJSON()
	if err != nil {
		t.Fatal(err)
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(validHeaderFixture(t, raw), &obj); err != nil {
		t.Fatal(err)
	}
	// This synthetic source declares the encoded empty body's actual size.
	obj["size"], _ = json.Marshal(fmt.Sprintf("0x%x", types.NewBlockWithHeader(head).Size()))
	obj["transactions"] = json.RawMessage(`[]`)
	if uncles == nil {
		obj["uncles"] = json.RawMessage(`[]`)
	} else {
		obj["uncles"], _ = json.Marshal(uncles)
	}
	out, _ := json.Marshal(obj)
	return out
}
