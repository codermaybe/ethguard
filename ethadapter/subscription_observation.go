package ethadapter

import (
	"math/big"

	"github.com/codermaybe/ethguard/internal/client/adapterbridge"
	ethereum "github.com/ethereum/go-ethereum"
)

func releaseSubscriptionObservation(o adapterbridge.ObservationLease) {
	if o != nil {
		o.Release()
	}
}
func emptySubscriptionInput() (uint64, bool) { return 0, false }

type subscriptionInputObservation struct {
	bytes    uint64
	overflow bool
}

func (s *subscriptionInputObservation) add(n uint64) {
	if n > ^uint64(0)-s.bytes {
		s.bytes = ^uint64(0)
		s.overflow = true
	} else {
		s.bytes += n
	}
}
func (s *subscriptionInputObservation) items(n int, unit uint64) {
	if uint64(n) > ^uint64(0)/unit {
		s.add(^uint64(0))
		s.overflow = true
	} else {
		s.add(uint64(n) * unit)
	}
}
func (s *subscriptionInputObservation) integer(n *big.Int) {
	if n != nil {
		s.items(len(n.Bits()), 128)
	}
}
func observeFilterInput(q ethereum.FilterQuery) (uint64, bool) {
	s := subscriptionInputObservation{bytes: 4096}
	s.integer(q.FromBlock)
	s.integer(q.ToBlock)
	s.items(len(q.Addresses), 4096)
	for _, topic := range q.Topics {
		s.add(256)
		s.items(len(topic), 8192)
	}
	return s.bytes, s.overflow
}
func observeReceiptsInput(q *ethereum.TransactionReceiptsQuery) (uint64, bool) {
	s := subscriptionInputObservation{bytes: 4096}
	if q != nil {
		s.items(len(q.TransactionHashes), 8192)
	}
	return s.bytes, s.overflow
}
