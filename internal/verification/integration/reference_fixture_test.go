package ethguard_test

import (
	"encoding/json"
	"math/big"
	"strings"

	"github.com/codermaybe/ethguard/rpctest"
	"github.com/ethereum/go-ethereum/core/types"
)

// wireHeader renders synthetic geth fixtures using the official optional-field
// presence rules. Missing pre-fork fields are omitted at fixture construction.
func wireHeader(head *types.Header) json.RawMessage {
	if head == nil {
		return json.RawMessage("null")
	}
	raw, err := head.MarshalJSON()
	if err != nil {
		panic(err)
	}
	var object map[string]json.RawMessage
	if err := json.Unmarshal(raw, &object); err != nil {
		panic(err)
	}
	for key, value := range object {
		if string(value) == "null" {
			delete(object, key)
		}
	}
	raw, err = json.Marshal(object)
	if err != nil {
		panic(err)
	}
	return raw
}

func defaultReferenceHash(call rpctest.Call) (any, error) {
	var hash string
	if len(call.Params) > 0 {
		_ = json.Unmarshal(call.Params[0], &hash)
	}
	for height := uint64(0); height <= 32; height++ {
		head := referenceHeader(height, 0)
		if strings.EqualFold(head.Hash().Hex(), hash) {
			return wireHeader(head), nil
		}
	}
	return nil, nil
}

// A real parent chain for the fee-history fixture; its base fees and gas
// ratios match the declared historical fields, independently of rewards.
func feePath() []*types.Header {
	var heads []*types.Header
	for height := uint64(14); height <= 16; height++ {
		head := referenceHeader(height, 0)
		head.BaseFee = new(big.Int).SetUint64(height - 14)
		if height == 15 {
			head.GasUsed = head.GasLimit / 2
		}
		if height == 16 {
			head.GasUsed = head.GasLimit / 4
		}
		if len(heads) > 0 {
			head.ParentHash = heads[len(heads)-1].Hash()
		}
		heads = append(heads, head)
	}
	return heads
}

func installFeePath(nodes []*rpctest.Node) {
	heads := feePath()
	for _, node := range nodes {
		node.Handle("eth_getBlockByNumber", func(call rpctest.Call) (any, error) {
			var tag string
			if len(call.Params) > 0 {
				_ = json.Unmarshal(call.Params[0], &tag)
			}
			for _, head := range heads {
				if tag == "0x"+head.Number.Text(16) {
					return wireHeader(head), nil
				}
			}
			return wireHeader(heads[len(heads)-1]), nil
		})
		node.Handle("eth_getBlockByHash", func(call rpctest.Call) (any, error) {
			var hash string
			if len(call.Params) > 0 {
				_ = json.Unmarshal(call.Params[0], &hash)
			}
			for _, head := range heads {
				if strings.EqualFold(hash, head.Hash().Hex()) {
					return wireHeader(head), nil
				}
			}
			return nil, nil
		})
	}
}
