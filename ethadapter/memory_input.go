package ethadapter

import (
	"math/big"
	"time"

	"github.com/codermaybe/ethguard/internal/client/adapterbridge"
	"github.com/codermaybe/ethguard/rpc"
	ethereum "github.com/ethereum/go-ethereum"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/ethclient"
	gethrpc "github.com/ethereum/go-ethereum/rpc"
)

// inputShape only visits the finite immutable input types used by this adapter.
// It counts a conservative encoded shape before any getter that copies, JSON,
// hex formatting or geth hash/encoding. It never calls caller code.
type inputShape struct {
	bytes, items uint64
	depth        int
	err          error
}

func checkMemoryInput(l adapterbridge.InputLimits, values ...any) error {
	_, err := measureMemoryInput(l, values...)
	return err
}

// measureMemoryInput reports the same bounded scan used by ordinary call
// admission. Subscription setup retains only this actual shape during handoff.
func measureMemoryInput(l adapterbridge.InputLimits, values ...any) (adapterbridge.InputShape, error) {
	if len(values) == 0 {
		return adapterbridge.InputShape{}, nil
	}
	if l.MaxBytes <= 0 || l.MaxDepth <= 0 {
		return adapterbridge.InputShape{}, rpc.ErrMemoryBudget
	}
	s := inputShape{bytes: uint64(l.MaxBytes), items: l.MaxItems, depth: l.MaxDepth}
	s.take(96, 8) // native request envelope and parameter separators
	for _, v := range values {
		if s.err != nil {
			break
		}
		s.value(v, 1)
	}
	if s.err != nil {
		return adapterbridge.InputShape{}, s.err
	}
	return adapterbridge.InputShape{Bytes: uint64(l.MaxBytes) - s.bytes, Items: l.MaxItems - s.items}, nil
}

