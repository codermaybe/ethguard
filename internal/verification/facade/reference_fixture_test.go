package ethguard_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"github.com/codermaybe/ethguard"
	"github.com/codermaybe/ethguard/rpc"
	"github.com/codermaybe/ethguard/rpctest"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
	"math/big"
	"strconv"
	"strings"
	"testing"
)

func referenceHeader(number uint64) *types.Header {
	var parent common.Hash
	var header *types.Header
	for n := uint64(0); n <= number; n++ {
		header = &types.Header{ParentHash: parent, Number: new(big.Int).SetUint64(n), Difficulty: new(big.Int), UncleHash: types.EmptyUncleHash, TxHash: types.EmptyTxsHash, ReceiptHash: types.EmptyReceiptsHash, GasLimit: 30_000_000, Time: n * 12}
		parent = header.Hash()
	}
	return header
}

// wireHeader constructs synthetic responses using official optional presence.
// Geth's header projection emits null for inactive fork fields; the RPC shape
// omits those fields instead. It does not change provider capture bytes.
func wireHeader(head *types.Header) json.RawMessage {
	if head == nil {
		return json.RawMessage("null")
	}
	raw, err := head.MarshalJSON()
	if err != nil {
		panic(err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		panic(err)
	}
	for _, key := range []string{"baseFeePerGas", "withdrawalsRoot", "blobGasUsed", "excessBlobGas", "parentBeaconBlockRoot", "requestsHash", "blockAccessListHash", "slotNumber"} {
		if string(fields[key]) == "null" {
			delete(fields, key)
		}
	}
	raw, err = json.Marshal(fields)
	if err != nil {
		panic(err)
	}
	return raw
}

var headFixtureHash = referenceHeader(16).Hash().Hex()

func defaultReference(call rpctest.Call) (any, error) {
	var tag string
	if len(call.Params) == 0 || json.Unmarshal(call.Params[0], &tag) != nil {
		return nil, rpctest.RPCError(-32602, "missing block reference")
	}
	n := uint64(16)
	if tag == "earliest" {
		n = 0
	} else if strings.HasPrefix(tag, "0x") {
		var err error
		n, err = strconv.ParseUint(tag[2:], 16, 64)
		if err != nil {
			return nil, err
		}
	}
	return wireHeader(referenceHeader(n)), nil
}
func referenceHash(raw json.RawMessage) string {
	var ref struct {
		BlockHash string `json:"blockHash"`
	}
	if json.Unmarshal(raw, &ref) != nil {
		return ""
	}
	return ref.BlockHash
}

// receiptAtReference preserves the receipt content while binding fixture
// inclusion to the complete block used by explicit-height reference reads.
func receiptAtReference(t testing.TB, raw json.RawMessage) json.RawMessage {
	t.Helper()
	var obj struct {
		BlockHash   string
		BlockNumber string
	}
	if err := json.Unmarshal(raw, &obj); err != nil {
		t.Fatal(err)
	}
	n, err := strconv.ParseUint(strings.TrimPrefix(obj.BlockNumber, "0x"), 16, 64)
	if err != nil {
		t.Fatal(err)
	}
	return bytes.ReplaceAll(raw, []byte(obj.BlockHash), []byte(referenceHeader(n).Hash().Hex()))
}

// referenceByHash supplies the complete, linked synthetic history used by
// range reads. Unknown identities are absent rather than silently relabelled.
func referenceByHash(call rpctest.Call) (any, error) {
	var hash string
	if len(call.Params) == 0 || json.Unmarshal(call.Params[0], &hash) != nil {
		return nil, rpctest.RPCError(-32602, "missing hash")
	}
	for n := uint64(0); n <= 128; n++ {
		h := referenceHeader(n)
		if h.Hash().Hex() == hash {
			return wireHeader(h), nil
		}
	}
	return nil, nil
}
func referenceWire(req sourceWireRequest) string {
	var value any
	var err error
	switch req.Method {
	case "eth_getBlockByNumber":
		value, err = defaultReference(rpctest.Call{Params: req.Params})
	case "eth_getBlockByHash":
		value, err = referenceByHash(rpctest.Call{Params: req.Params})
	default:
		return ""
	}
	if err != nil {
		return `"error":{"code":-32602,"message":"fixture reference error"}`
	}
	raw, _ := json.Marshal(value)
	return `"result":` + string(raw)
}

func assertReferenceRequests(t *testing.T, calls []sourceWireRequest, method string, selector singleSourceSelector, hash string, fromGenesis bool) {
	t.Helper()
	if len(calls) == 0 || calls[0].Method != "eth_getBlockByNumber" || len(calls[0].Params) != 2 || string(calls[0].Params[0]) != fmt.Sprintf("%q", selector.tag) || string(calls[0].Params[1]) != "false" {
		t.Fatalf("missing original tag reference: %+v", calls)
	}
	if method == "BlockNumber" {
		if len(calls) != 1 {
			t.Fatalf("height projection performed extra business requests: %+v", calls)
		}
		return
	}
	if method == "FilterLogs" {
		low := selector.height
		if fromGenesis {
			low = 0
		}
		count := int(selector.height - low + 1)
		if len(calls) != 1+count*2 {
			t.Fatalf("range request count=%d, want %d: %+v", len(calls), 1+count*2, calls)
		}
		for i := 0; i < count; i++ {
			head, logs := calls[1+i*2], calls[2+i*2]
			want := referenceHeader(uint64(selector.height - int64(i))).Hash().Hex()
			if head.Method != "eth_getBlockByHash" || wireString(t, head.Params[0]) != want {
				t.Fatalf("parent-path request=%+v want=%s", head, want)
			}
			var filter map[string]json.RawMessage
			if logs.Method != "eth_getLogs" || len(logs.Params) != 1 || json.Unmarshal(logs.Params[0], &filter) != nil || string(filter["blockHash"]) != fmt.Sprintf("%q", want) || filter["fromBlock"] != nil || filter["toBlock"] != nil {
				t.Fatalf("log request lost immutable block identity: %+v", logs)
			}
		}
		return
	}
	if len(calls) != 2 {
		t.Fatalf("reference/business request count: %+v", calls)
	}
	business := calls[1]
	switch method {
	case "HeaderByNumber", "BlockByNumber":
		full := "true"
		if method == "HeaderByNumber" {
			full = "false"
		}
		if business.Method != "eth_getBlockByHash" || len(business.Params) != 2 || wireString(t, business.Params[0]) != hash || string(business.Params[1]) != full {
			t.Fatalf("block request lost reference: %+v", business)
		}
	default:
		if len(business.Params) != 2 || referenceHash(business.Params[1]) != hash {
			t.Fatalf("business request lost reference: %+v", business)
		}
	}
}

func businessEvidence(result ethguard.CallResult, method string) []rpc.CapturedResponse {
	var out []rpc.CapturedResponse
	if result.SourceEvidence != nil {
		for _, row := range result.SourceEvidence.Raw {
			if row.Method == method && row.Stage == "response" {
				out = append(out, row)
			}
		}
	}
	return out
}
