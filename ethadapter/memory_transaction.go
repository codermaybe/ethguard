package ethadapter

import (
	"math/big"
	"reflect"
	"strconv"
	"sync/atomic"
	"time"

	"github.com/codermaybe/ethguard/rpc"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
)

// This is a closed layout contract for geth v1.17.10. It never calls Interface,
// copies an inner payload, or reads the transaction's concurrently written caches.
// New payload fields/types must be audited before this checker accepts them.
type transactionField struct {
	name string
	kind byte
}

var legacyShape = []transactionField{{"Nonce", 'u'}, {"GasPrice", 'b'}, {"Gas", 'u'}, {"To", 'p'}, {"Value", 'b'}, {"Data", 'd'}, {"V", 'b'}, {"R", 'b'}, {"S", 'b'}}
var accessShape = []transactionField{{"ChainID", 'b'}, {"Nonce", 'u'}, {"GasPrice", 'b'}, {"Gas", 'u'}, {"To", 'p'}, {"Value", 'b'}, {"Data", 'd'}, {"AccessList", 'a'}, {"V", 'b'}, {"R", 'b'}, {"S", 'b'}}
var dynamicShape = []transactionField{{"ChainID", 'b'}, {"Nonce", 'u'}, {"GasTipCap", 'b'}, {"GasFeeCap", 'b'}, {"Gas", 'u'}, {"To", 'p'}, {"Value", 'b'}, {"Data", 'd'}, {"AccessList", 'a'}, {"V", 'b'}, {"R", 'b'}, {"S", 'b'}}
var blobShape = []transactionField{{"ChainID", 'q'}, {"Nonce", 'u'}, {"GasTipCap", 'q'}, {"GasFeeCap", 'q'}, {"Gas", 'u'}, {"To", 'h'}, {"Value", 'q'}, {"Data", 'd'}, {"AccessList", 'a'}, {"BlobFeeCap", 'q'}, {"BlobHashes", 'l'}, {"Sidecar", 'c'}, {"V", 'q'}, {"R", 'q'}, {"S", 'q'}}
var setCodeShape = []transactionField{{"ChainID", 'q'}, {"Nonce", 'u'}, {"GasTipCap", 'q'}, {"GasFeeCap", 'q'}, {"Gas", 'u'}, {"To", 'h'}, {"Value", 'q'}, {"Data", 'd'}, {"AccessList", 'a'}, {"AuthList", 's'}, {"V", 'q'}, {"R", 'q'}, {"S", 'q'}}

