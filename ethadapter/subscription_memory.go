package ethadapter

import (
	"context"
	"sync"

	"github.com/codermaybe/ethguard"
	"github.com/codermaybe/ethguard/internal/client/adapterbridge"
)

// The controlled allowance separates four 4*n groups: the final geth graph,
// field decoding temporaries, current-item/hash/RLP/error scratch, and object
// capacity/structure slack. The fixed group covers bounded reports and audit
// records. n is the complete native destination reservation, not wire bytes.
// This is an experimental logical allowance, not a heap or RSS guarantee.
func subscriptionConversionBytes(n uint64, controlled bool) (uint64, error) {
	multiplier, fixed := uint64(8), uint64(4096)
	if controlled {
		multiplier, fixed = 16, 64<<10
	}
	if n > (^uint64(0)-fixed)/multiplier {
		return 0, ethguard.ErrHeadMemoryBudget
	}
	return n*multiplier + fixed, nil
}

type ordinarySubscriptionStream struct{ memory *bridgeMemory }

func (s ordinarySubscriptionStream) FixedBytes() uint64 { return 0 }
func (s ordinarySubscriptionStream) Release()           {}
func (s ordinarySubscriptionStream) Reserve(n uint64) (adapterbridge.LocalReservation, error) {
	release, err := s.memory.Reserve(n)
	if err != nil {
		return nil, err
	}
	return &ordinarySubscriptionReservation{release: release}, nil
}

type ordinarySubscriptionReservation struct {
	release func()
	once    sync.Once
}

func (r *ordinarySubscriptionReservation) Process(_ context.Context, fn func() error) error {
	return fn()
}
func (r *ordinarySubscriptionReservation) Release() { r.once.Do(r.release) }

type incomingAdmission struct {
	stream   adapterbridge.StreamScope
	token    adapterbridge.LocalReservation
	bytes    uint64
	rejected bool
}

func (a *incomingAdmission) Reserve(n uint64) (func(), error) {
	if a.token != nil {
		a.rejected = true
		return nil, ethguard.ErrHeadMemoryBudget
	}
	token, err := a.stream.Reserve(n)
	if err != nil {
		a.rejected = true
		return nil, err
	}
	a.bytes, a.token = n, token
	return token.Release, nil
}

// Head's typed projection uses exactly the incoming reservation obtained by
// this Next. Waiting for Next and the nonblocking Reserve never acquire D.
// Ordinary admission deliberately does not expose this optional capability.
type controlledIncomingAdmission struct{ *incomingAdmission }

func (a controlledIncomingAdmission) Process(ctx context.Context, fn func() error) error {
	if a.token == nil {
		return ethguard.ErrHeadMemoryBudget
	}
	return a.token.Process(ctx, fn)
}
