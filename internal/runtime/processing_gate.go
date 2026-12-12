package runtime

import (
	"context"
	"sync"

	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
)

// processingGate bounds active library computation, independently of the
// whole-call reservation. Waiting and network ownership never consume a slot.
type processingGate struct{ slots chan struct{} }

var _ adjudication.ProcessingGate = (*processingGate)(nil)

func newProcessingGate(slots int) *processingGate {
	return &processingGate{slots: make(chan struct{}, slots)}
}

func (g *processingGate) Acquire(ctx context.Context) (func(), error) {
	return g.AcquireScopes(ctx, nil)
}

// AcquireScopes waits on the same processing slots while independently
// observing an optional owner. Owner cancellation precedes caller cancellation.
func (g *processingGate) AcquireScopes(ctx, life context.Context) (func(), error) {
	var lifeDone <-chan struct{}
	if life != nil {
		lifeDone = life.Done()
	}
	canceled := func() error {
		if life != nil && life.Err() != nil {
			return life.Err()
		}
		return ctx.Err()
	}
	if err := canceled(); err != nil {
		return nil, err
	}
	select {
	case <-lifeDone:
		return nil, canceled()
	case <-ctx.Done():
		return nil, canceled()
	case g.slots <- struct{}{}:
	}
	var once sync.Once
	release := func() { once.Do(func() { <-g.slots }) }
	if err := canceled(); err != nil {
		release()
		return nil, err
	}
	return release, nil
}

// AcquireProcessing borrows this live root's client's sole processing gate.
// Consuming receive limits does not end the root's ownership. No byte-account
// lock is held while waiting for a processing slot.
func (s *CallReservation) AcquireProcessing(ctx context.Context) (func(), error) {
	if s == nil {
		return func() {}, nil
	}
	if s.owner == nil || s.lease == nil || !s.owner.CallMemoryEnabled() || s.lease.budget != s.owner.callMemory || s.owner.processing == nil {
		return nil, errCallReservation
	}
	if s.session != nil {
		return s.acquireTransactionProcessing(ctx)
	}
	b := s.lease.budget
	b.mu.Lock()
	invalid := s.lease.released || s.lease.bytes == 0
	b.mu.Unlock()
	if invalid {
		return nil, errCallReservation
	}
	release, err := s.owner.processing.Acquire(ctx)
	if err != nil {
		return nil, err
	}
	b.mu.Lock()
	invalid = s.lease.released || s.lease.bytes == 0
	b.mu.Unlock()
	if invalid || ctx.Err() != nil {
		release()
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		return nil, errCallReservation
	}
	return release, nil
}

// MustAcquireDeliveryProcessing borrows the processing gate under
// context.WithoutCancel(ctx) for bounded, network-free fact delivery after an
// operation or round has completed. A live reservation must retain its
// delivery ownership; losing it indicates a violated ownership invariant and
// panics at this single point instead of silently shallow-copying or
// double-publishing.
func (s *CallReservation) MustAcquireDeliveryProcessing(ctx context.Context) func() {
	release, err := s.AcquireProcessing(context.WithoutCancel(ctx))
	if err != nil {
		panic(err)
	}
	return release
}

func (s *CallReservation) transactionProcessingAllowedLocked() bool {
	session := s.session
	if s.round != nil {
		return s.callActiveLocked()
	}
	return session.rootLiveLocked(s) && session.ready && session.residentLiveLocked() && session.current == nil
}

func (s *CallReservation) acquireTransactionProcessing(ctx context.Context) (func(), error) {
	b, session := s.lease.budget, s.session
	b.mu.Lock()
	valid := s.transactionProcessingAllowedLocked()
	b.mu.Unlock()
	if !valid {
		return nil, errCallReservation
	}
	release, err := s.owner.processing.Acquire(ctx)
	if err != nil {
		return nil, err
	}
	b.mu.Lock()
	valid = s.transactionProcessingAllowedLocked()
	if !valid || ctx.Err() != nil {
		b.mu.Unlock()
		release()
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		return nil, errCallReservation
	}
	round := s.round
	if round == nil {
		session.processing++
	} else {
		round.processing++
	}
	b.mu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			// A real slot must be free before its accounting owner can retire.
			release()
			b.mu.Lock()
			if round == nil {
				session.processing--
			} else {
				round.processing--
				session.retireRoundLocked(round)
			}
			resident := session.finalizeLocked()
			b.mu.Unlock()
			resident.Release()
		})
	}, nil
}

func acquireProcessing(ctx context.Context, gate adjudication.ProcessingGate) (func(), error) {
	if gate == nil {
		return func() {}, nil
	}
	return gate.Acquire(ctx)
}
