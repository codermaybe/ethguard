package fromrpc

import (
	"github.com/codermaybe/ethguard/ethapi"
	"github.com/codermaybe/ethguard/internal/protocol"
)

// Receipt projects a native receipt into the RLP/trie input. Canonical JSON
// and all query metadata remain owned by ethapi and the receipt package.
func Receipt(v ethapi.Receipt) (*protocol.Receipt, error) {
	c := new(conversion)
	// The receipt owner checks mined metadata before calling this bridge.
	// Convert only the fields consumed by the commitment.
	r := &protocol.Receipt{
		CumulativeGasUsed: c.uint64("cumulativeGasUsed", string(v.CumulativeGasUsed)),
		Bloom:             protocol.BytesToBloom(c.bytes("logsBloom", string(v.LogsBloom))),
		Logs:              make([]*protocol.Log, len(v.Logs)),
	}
	if v.Type != nil {
		n := c.uint64("type", string(*v.Type))
		if n > protocol.MaxEnvelopeType {
			c.fail("type", "exceeds EIP-2718 envelope range")
		}
		r.Type = uint8(n)
	}
	if v.Status != nil {
		r.Status = c.uint64("status", string(*v.Status))
	}
	if v.Root != nil {
		r.PostState = c.bytes("root", string(*v.Root))
	}
	for i, l := range v.Logs {
		out := new(protocol.Log)
		if l.Address != nil {
			out.Address = protocol.HexToAddress(string(*l.Address))
		}
		if l.Topics != nil {
			out.Topics = make([]protocol.Hash, len(*l.Topics))
			for j, h := range *l.Topics {
				out.Topics[j] = protocol.HexToHash(string(h))
			}
		}
		if l.Data != nil {
			out.Data = c.bytes("log.data", string(*l.Data))
		}
		r.Logs[i] = out
	}
	if c.err != nil {
		return nil, c.err
	}
	return r, nil
}
