package protocol

import (
	"fmt"
	"github.com/codermaybe/ethguard/internal/protocol/rlp"
	"math/big"
)

// TxData is implemented by source-generated native transaction payloads.
type TxData interface {
	txType() uint8
	consensusPayload() []byte
	signature() (*big.Int, *big.Int, *big.Int)
	chainID() *big.Int
	signingHash() Hash
	copyData() TxData
}

// Transaction owns a native signed payload. network is retained only for a
// decoded blob wrapper; identity and commitments always use ConsensusBytes.
type Transaction struct {
	inner   TxData
	network []byte
}

// NewTx constructs a transaction with a deep copy of data's mutable backing.
func NewTx(data TxData) *Transaction {
	if data == nil {
		return &Transaction{}
	}
	return &Transaction{inner: data.copyData()}
}

// NewTxOwned consumes data without copying. The caller must exclusively own
// data and all its mutable backing (including nested slices, pointers and
// big.Int values), and must not access any of them after this call.
func NewTxOwned(data TxData) *Transaction {
	return &Transaction{inner: data}
}

func (t *Transaction) Type() uint8 {
	if t == nil || t.inner == nil {
		return LegacyTxType
	}
	return t.inner.txType()
}
func (t *Transaction) ChainId() *big.Int {
	if t == nil || t.inner == nil {
		return new(big.Int)
	}
	return t.inner.chainID()
}
func (t *Transaction) Protected() bool {
	if t == nil || t.inner == nil {
		return false
	}
	if t.Type() != LegacyTxType {
		return true
	}
	v, _, _ := t.inner.signature()
	return legacyProtected(v)
}
func (t *Transaction) RawSignatureValues() (*big.Int, *big.Int, *big.Int) {
	if t == nil || t.inner == nil {
		return new(big.Int), new(big.Int), new(big.Int)
	}
	return t.inner.signature()
}
func (t *Transaction) ConsensusBytes() ([]byte, error) {
	if t == nil || t.inner == nil {
		return nil, fmt.Errorf("missing transaction payload")
	}
	payload := t.inner.consensusPayload()
	if t.Type() == LegacyTxType {
		return payload, nil
	}
	return append([]byte{t.Type()}, payload...), nil
}
func (t *Transaction) MarshalBinary() ([]byte, error) {
	if t != nil && t.network != nil {
		return append([]byte(nil), t.network...), nil
	}
	return t.ConsensusBytes()
}
func (t *Transaction) Hash() Hash {
	b, e := t.ConsensusBytes()
	if e != nil {
		return Hash{}
	}
	return Keccak(b)
}
func (t *Transaction) SigningHash() Hash {
	if t == nil || t.inner == nil {
		return Hash{}
	}
	return t.inner.signingHash()
}
func legacyProtected(v *big.Int) bool {
	if v == nil {
		return false
	}
	if v.BitLen() <= 8 {
		n := v.Uint64()
		return n != 27 && n != 28 && n != 0 && n != 1
	}
	return true
}
func legacyChainID(v *big.Int) *big.Int {
	v = copyBig(v)
	if v.BitLen() <= 64 {
		n := v.Uint64()
		if n == 27 || n == 28 {
			return new(big.Int)
		}
		return new(big.Int).SetUint64((n - 35) / 2)
	}
	return v.Sub(v, big.NewInt(35)).Rsh(v, 1)
}

// UnmarshalBinary performs representation checks, not signature or execution
// validation. Those remain owned by query/broadcast entry points.
func (t *Transaction) UnmarshalBinary(raw []byte) error {
	if len(raw) == 0 {
		return fmt.Errorf("empty transaction")
	}
	kind := LegacyTxType
	payload := raw
	if raw[0] < 0x80 {
		kind = raw[0]
		if kind == LegacyTxType || kind > SetCodeTxType {
			return fmt.Errorf("unsupported transaction type %d", kind)
		}
		payload = raw[1:]
	}
	value, err := rlp.Parse(payload)
	if err != nil {
		return err
	}
	var network []byte
	if kind == BlobTxType {
		fields, e := value.List()
		if e != nil {
			return e
		}
		if len(fields) > 0 {
			if _, e = fields[0].List(); e == nil {
				if err = validateBlobWrapper(fields); err != nil {
					return err
				}
				value = fields[0]
				network = append([]byte(nil), raw...)
			}
		}
	}
	decoded, err := decodeTxPayload(kind, value)
	if err != nil {
		return err
	}
	t.inner = decoded
	t.network = network
	return nil
}
func validateBlobWrapper(fields []rlp.Value) error {
	if len(fields) < 2 {
		return fmt.Errorf("incomplete blob wrapper")
	}
	var blobs, commitments, proofs rlp.Value
	if _, e := fields[1].List(); e == nil {
		if len(fields) != wrapper4844FieldCount {
			return fmt.Errorf("invalid original blob wrapper count")
		}
		blobs = fields[wrapper4844Blobs]
		commitments = fields[wrapper4844Commitments]
		proofs = fields[wrapper4844Proofs]
	} else {
		if len(fields) != wrapper7594FieldCount {
			return fmt.Errorf("invalid versioned blob wrapper count")
		}
		version, e := fields[wrapper7594WrapperVersion].Uint64()
		if e != nil {
			return e
		}
		if version != protocolBlobWrapperVersion {
			return fmt.Errorf("unsupported blob wrapper version %d", version)
		}
		blobs = fields[wrapper7594Blobs]
		commitments = fields[wrapper7594Commitments]
		proofs = fields[wrapper7594CellProofs]
	}
	// Width constants are generated from pinned EIP-4844 type/constant definitions.
	for _, part := range []struct {
		v     rlp.Value
		width int
	}{{blobs, protocolBlobBytes}, {commitments, protocolKZGBytes}, {proofs, protocolKZGBytes}} {
		values, e := part.v.List()
		if e != nil {
			return e
		}
		for _, v := range values {
			b, e := v.Bytes()
			if e != nil {
				return e
			}
			if len(b) != part.width {
				return fmt.Errorf("blob wrapper element: expected %d bytes, got %d", part.width, len(b))
			}
		}
	}
	return nil
}
