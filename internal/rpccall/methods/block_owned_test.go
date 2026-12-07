package methods

import (
	"bytes"
	"context"
	"encoding/json"
	"math/big"
	"testing"

	"github.com/codermaybe/ethguard/rpc"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
)

func TestFullBlockOwnedRouteKeepsSourceAndEvidenceIsolation(t *testing.T) {
	uncle := &types.Header{UncleHash: types.EmptyUncleHash, Difficulty: big.NewInt(1), Number: big.NewInt(6), GasLimit: 1000000, Time: 10}
	uncleRaw, err := uncle.MarshalJSON()
	if err != nil {
		t.Fatal(err)
	}
	uncleRaw = validHeaderFixture(t, uncleRaw)
	head := &types.Header{UncleHash: types.CalcUncleHash([]*types.Header{uncle}), TxHash: types.EmptyTxsHash, Difficulty: big.NewInt(1), Number: big.NewInt(8), GasLimit: 1000000, Time: 12}
	raw := blockRaw(t, head, []common.Hash{uncle.Hash()})
	p := compiledPlan(t, MethodGetBlockByHash)
	result, err := processCanonicalRawForTest(t.Context(), p.Canonical.Process, rpc.Request{Method: MethodGetBlockByHash, Params: []any{head.Hash().Hex(), true}}, raw,
		func(context.Context, string, []any) (json.RawMessage, error) { return uncleRaw, nil })
	if err != nil {
		t.Fatal(err)
	}
	wantValue := result.Value()
	wantEvidence, err := json.Marshal([]json.RawMessage{uncleRaw})
	if err != nil {
		t.Fatal(err)
	}
	for _, input := range []json.RawMessage{raw, uncleRaw} {
		for i := range input {
			input[i] = 'x'
		}
	}
	exposedValue, exposedEvidence := result.Value(), result.Evidence()
	exposedValue[0], exposedEvidence[0] = 'x', 'x'
	if !bytes.Equal(result.Value(), wantValue) || !bytes.Equal(result.Evidence(), wantEvidence) {
		t.Fatal("owned method handoff leaked source, delivery or evidence aliases")
	}
}
