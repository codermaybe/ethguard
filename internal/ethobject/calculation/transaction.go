package calculation

import (
	"fmt"
	"math/big"

	"github.com/codermaybe/ethguard/ethapi"
	"github.com/codermaybe/ethguard/internal/ethprotocol"
)

func accessList(values []ethapi.AccessListItem) ethprotocol.AccessList {
	out := make(ethprotocol.AccessList, len(values))
	for i, v := range values {
		out[i].Address = ethprotocol.HexToAddress(string(v.Address))
		out[i].StorageKeys = make([]ethprotocol.Hash, len(v.StorageKeys))
		for j, key := range v.StorageKeys {
			out[i].StorageKeys[j] = ethprotocol.HexToHash(string(key))
		}
	}
	return out
}

func (c *conversion) parity(value ethapi.HexByte, legacy *ethapi.HexByte) string {
	v := c.uint64("yParity", string(value))
	if v > 1 {
		c.fail("yParity", "must be 0 or 1")
	}
	if legacy != nil && c.uint64("v", string(*legacy)) != v {
		c.fail("v", "disagrees with yParity")
	}
	return string(value)
}

// Transaction constructs signed payloads from the selected audited native
// branch. Signature and inclusion checks remain the object owner's job.
func Transaction(v ethapi.Transaction) (*ethprotocol.Transaction, error) {
	c := new(conversion)
	var data ethprotocol.TxData
	switch {
	case v.SignedLegacyTransaction != nil:
		t := v.SignedLegacyTransaction
		data = &ethprotocol.LegacyTx{Nonce: c.uint64("nonce", string(t.Nonce)), GasPrice: c.word("gasPrice", string(t.GasPrice)), Gas: c.uint64("gas", string(t.Gas)), To: nullableAddress(t.To), Value: c.word("value", string(t.Value)), Data: c.bytes("input", string(t.Input)), V: c.word("v", string(t.V)), R: c.word("r", string(t.R)), S: c.word("s", string(t.S))}
	case v.Signed2930Transaction != nil:
		t := v.Signed2930Transaction
		data = &ethprotocol.AccessListTx{ChainID: c.word("chainId", string(t.ChainId)), Nonce: c.uint64("nonce", string(t.Nonce)), GasPrice: c.word("gasPrice", string(t.GasPrice)), Gas: c.uint64("gas", string(t.Gas)), To: nullableAddress(t.To), Value: c.word("value", string(t.Value)), Data: c.bytes("input", string(t.Input)), AccessList: accessList(t.AccessList), V: c.word("yParity", c.parity(t.YParity, t.V)), R: c.word("r", string(t.R)), S: c.word("s", string(t.S))}
	case v.Signed1559Transaction != nil:
		t := v.Signed1559Transaction
		data = &ethprotocol.DynamicFeeTx{ChainID: c.word("chainId", string(t.ChainId)), Nonce: c.uint64("nonce", string(t.Nonce)), GasTipCap: c.word("maxPriorityFeePerGas", string(t.MaxPriorityFeePerGas)), GasFeeCap: c.word("maxFeePerGas", string(t.MaxFeePerGas)), Gas: c.uint64("gas", string(t.Gas)), To: nullableAddress(t.To), Value: c.word("value", string(t.Value)), Data: c.bytes("input", string(t.Input)), AccessList: accessList(t.AccessList), V: c.word("yParity", c.parity(t.YParity, t.V)), R: c.word("r", string(t.R)), S: c.word("s", string(t.S))}
	case v.Signed4844Transaction != nil:
		t := v.Signed4844Transaction
		hashes := make([]ethprotocol.Hash, len(t.BlobVersionedHashes))
		for i, h := range t.BlobVersionedHashes {
			hashes[i] = ethprotocol.HexToHash(string(h))
		}
		data = &ethprotocol.BlobTx{ChainID: c.word("chainId", string(t.ChainId)), Nonce: c.uint64("nonce", string(t.Nonce)), GasTipCap: c.word("maxPriorityFeePerGas", string(t.MaxPriorityFeePerGas)), GasFeeCap: c.word("maxFeePerGas", string(t.MaxFeePerGas)), Gas: c.uint64("gas", string(t.Gas)), To: ethprotocol.HexToAddress(string(t.To)), Value: c.word("value", string(t.Value)), Data: c.bytes("input", string(t.Input)), AccessList: accessList(t.AccessList), BlobFeeCap: c.word("maxFeePerBlobGas", string(t.MaxFeePerBlobGas)), BlobHashes: hashes, V: c.word("yParity", c.parity(t.YParity, t.V)), R: c.word("r", string(t.R)), S: c.word("s", string(t.S))}
	case v.Signed7702Transaction != nil:
		t := v.Signed7702Transaction
		auths := make([]ethprotocol.SetCodeAuthorization, len(t.AuthorizationList))
		for i, a := range t.AuthorizationList {
			parity := c.uint64("authorization.yParity", c.parity(a.YParity, nil))
			auths[i] = ethprotocol.SetCodeAuthorization{ChainID: c.word("authorization.chainId", string(a.ChainId)), Address: ethprotocol.HexToAddress(string(a.Address)), Nonce: c.uint64("authorization.nonce", string(a.Nonce)), V: uint8(parity), R: c.word("authorization.r", string(a.R)), S: c.word("authorization.s", string(a.S))}
		}
		data = &ethprotocol.SetCodeTx{ChainID: c.word("chainId", string(t.ChainId)), Nonce: c.uint64("nonce", string(t.Nonce)), GasTipCap: c.word("maxPriorityFeePerGas", string(t.MaxPriorityFeePerGas)), GasFeeCap: c.word("maxFeePerGas", string(t.MaxFeePerGas)), Gas: c.uint64("gas", string(t.Gas)), To: ethprotocol.HexToAddress(string(t.To)), Value: c.word("value", string(t.Value)), Data: c.bytes("input", string(t.Input)), AccessList: accessList(t.AccessList), AuthList: auths, V: c.word("yParity", c.parity(t.YParity, t.V)), R: c.word("r", string(t.R)), S: c.word("s", string(t.S))}
	default:
		return nil, fmt.Errorf("transaction: missing audited branch")
	}
	if c.err != nil {
		return nil, c.err
	}
	tx := ethprotocol.NewTx(data)
	vSig, r, s := tx.RawSignatureValues()
	if vSig.Sign() != 0 || r.Sign() != 0 || s.Sign() != 0 {
		recovery := new(big.Int).Set(vSig)
		if tx.Type() == ethprotocol.LegacyTxType {
			if tx.Protected() {
				recovery.Sub(recovery, new(big.Int).Mul(tx.ChainId(), big.NewInt(2)))
				recovery.Sub(recovery, big.NewInt(35))
			} else {
				recovery.Sub(recovery, big.NewInt(27))
			}
		}
		if !recovery.IsUint64() || recovery.Uint64() > 1 || !ethprotocol.ValidateSignatureValues(byte(recovery.Uint64()), r, s, false) {
			return nil, fmt.Errorf("transaction: invalid signature values")
		}
	}
	return tx, nil
}

func (c *conversion) word(field, value string) *big.Int {
	n := c.big(field, value)
	if n.BitLen() > 256 {
		c.fail(field, "exceeds protocol uint256 width")
	}
	return n
}
