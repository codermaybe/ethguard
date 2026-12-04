package pool

import (
	"fmt"

	upstream "github.com/codermaybe/ethguard/internal/sources/transport"
	"github.com/codermaybe/ethguard/rpc"
)

// ConnectionOwner attaches one already-admitted fixed-fleet reservation. The
// release function belongs to the source lifetime, including retired readers;
// it is not called when one connection generation is replaced.
type ConnectionOwner struct {
	SourceID string
	Release  func()
}

// ConnectionReadLimit reports the dialer's immutable duplex ceiling. Zero
// means that this source does not declare a shared duplex reader.
func (s *Source) ConnectionReadLimit() int64 { return s.connectionReadLimit }

// AttachConnectionOwners attaches the complete frozen duplex fleet atomically,
// before any source has dialed. Failure consumes none of the supplied releases.
// Pool depends only on lifecycle callbacks, never on runtime's budget types.
func (p *Pool) AttachConnectionOwners(owners []ConnectionOwner) error {
	p.mu.RLock()
	defer p.mu.RUnlock()
	if p.closed {
		return ErrClosed
	}
	for _, source := range p.sources {
		source.mu.Lock()
	}
	defer func() {
		for _, source := range p.sources {
			source.mu.Unlock()
		}
	}()
	expected := 0
	for _, source := range p.sources {
		if source.connectionReadLimit <= 0 {
			continue
		}
		expected++
		if !source.supportsBoundedReads || source.closed || source.client != nil || source.dialing != nil || source.retiring != nil || source.connectionOwner != nil {
			return fmt.Errorf("pool: connection owner requires an unused bounded source: %w", upstream.ErrBoundedReadUnsupported)
		}
		matches := 0
		for _, owner := range owners {
			if owner.SourceID == source.id && owner.Release != nil {
				matches++
			}
		}
		if matches != 1 {
			return fmt.Errorf("pool: each duplex source requires exactly one owner: %w", rpc.ErrInvalidRequest)
		}
	}
	if len(owners) != expected {
		return fmt.Errorf("pool: connection owners do not match the frozen duplex fleet: %w", rpc.ErrInvalidRequest)
	}
	for _, source := range p.sources {
		for _, owner := range owners {
			if owner.SourceID == source.id {
				source.connectionOwner = owner.Release
			}
		}
	}
	return nil
}

func (s *Source) checkConnectionTransport(client upstream.Transport) error {
	lifecycle, ok := client.(upstream.ConnectionLifecycle)
	if !ok || lifecycle.Done() == nil {
		return fmt.Errorf("pool: bounded duplex transport has no completion signal: %w", upstream.ErrBoundedReadUnsupported)
	}
	limits, ok := client.(upstream.ConnectionReadLimiter)
	if !ok || limits.ConnectionReadLimit() != s.connectionReadLimit {
		return fmt.Errorf("pool: duplex transport differs from its frozen connection ceiling: %w", upstream.ErrBoundedReadUnsupported)
	}
	return nil
}

func (s *Source) retireConnectionLocked(client upstream.Transport) {
	if s.connectionOwner == nil || client == nil {
		return
	}
	if lifecycle, ok := client.(upstream.ConnectionLifecycle); ok {
		s.retiring = lifecycle.Done()
	}
}

func (s *Source) releaseConnectionOwner(dialDone <-chan struct{}, release func()) {
	if dialDone != nil {
		<-dialDone
	}
	s.mu.RLock()
	retired := s.retiring
	s.mu.RUnlock()
	if retired != nil {
		<-retired
	}
	// Closed sources cannot dial again. Clear source-owned references before
	// returning the fixed reservation; callback idempotence is an extra guard.
	s.mu.Lock()
	s.retiring, s.connectionOwner = nil, nil
	s.mu.Unlock()
	release()
}
