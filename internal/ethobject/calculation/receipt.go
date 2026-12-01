package calculation

import (
	"github.com/codermaybe/ethguard/ethapi"
	"github.com/codermaybe/ethguard/internal/ethprotocol"
)

// Receipt projects a native receipt into the RLP/trie input. Canonical JSON
// and all query metadata remain owned by ethapi and the receipt package.
func Receipt(v ethapi.Receipt) (*ethprotocol.Receipt, error) {
	c := new(conversion)
	// Location and execution metadata stay in the checked ethapi value. Retain
	// their former uint64 checks even though the commitment does not consume them.
	c.uint64("transactionIndex", string(v.TransactionIndex))
	c.uint64("gasUsed", string(v.GasUsed))
	r := &ethprotocol.Receipt{
		CumulativeGasUsed: c.uint64("cumulativeGasUsed", string(v.CumulativeGasUsed)),
		Bloom:             ethprotocol.BytesToBloom(c.bytes("logsBloom", string(v.LogsBloom))),
		Logs:              make([]*ethprotocol.Log, len(v.Logs)),
	}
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
	if v.BlobGasUsed != nil {
		c.uint64("blobGasUsed", string(*v.BlobGasUsed))
	}
	for i, l := range v.Logs {
		out := new(ethprotocol.Log)
		if l.Address != nil {
			out.Address = ethprotocol.HexToAddress(string(*l.Address))
		}
		if l.Topics != nil {
			out.Topics = make([]ethprotocol.Hash, len(*l.Topics))
			for j, h := range *l.Topics {
				out.Topics[j] = ethprotocol.HexToHash(string(h))
			}
		}
		if l.Data != nil {
			out.Data = c.bytes("log.data", string(*l.Data))
		}
		if l.BlockNumber != nil {
			c.uint64("log.blockNumber", string(*l.BlockNumber))
		}
		if l.TransactionIndex != nil {
			c.uint64("log.transactionIndex", string(*l.TransactionIndex))
		}
		if l.LogIndex != nil {
			c.uint64("log.logIndex", string(*l.LogIndex))
		}
		if l.BlockTimestamp != nil {
			c.uint64("log.blockTimestamp", string(*l.BlockTimestamp))
		}
		r.Logs[i] = out
	}
	if c.err != nil {
		return nil, c.err
	}
	return r, nil
}