func uint256Layout(t reflect.Type) bool {
	return t.PkgPath() == "github.com/holiman/uint256" && t.Name() == "Int" && t.Kind() == reflect.Array && t.Len() == 4 && t.Elem() == reflect.TypeFor[uint64]()
}
func bigIntLayout() bool {
	t := reflect.TypeFor[big.Int]()
	if t.Kind() != reflect.Struct || t.NumField() != 2 {
		return false
	}
	neg, abs := t.Field(0), t.Field(1)
	return neg.Name == "neg" && neg.Type == reflect.TypeFor[bool]() && abs.Name == "abs" && abs.Type.PkgPath() == "math/big" && abs.Type.Name() == "nat" && abs.Type.Kind() == reflect.Slice && abs.Type.Elem() == reflect.TypeFor[big.Word]() && abs.Type.Elem().Kind() == reflect.Uint && abs.Type.Elem().Size() == uintptr(strconv.IntSize/8)
}
func transactionFieldType(t reflect.Type, kind byte) bool {
	switch kind {
	case 'u':
		return t == reflect.TypeFor[uint64]()
	case 'b':
		return t == reflect.TypeFor[*big.Int]() && bigIntLayout()
	case 'q':
		return t.Kind() == reflect.Pointer && uint256Layout(t.Elem())
	case 'p':
		return t == reflect.TypeFor[*common.Address]()
	case 'h':
		return t == reflect.TypeFor[common.Address]()
	case 'd':
		return t == reflect.TypeFor[[]byte]()
	case 'a':
		return t == reflect.TypeFor[types.AccessList]() && accessListLayout()
	case 'l':
		return t == reflect.TypeFor[[]common.Hash]()
	case 's':
		return t == reflect.TypeFor[[]types.SetCodeAuthorization]() && authorizationLayout()
	case 'c':
		return t == reflect.TypeFor[*types.BlobTxSidecar]() && sidecarLayout()
	}
	return false
}
func accessListLayout() bool {
	t := reflect.TypeFor[types.AccessTuple]()
	return t.NumField() == 2 && t.Field(0).Name == "Address" && t.Field(0).Type == reflect.TypeFor[common.Address]() && t.Field(1).Name == "StorageKeys" && t.Field(1).Type == reflect.TypeFor[[]common.Hash]()
}
func authorizationLayout() bool {
	t := reflect.TypeFor[types.SetCodeAuthorization]()
	if t.NumField() != 6 {
		return false
	}
	for i, name := range [...]string{"ChainID", "Address", "Nonce", "V", "R", "S"} {
		f := t.Field(i)
		if f.Name != name {
			return false
		}
		switch i {
		case 0, 4, 5:
			if !uint256Layout(f.Type) {
				return false
			}
		case 1:
			if f.Type != reflect.TypeFor[common.Address]() {
				return false
			}
		case 2:
			if f.Type != reflect.TypeFor[uint64]() {
				return false
			}
		case 3:
			if f.Type != reflect.TypeFor[uint8]() {
				return false
			}
		}
	}
	return true
}
func sidecarLayout() bool {
	t := reflect.TypeFor[types.BlobTxSidecar]()
	if t.NumField() != 4 || t.Field(0).Name != "Version" || t.Field(0).Type != reflect.TypeFor[byte]() {
		return false
	}
	for i, name := range [...]string{"Blobs", "Commitments", "Proofs"} {
		f := t.Field(i + 1)
		if f.Name != name || f.Type.Kind() != reflect.Slice {
			return false
		}
		a := f.Type.Elem()
		want := 48
		if i == 0 {
			want = 131072
		}
		if a.Kind() != reflect.Array || a.Len() != want || a.Elem() != reflect.TypeFor[byte]() || a.PkgPath() != "github.com/ethereum/go-ethereum/crypto/kzg4844" {
			return false
		}
		if a.Name() != [...]string{"Blob", "Commitment", "Proof"}[i] {
			return false
		}
	}
	return true
}
func transactionLayout(t reflect.Type, fields []transactionField) bool {
	if t.Kind() != reflect.Struct || t.NumField() != len(fields) {
		return false
	}
	for i, want := range fields {
		f := t.Field(i)
		if f.Name != want.name || !transactionFieldType(f.Type, want.kind) {
			return false
		}
	}
	return true
}
func (s *inputShape) transaction(tx *types.Transaction, depth int) {
	if tx == nil {
		s.err = rpc.ErrInvalidRequest
		return
	}
	t := reflect.TypeFor[types.Transaction]()
	if t.Kind() != reflect.Struct || t.NumField() != 5 || t.Field(0).Name != "inner" || t.Field(0).Type != reflect.TypeFor[types.TxData]() {
		s.err = rpc.ErrInvalidRequest
		return
	}
	for i, name := range [...]string{"inner", "time", "hash", "size", "from"} {
		if t.Field(i).Name != name {
			s.err = rpc.ErrInvalidRequest
			return
		}
	}
	// Cache type metadata is checked without accessing a cache value.
	if t.Field(1).Type != reflect.TypeFor[time.Time]() || t.Field(2).Type != reflect.TypeFor[atomic.Pointer[common.Hash]]() || t.Field(3).Type != reflect.TypeFor[atomic.Uint64]() || t.Field(4).Type.PkgPath() != "sync/atomic" || t.Field(4).Type.Name() != "Pointer[github.com/ethereum/go-ethereum/core/types.sigCache]" {
		s.err = rpc.ErrInvalidRequest
		return
	}
	inner := reflect.ValueOf(tx).Elem().Field(0)
	if inner.IsNil() {
		s.err = rpc.ErrInvalidRequest
		return
	}
	inner = inner.Elem()
	var fields []transactionField
	switch inner.Type() {
	case reflect.TypeFor[*types.LegacyTx]():
		fields = legacyShape
	case reflect.TypeFor[*types.AccessListTx]():
		fields = accessShape
	case reflect.TypeFor[*types.DynamicFeeTx]():
		fields = dynamicShape
	case reflect.TypeFor[*types.BlobTx]():
		fields = blobShape
	case reflect.TypeFor[*types.SetCodeTx]():
		fields = setCodeShape
	default:
		s.err = rpc.ErrInvalidRequest
		return
	}
	if inner.IsNil() || !transactionLayout(inner.Type().Elem(), fields) {
		s.err = rpc.ErrInvalidRequest
		return
	}
	inner = inner.Elem()
	if !s.level(depth + 11) {
		return
	}
	s.take(1536, 128) // fixed DTO keys/union members, sender context and RLP framing
	for i, f := range fields {
		if s.err != nil {
			return
		}
		v := inner.Field(i)
		switch f.kind {
		case 'b':
			if v.IsNil() {
				s.take(4, 0)
				continue
			}
			n := uint64(v.Elem().Field(1).Len())
			wordHex := uint64(strconv.IntSize / 4)
			if s.bytes < 5 || n > (s.bytes-5)/wordHex {
				s.err = rpc.ErrMemoryBudget
				return
			}
			s.take(n*wordHex+5, 0)
			if f.name == "GasFeeCap" || inner.Type() == reflect.TypeFor[types.LegacyTx]() && f.name == "V" {
				// Sender DTO adds effective gasPrice from the fee cap; geth
				// derives a legacy chainId from V while producing its JSON.
				s.take(n*wordHex+5, 0)
			}
		case 'q':
			s.take(69, 0)
			if f.name == "GasFeeCap" {
				s.take(69, 0)
			}
		case 'd':
			s.hex(v.Len())
		case 'a':
			if !s.list(v.Len(), 128, depth+1) {
				return
			}
			s.repeat(v.Len(), 0, 8)
			for j := 0; j < v.Len(); j++ {
				if !s.list(v.Index(j).Field(1).Len(), 69, depth+3) {
					return
				}
			}
		case 'l':
			s.list(v.Len(), 69, depth+1)
		case 's':
			if s.list(v.Len(), 384, depth+1) {
				s.repeat(v.Len(), 0, 16)
			}
		case 'c':
			if v.IsNil() {
				continue
			}
			v = v.Elem()
			for j, width := range [...]uint64{2*131072 + 5, 2*48 + 5, 2*48 + 5} {
				if !s.list(v.Field(j+1).Len(), width, depth+2) {
					return
				}
			}
		}
	}
}
