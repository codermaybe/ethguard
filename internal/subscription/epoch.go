package subscription

import (
	"errors"
	"sync"
)

// SourceEpoch identifies one source attempt within a single HeadSubscription.
// Opening an attempt advances its generation even if subscription setup fails.
// It does not identify a physical connection or an epoch in another subscription.
// Head associates notifications with the receiving attempt. Nonempty
// Notification.SourceID and nonzero Notification.Generation are checked against
// this epoch; an omitted tag makes no assertion about that component.
type SourceEpoch struct {
	SourceID string
	// Generation increases independently for this source in its owning Head stream.
	Generation uint64
}

var (
	ErrEpochClosed = errors.New("subscription: epoch gate closed")
	ErrEpochStale  = errors.New("subscription: stale source epoch")
)

// EpochGate is a HeadSubscription's concurrent validity view of source attempts.
// The Head owner opens and retires epochs while its serial HeadTracker maintains
// path state separately. Content workers can revalidate captured epochs without
// taking the owner's lock. Fixed membership and physical connections are unchanged.
type EpochGate struct {
	mu          sync.RWMutex
	generations map[string]uint64
	active      map[string]bool
	closed      bool
}

// NewEpochGate creates a gate for one Head subscription's fixed source snapshot.
// Membership is immutable for the gate lifetime.
func NewEpochGate(sourceIDs []string) (*EpochGate, error) {
	g := &EpochGate{generations: make(map[string]uint64, len(sourceIDs)), active: make(map[string]bool, len(sourceIDs))}
	for _, sourceID := range sourceIDs {
		if sourceID == "" {
			return nil, ErrUnknownSource
		}
		if _, exists := g.generations[sourceID]; exists {
			return nil, ErrUnknownSource
		}
		g.generations[sourceID] = 0
	}
	return g, nil
}

// Open admits one source attempt before subscription setup. Its generation is
// strictly increasing for that source and independent of other sources.
func (g *EpochGate) Open(sourceID string) (SourceEpoch, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.closed {
		return SourceEpoch{}, ErrEpochClosed
	}
	generation, ok := g.generations[sourceID]
	if !ok {
		return SourceEpoch{}, ErrUnknownSource
	}
	generation++
	g.generations[sourceID] = generation
	g.active[sourceID] = true
	return SourceEpoch{SourceID: sourceID, Generation: generation}, nil
}

// Retire makes an ended attempt unavailable before its cleanup waits.
// A late retirement cannot invalidate a newer epoch for the same source.
// The generation counter remains monotonic across the inactive interval.
func (g *EpochGate) Retire(epoch SourceEpoch) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if epoch.Generation != 0 && g.generations[epoch.SourceID] == epoch.Generation {
		g.active[epoch.SourceID] = false
	}
}

// Accept reports whether an observation belongs to the source's active epoch.
// A stale observation is rejected without changing quorum membership or source
// health state.
func (g *EpochGate) Accept(epoch SourceEpoch) error {
	g.mu.RLock()
	defer g.mu.RUnlock()
	if g.closed {
		return ErrEpochClosed
	}
	generation, ok := g.generations[epoch.SourceID]
	if !ok {
		return ErrUnknownSource
	}
	if epoch.Generation == 0 || generation != epoch.Generation || !g.active[epoch.SourceID] {
		return ErrEpochStale
	}
	return nil
}

// Current returns the active epoch for one source. Callers capture it before a
// content request and revalidate after the response so an ended attempt cannot
// contribute a late answer.
func (g *EpochGate) Current(sourceID string) (SourceEpoch, error) {
	g.mu.RLock()
	defer g.mu.RUnlock()
	if g.closed {
		return SourceEpoch{}, ErrEpochClosed
	}
	generation, ok := g.generations[sourceID]
	if !ok {
		return SourceEpoch{}, ErrUnknownSource
	}
	if generation == 0 || !g.active[sourceID] {
		return SourceEpoch{}, ErrEpochStale
	}
	return SourceEpoch{SourceID: sourceID, Generation: generation}, nil
}

// Close prevents new epochs and rejects all subsequent observations. It does
// not alter the caller's fixed source snapshot or emit a quorum result.
func (g *EpochGate) Close() {
	g.mu.Lock()
	g.closed = true
	g.mu.Unlock()
}
