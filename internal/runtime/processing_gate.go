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
	if s.owner == nil || s.lease == nil || s.owner.callMemory == nil || s.lease.budget != s.owner.callMemory || s.owner.processing == nil {
		return nil, errCallReservation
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

func acquireProcessing(ctx context.Context, gate adjudication.ProcessingGate) (func(), error) {
	if gate == nil {
		return func() {}, nil
	}
	return gate.Acquire(ctx)
}
