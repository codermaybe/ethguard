package fromrpc

import (
	"github.com/codermaybe/ethguard/ethapi"
	"github.com/codermaybe/ethguard/internal/protocol"
)

// Header constructs the RLP/hash input from an already validated native value.
func Header(v ethapi.Header) (*protocol.Header, error) {
	c := new(conversion)
	h := &protocol.Header{
		ParentHash: protocol.HexToHash(string(v.ParentHash)), UncleHash: protocol.HexToHash(string(v.Sha3uncles)),
		Coinbase: protocol.HexToAddress(string(v.Miner)), Root: protocol.HexToHash(string(v.StateRoot)),
		TxHash: protocol.HexToHash(string(v.TransactionsRoot)), ReceiptHash: protocol.HexToHash(string(v.ReceiptsRoot)),
		Bloom:      protocol.BytesToBloom(c.bytes("logsBloom", string(v.LogsBloom))),
		Difficulty: c.big("difficulty", string(v.Difficulty)), Number: c.big("number", string(v.Number)),
		GasLimit: c.uint64("gasLimit", string(v.GasLimit)), GasUsed: c.uint64("gasUsed", string(v.GasUsed)),
		Time: c.uint64("timestamp", string(v.Timestamp)), Extra: c.bytes("extraData", string(v.ExtraData)),
		MixDigest: protocol.HexToHash(string(v.MixHash)),
		BaseFee:   c.optionalBig("baseFeePerGas", v.BaseFeePerGas), WithdrawalsHash: optionalHash(v.WithdrawalsRoot),
		BlobGasUsed: c.optionalUint64("blobGasUsed", v.BlobGasUsed), ExcessBlobGas: c.optionalUint64("excessBlobGas", v.ExcessBlobGas),
		ParentBeaconRoot: optionalHash(v.ParentBeaconBlockRoot), RequestsHash: optionalHash(v.RequestsHash),
		BlockAccessListHash: optionalHash(v.BlockAccessListHash),
	}
	copy(h.Nonce[:], c.bytes("nonce", string(v.Nonce)))
	if v.SlotNumber != nil {
		n := c.uint64("slotNumber", string(*v.SlotNumber))
		h.SlotNumber = &n
	}
	if c.err != nil {
		return nil, c.err
	}
	return h, nil
}

// Withdrawal supplies the trie algorithm with explicit protocol-width values.
func Withdrawal(v ethapi.Withdrawal) (*protocol.Withdrawal, error) {
	c := new(conversion)
	w := &protocol.Withdrawal{Index: c.uint64("withdrawal.index", string(v.Index)), Validator: c.uint64("withdrawal.validatorIndex", string(v.ValidatorIndex)), Address: protocol.HexToAddress(string(v.Address)), Amount: c.uint64("withdrawal.amount", string(v.Amount))}
	if c.err != nil {
		return nil, c.err
	}
	return w, nil
}
