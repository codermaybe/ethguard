package methods

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"reflect"
	"testing"

	"github.com/codermaybe/ethguard/rpc"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
)

func bindingHeader(t *testing.T, height uint64, parent string) (json.RawMessage, string) {
	t.Helper()
	h := &types.Header{Number: new(big.Int).SetUint64(height), ParentHash: common.HexToHash(parent), UncleHash: types.EmptyUncleHash, TxHash: types.EmptyTxsHash, ReceiptHash: types.EmptyReceiptsHash, Difficulty: new(big.Int), GasLimit: 100, GasUsed: 50, BaseFee: big.NewInt(10)}
	raw, err := h.MarshalJSON()
	if err != nil {
		t.Fatal(err)
	}
	return validHeaderFixture(t, raw), h.Hash().Hex()
}

func TestFrozenLogsRangeReadsEveryBlockWithoutNarrowing(t *testing.T) {
	raw1, h1 := bindingHeader(t, 1, "0x0")
	raw2, h2 := bindingHeader(t, 2, h1)
	raw3, h3 := bindingHeader(t, 3, h2)
	headers := map[string]json.RawMessage{h1: raw1, h2: raw2, h3: raw3}
	heights := map[string]uint64{h1: 1, h2: 2, h3: 3}
	var requested []string
	call := func(_ context.Context, method string, params []any) (json.RawMessage, error) {
		if method == "eth_getBlockByHash" {
			return headers[params[0].(string)], nil
		}
		if method != "eth_getLogs" {
			t.Fatalf("unexpected method %s", method)
		}
		filter := params[0].(map[string]any)
		if _, ok := filter["fromBlock"]; ok {
			t.Fatal("sent provider-local height range")
		}
		hash := filter["blockHash"].(string)
		requested = append(requested, hash)
		if hash == h2 {
			return json.RawMessage(`[]`), nil
		}
		return json.Marshal([]any{map[string]any{"address": common.Address{}.Hex(), "topics": []string{}, "data": "0x", "blockNumber": fmt.Sprintf("0x%x", heights[hash]), "blockHash": hash, "transactionHash": common.HexToHash("0x7").Hex(), "transactionIndex": "0x0", "logIndex": "0x0", "removed": false}})
	}
	req := rpc.Request{Method: MethodGetLogs, Params: []any{map[string]any{"fromBlock": "0x1", "toBlock": "0x3"}}}
	raw, err := readLogsOnReference(t.Context(), req, &rpc.ReferenceEvidence{Height: 3, Hash: h3}, call)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(requested, []string{h3, h2, h1}) {
		t.Fatalf("range changed: %v", requested)
	}
	var rows []struct {
		BlockHash string `json:"blockHash"`
	}
	if json.Unmarshal(raw, &rows) != nil || len(rows) != 2 || rows[0].BlockHash != h1 || rows[1].BlockHash != h3 {
		t.Fatalf("bad range order/content: %s", raw)
	}
	// A supplier cannot substitute an unrelated but otherwise valid header.
	headers[h2] = raw1
	if _, err := readLogsOnReference(t.Context(), req, &rpc.ReferenceEvidence{Height: 3, Hash: h3}, call); !errors.Is(err, rpc.ErrAnchorMismatch) {
		t.Fatalf("accepted foreign path: %v", err)
	}
}

func TestInclusionBindingHasConstantHistoricalCostAndHonestAbsence(t *testing.T) {
	rawOld, oldHash := bindingHeader(t, 1, "0x0")
	rawTip, tipHash := bindingHeader(t, 10000000, "0x2")
	ref := &rpc.ReferenceEvidence{Height: 10000000, Hash: tipHash}
	var requested []string
	call := func(_ context.Context, method string, params []any) (json.RawMessage, error) {
		if method != "eth_getBlockByNumber" {
			t.Fatalf("unexpected history walk: %s", method)
		}
		height := params[0].(string)
		requested = append(requested, height)
		if height == "0x1" {
			return rawOld, nil
		}
		return rawTip, nil
	}
	mined := json.RawMessage(fmt.Sprintf(`{"blockNumber":"0x1","blockHash":%q}`, oldHash))
	if err := bindInclusion(t.Context(), rpc.Request{}, ref, mined, call); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(requested, []string{"0x1"}) {
		t.Fatalf("historical query expands with head age: %v", requested)
	}
	if err := bindInclusion(t.Context(), rpc.Request{}, ref, json.RawMessage(`null`), call); err != nil {
		t.Fatal(err)
	}
	if requested[1] != "0x989680" {
		t.Fatalf("absence lost observation context: %v", requested)
	}
	bad := func(context.Context, string, []any) (json.RawMessage, error) { return rawOld, nil }
	if err := bindInclusion(t.Context(), rpc.Request{}, ref, json.RawMessage(`null`), bad); !errors.Is(err, rpc.ErrAnchorMismatch) {
		t.Fatalf("accepted unrelated absence context: %v", err)
	}
}

func TestFeeHistoryBindsCommittedFieldsToFrozenPath(t *testing.T) {
	raw1, h1 := bindingHeader(t, 1, "0x0")
	raw2, h2 := bindingHeader(t, 2, h1)
	headers := map[string]json.RawMessage{h1: raw1, h2: raw2}
	call := func(_ context.Context, method string, params []any) (json.RawMessage, error) {
		return headers[params[0].(string)], nil
	}
	req := rpc.Request{Method: MethodFeeHistory, Params: []any{"0x2", "0x2", []float64{}}}
	ref := &rpc.ReferenceEvidence{Height: 2, Hash: h2}
	good := json.RawMessage(`{"oldestBlock":"0x1","baseFeePerGas":["0xa","0xa","0xb"],"gasUsedRatio":[0.5,0.5]}`)
	if _, err := processFeeHistory(t.Context(), req, good, call); err != nil {
		t.Fatal(err)
	}
	if err := bindFeeHistory(t.Context(), req, ref, good, call); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{
		`{"oldestBlock":"0x1","baseFeePerGas":["0xa","0xc","0xb"],"gasUsedRatio":[0.5,0.5]}`,
		`{"oldestBlock":"0x1","baseFeePerGas":["0xa","0xa","0xb"],"gasUsedRatio":[0.5,0.6]}`,
	} {
		if _, err := processFeeHistory(t.Context(), req, json.RawMessage(bad), call); err != nil {
			t.Fatal(err)
		}
		if err := bindFeeHistory(t.Context(), req, ref, json.RawMessage(bad), call); !errors.Is(err, rpc.ErrAnchorMismatch) {
			t.Fatalf("unbound history accepted: %v", err)
		}
	}
}

func TestBlockReceiptReferenceBindsHeightAndHash(t *testing.T) {
	ref := &rpc.ReferenceEvidence{Height: 2, Hash: common.HexToHash("0x2").Hex()}
	value := json.RawMessage(fmt.Sprintf(`[{"blockNumber":"0x1","blockHash":%q}]`, ref.Hash))
	if err := bindReferenceReceipts(t.Context(), rpc.Request{}, ref, value, nil); !errors.Is(err, rpc.ErrMalformedResponse) {
		t.Fatalf("wrong height admitted: %v", err)
	}
}

func validHeaderFixture(t *testing.T, raw json.RawMessage) json.RawMessage {
	t.Helper()
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		t.Fatal(err)
	}
	for key, value := range fields {
		if string(value) == "null" {
			delete(fields, key)
		}
	}
	out, err := json.Marshal(fields)
	if err != nil {
		t.Fatal(err)
	}
	return out
}
