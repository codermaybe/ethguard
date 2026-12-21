package protocol

import (
	"fmt"
	"math/big"

	"github.com/codermaybe/ethguard/internal/protocol/rlp"
)

func copyBig(n *big.Int) *big.Int {
	if n == nil {
		return new(big.Int)
	}
	return new(big.Int).Set(n)
}
func decodeFixed(v rlp.Value, out []byte) error {
	b, err := v.Bytes()
	if err != nil {
		return err
	}
	if len(b) != len(out) {
		return fmt.Errorf("expected %d bytes, got %d", len(out), len(b))
	}
	copy(out, b)
	return nil
}
func decodeByte(v rlp.Value) (uint8, error) {
	n, e := v.Uint64()
	if e != nil {
		return 0, e
	}
	if n > 255 {
		return 0, fmt.Errorf("integer exceeds uint8")
	}
	return uint8(n), nil
}
func encodeOptionalAddress(a *Address) []byte {
	if a == nil {
		return rlp.EncodeBytes(nil)
	}
	return rlp.EncodeBytes(a[:])
}
func decodeOptionalAddress(v rlp.Value) (*Address, error) {
	b, e := v.Bytes()
	if e != nil {
		return nil, e
	}
	if len(b) == 0 {
		return nil, nil
	}
	if len(b) != len(Address{}) {
		return nil, fmt.Errorf("expected %d bytes, got %d", len(Address{}), len(b))
	}
	// Bytes returned an owned copy. Its checked span is the address storage.
	return (*Address)(b), nil
}
func encodeHashes(values []Hash) []byte {
	items := make([][]byte, len(values))
	for i := range values {
		items[i] = rlp.EncodeBytes(values[i][:])
	}
	return rlp.EncodeList(items...)
}
func decodeHashes(v rlp.Value) ([]Hash, error) {
	items, e := v.List()
	if e != nil {
		return nil, e
	}
	out := make([]Hash, len(items))
	for i := range items {
		if e = decodeFixed(items[i], out[i][:]); e != nil {
			return nil, e
		}
	}
	return out, nil
}
func encodeAccessList(values AccessList) []byte {
	items := make([][]byte, len(values))
	for i := range values {
		items[i] = encodeAccessTuple(&values[i])
	}
	return rlp.EncodeList(items...)
}
func decodeAccessList(v rlp.Value) (AccessList, error) {
	items, e := v.List()
	if e != nil {
		return nil, e
	}
	out := make(AccessList, len(items))
	for i := range items {
		value, e := decodeAccessTuple(items[i])
		if e != nil {
			return nil, e
		}
		out[i] = *value
	}
	return out, nil
}
func encodeAuthorizations(values []SetCodeAuthorization) []byte {
	items := make([][]byte, len(values))
	for i := range values {
		items[i] = encodeSetCodeAuthorization(&values[i])
	}
	return rlp.EncodeList(items...)
}
func decodeAuthorizations(v rlp.Value) ([]SetCodeAuthorization, error) {
	items, e := v.List()
	if e != nil {
		return nil, e
	}
	out := make([]SetCodeAuthorization, len(items))
	for i := range items {
		value, e := decodeSetCodeAuthorization(items[i])
		if e != nil {
			return nil, e
		}
		out[i] = *value
	}
	return out, nil
}
func encodeLogs(values []*Log) []byte {
	items := make([][]byte, len(values))
	for i := range values {
		items[i] = encodeLog(values[i])
	}
	return rlp.EncodeList(items...)
}
func decodeLogs(v rlp.Value) ([]*Log, error) {
	items, e := v.List()
	if e != nil {
		return nil, e
	}
	out := make([]*Log, len(items))
	for i := range items {
		value, e := decodeLog(items[i])
		if e != nil {
			return nil, e
		}
		out[i] = value
	}
	return out, nil
}
func copyAccessList(values AccessList) AccessList {
	out := append(AccessList(nil), values...)
	for i := range out {
		out[i].StorageKeys = append([]Hash(nil), out[i].StorageKeys...)
	}
	return out
}
func copyAuthorizations(values []SetCodeAuthorization) []SetCodeAuthorization {
	out := append([]SetCodeAuthorization(nil), values...)
	for i := range out {
		out[i].ChainID = copyBig(out[i].ChainID)
		out[i].R = copyBig(out[i].R)
		out[i].S = copyBig(out[i].S)
	}
	return out
}
func encodeReceiptState(state []byte, status uint64) []byte {
	if len(state) > 0 {
		return rlp.EncodeBytes(state)
	}
	if status != 0 {
		return rlp.EncodeUint64(1)
	}
	return rlp.EncodeUint64(0)
}
func decodeReceiptState(v rlp.Value) ([]byte, uint64, error) {
	b, e := v.Bytes()
	if e != nil {
		return nil, 0, e
	}
	if len(b) == len(Hash{}) {
		return b, 0, nil
	}
	if len(b) == 0 {
		return nil, 0, nil
	}
	if len(b) == 1 && b[0] == 1 {
		return nil, 1, nil
	}
	return nil, 0, fmt.Errorf("invalid receipt state/status")
}