func (s *inputShape) take(bytes, items uint64) {
	if s.err != nil {
		return
	}
	if bytes > s.bytes || items > s.items {
		s.err = rpc.ErrMemoryBudget
		return
	}
	s.bytes -= bytes
	s.items -= items
}
func (s *inputShape) repeat(n int, bytes, items uint64) {
	if s.err != nil {
		return
	}
	count := uint64(n)
	if n < 0 || (bytes != 0 && count > s.bytes/bytes) || (items != 0 && count > s.items/items) {
		s.err = rpc.ErrMemoryBudget
		return
	}
	s.take(count*bytes, count*items)
}
func (s *inputShape) level(depth int) bool {
	if s.err != nil {
		return false
	}
	if depth > s.depth {
		s.err = rpc.ErrMemoryBudget
		return false
	}
	return true
}
func (s *inputShape) list(n int, width uint64, depth int) bool {
	if !s.level(depth) {
		return false
	}
	s.take(2, 1)
	if s.err != nil {
		return false
	}
	s.repeat(n, width, 1)
	return s.err == nil
}
func (s *inputShape) hex(n int) {
	if s.err != nil {
		return
	}
	if s.bytes < 4 || uint64(n) > (s.bytes-4)/2 {
		s.err = rpc.ErrMemoryBudget
		return
	}
	s.take(2*uint64(n)+4, 0)
}
func (s *inputShape) big(n *big.Int) {
	if n == nil {
		s.take(4, 0)
		return
	}
	bits := uint64(n.BitLen())
	s.take(bits/4+min(bits%4, uint64(1))+5, 0)
}
func (s *inputShape) value(v any, depth int) {
	if !s.level(depth) {
		return
	}
	switch v := v.(type) {
	case *big.Int:
		s.take(0, 1)
		if v == nil {
			s.take(8, 0)
		} else {
			// Native auxiliary block numbers are scanned before formatting
			// using BitLen+8, which also bounds the later hex string.
			s.take(uint64(v.BitLen())+8, 0)
		}
	case common.Address:
		s.take(45, 1)
	case common.Hash:
		s.take(69, 1)
	case uint, uint64:
		s.take(24, 1)
	case *time.Duration:
		s.take(24, 1)
	case []byte:
		s.take(0, 1)
		s.hex(len(v))
	case []float64:
		s.list(len(v), 32, depth)
	case gethrpc.BlockNumberOrHash:
		s.level(depth + 7)
		s.take(384, 24)
	case *gethrpc.BlockNumberOrHash:
		s.level(depth + 7)
		s.take(384, 24)
	case ethereum.CallMsg:
		s.call(v, depth)
	case ethereum.FilterQuery:
		s.filter(v, depth)
	case *ethereum.TransactionReceiptsQuery:
		s.receipts(v, depth)
	case ethclient.SimulateOptions:
		s.simulate(v, depth)
	case *types.Transaction:
		s.transaction(v, depth)
	default:
		s.err = rpc.ErrInvalidRequest
	}
}
func (s *inputShape) receipts(v *ethereum.TransactionReceiptsQuery, depth int) {
	if v == nil {
		return
	}
	if !s.level(depth + 4) {
		return
	}
	s.take(128, 16)
	s.list(len(v.TransactionHashes), 69, depth+2)
}
func (s *inputShape) access(v types.AccessList, depth int) {
	if !s.list(len(v), 128, depth) {
		return
	}
	s.repeat(len(v), 0, 8)
	for _, tuple := range v {
		if !s.list(len(tuple.StorageKeys), 69, depth+2) {
			return
		}
	}
}
func (s *inputShape) call(v ethereum.CallMsg, depth int) {
	// Include the generated DTO's optional pointers and union wrappers, not
	// merely the shallower JSON tree produced by its custom marshaler.
	if !s.level(depth+7) || !accessListLayout() || !authorizationLayout() {
		if s.err == nil {
			s.err = rpc.ErrInvalidRequest
		}
		return
	}
	s.take(768, 128)
	for _, n := range []*big.Int{v.GasPrice, v.GasFeeCap, v.GasTipCap, v.BlobGasFeeCap, v.Value} {
		s.big(n)
	}
	s.hex(len(v.Data))
	s.access(v.AccessList, depth+1)
	s.list(len(v.BlobHashes), 69, depth+1)
	if s.list(len(v.AuthorizationList), 384, depth+1) {
		s.repeat(len(v.AuthorizationList), 0, 16)
	}
}
func (s *inputShape) filter(v ethereum.FilterQuery, depth int) {
	if !s.level(depth + 11) {
		return
	}
	s.take(512, 64)
	s.big(v.FromBlock)
	s.big(v.ToBlock)
	if !s.list(len(v.Addresses), 45, depth+1) || !s.list(len(v.Topics), 128, depth+1) {
		return
	}
	s.repeat(len(v.Topics), 0, 8)
	for _, topic := range v.Topics {
		if !s.list(len(topic), 69, depth+2) {
			return
		}
	}
}
func (s *inputShape) simulate(v ethclient.SimulateOptions, depth int) {
	if !s.level(depth + 15) {
		return
	}
	s.take(256, 32)
	if !s.list(len(v.BlockStateCalls), 256, depth+1) {
		return
	}
	for _, block := range v.BlockStateCalls {
		s.take(0, 32)
		if !s.list(len(block.Calls), 1, depth+3) {
			return
		}
		for _, call := range block.Calls {
			s.call(call, depth+4)
			// authorizationList is retained as raw additional data by the
			// simulation DTO, whose native scanner charges six raw bytes.
			s.repeat(len(call.AuthorizationList), 5*384, 0)
			if s.err != nil {
				return
			}
		}
		if b := block.BlockOverrides; b != nil {
			s.take(512, 64)
			s.big(b.Number)
			s.big(b.Difficulty)
			for i := 0; i < 5; i++ {
				// Difficulty likewise survives as a raw additional property.
				s.big(b.Difficulty)
			}
			s.big(b.BaseFee)
		}
		if !s.list(len(block.StateOverrides), 384, depth+3) {
			return
		}
		for _, account := range block.StateOverrides {
			s.take(0, 32)
			s.big(account.Balance)
			s.hex(len(account.Code))
			if !s.list(len(account.State), 138, depth+5) || !s.list(len(account.StateDiff), 138, depth+5) {
				return
			}
			s.repeat(len(account.State), 0, 1)
			s.repeat(len(account.StateDiff), 0, 1)
		}
	}
}
