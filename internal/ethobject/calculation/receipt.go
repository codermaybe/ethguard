package calculation

import (
	"github.com/codermaybe/ethguard/ethapi"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
)

// Receipt projects a native receipt into the RLP/trie input. Canonical JSON
// and all query metadata remain owned by ethapi and the receipt package.
func Receipt(v ethapi.Receipt) (*types.Receipt, error) {
	c := new(conversion)
	r := &types.Receipt{TxHash: common.HexToHash(string(v.TransactionHash)), BlockHash: common.HexToHash(string(v.BlockHash)), BlockNumber: c.big("blockNumber", string(v.BlockNumber)), TransactionIndex: uint(c.uint64("transactionIndex", string(v.TransactionIndex))), CumulativeGasUsed: c.uint64("cumulativeGasUsed", string(v.CumulativeGasUsed)), GasUsed: c.uint64("gasUsed", string(v.GasUsed)), EffectiveGasPrice: c.big("effectiveGasPrice", string(v.EffectiveGasPrice)), Bloom: types.BytesToBloom(c.bytes("logsBloom", string(v.LogsBloom))), Logs: make([]*types.Log, len(v.Logs))}
	if v.Type != nil {
		n := c.uint64("type", string(*v.Type))
		if n > 255 {
			c.fail("type", "exceeds uint8 width")
		}
		r.Type = uint8(n)
	}
	if v.Status != nil {
		r.Status = c.uint64("status", string(*v.Status))
	}
	if v.Root != nil {
		r.PostState = c.bytes("root", string(*v.Root))
	}
	if address := nullableAddress(v.ContractAddress); address != nil {
		r.ContractAddress = *address
	}
	if v.BlobGasUsed != nil {
		r.BlobGasUsed = c.uint64("blobGasUsed", string(*v.BlobGasUsed))
	}
	r.BlobGasPrice = c.optionalBig("blobGasPrice", v.BlobGasPrice)
	for i, l := range v.Logs {
		out := &types.Log{TxHash: common.HexToHash(string(l.TransactionHash))}
		if l.Address != nil {
			out.Address = common.HexToAddress(string(*l.Address))
		}
		if l.Topics != nil {
			out.Topics = make([]common.Hash, len(*l.Topics))
			for j, h := range *l.Topics {
				out.Topics[j] = common.HexToHash(string(h))
			}
		}
		if l.Data != nil {
			out.Data = c.bytes("log.data", string(*l.Data))
		}
		if l.BlockHash != nil {
			out.BlockHash = common.HexToHash(string(*l.BlockHash))
		}
		if l.BlockNumber != nil {
			out.BlockNumber = c.uint64("log.blockNumber", string(*l.BlockNumber))
		}
		if l.TransactionIndex != nil {
			out.TxIndex = uint(c.uint64("log.transactionIndex", string(*l.TransactionIndex)))
		}
		if l.LogIndex != nil {
			out.Index = uint(c.uint64("log.logIndex", string(*l.LogIndex)))
		}
		if l.Removed != nil {
			out.Removed = *l.Removed
		}
		if l.BlockTimestamp != nil {
			out.BlockTimestamp = c.uint64("log.blockTimestamp", string(*l.BlockTimestamp))
		}
		r.Logs[i] = out
	}
	if c.err != nil {
		return nil, c.err
	}
	return r, nil
}
