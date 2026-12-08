package pool

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"sync"
	"time"

	upstream "github.com/codermaybe/ethguard/internal/sources/transport"
	"github.com/codermaybe/ethguard/observe"
	"github.com/codermaybe/ethguard/rpc"
)

var errWaitingForDial = errors.New("pool: waiting for shared dial")

// Source is a single managed RPC endpoint backed by one long-lived upstream.Transport.
// Request paths reuse it rather than dialing per call.
type Source struct {
	mu sync.RWMutex

	name string
	url  string

	// id is a stable identity used for deduplication (typically normalized URL).
	id string

	// dialer dials the endpoint on first use. Injected for testability.
	dialer upstream.Dialer
	// supportsSubscriptions is the dialer's construction-time capability
	// snapshot. Reconnection, source health and mutable dialer options cannot
	// change the membership of subscription voting bases.
	supportsSubscriptions bool
	// supportsBoundedReads freezes the selected dialer's business and
	// identity response-limit capabilities before any lazy dial.
	supportsBoundedReads bool
	// connectionReadLimit is frozen from a duplex dialer. Such a bounded
	// reader requires a fixed connection owner before controlled calls begin.
	connectionReadLimit int64
	connectionOwner     func()
	retiring            <-chan struct{}
	expectedChainID     uint64
	identityMu          sync.Mutex
	identityChecked     bool
	identityInvalid     bool
	identityChecking    chan struct{}

	// life is cancelled when the source closes; it aborts any in-flight dial.
	life       context.Context
	cancelLife context.CancelFunc

	// dialing is non-nil while a goroutine dials on behalf of the source;
	// it is closed when that dial settles, waking all waiters.
	dialing chan struct{}
	// Read recovery shares one half-open attempt across concurrent callers.
	// A gated source never creates one probe per waiting invocation.
	readRecovery     chan struct{}
	lastReadRecovery time.Time

	client upstream.Transport
	stats  monitor
	closed bool
}

// clientForCall returns the shared long-lived client, dialing lazily on first
// use. Concurrent first callers do not each dial: exactly one goroutine
// performs the dial while the others wait on dialing; a waiter can give up
// via its own ctx and then receives errWaitingForDial, which callers must
// not record as a source failure.
func (s *Source) clientForCall(ctx context.Context) (upstream.Transport, error) {
	// The dialer is immutable after construction; a pool built without one
	// fails every call before any dial bookkeeping, so the shared-dial state
	// stays consistent.
	if s.dialer == nil {
		return nil, errors.New("pool: no connection adapter configured; set pool.WithDialer")
	}
	for {
		if client, err, ok := s.cachedClient(); ok {
			return client, err
		}

		// Try to become the dialer without blocking on the network.
		s.mu.Lock()
		if s.closed {
			s.mu.Unlock()
			return nil, ErrClosed
		}
		if s.client != nil {
			client := s.client
			s.mu.Unlock()
			return client, nil
		}
		if retired := s.retiring; retired != nil {
			s.mu.Unlock()
			select {
			case <-retired:
				s.mu.Lock()
				if s.retiring == retired {
					s.retiring = nil
				}
				s.mu.Unlock()
				continue
			case <-ctx.Done():
				return nil, fmt.Errorf("%w: %w", ctx.Err(), errWaitingForDial)
			case <-s.life.Done():
				return nil, ErrClosed
			}
		}
		if s.dialing == nil {
			s.dialing = make(chan struct{})
			dialDone := s.dialing
			s.mu.Unlock()
			client, err := s.dial(ctx)
			s.mu.Lock()
			s.dialing = nil
			close(dialDone)
			s.mu.Unlock()
			return client, err
		}
		wait := s.dialing
		s.mu.Unlock()

		// Someone else is dialing. Wait for their result (published as
		// s.client or s.closed) or for this caller's ctx to give up first.
		select {
		case <-wait:
			// The shared dial failed or the source closed; loop back and
			// retry as this round's dialer instead of recursing, so the
			// stack stays flat no matter how many rounds it takes.
			continue
		case <-ctx.Done():
			return nil, fmt.Errorf("%w: %w", ctx.Err(), errWaitingForDial)
		}
	}
}

func (s *Source) cachedClient() (client upstream.Transport, err error, ok bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.closed {
		return nil, ErrClosed, true
	}
	if s.client != nil {
		return s.client, nil, true
	}
	return nil, nil, false
}

// dial establishes the shared client without holding mu across network I/O.
// The caller becomes the single dialer (it set dialing before calling).
func (s *Source) dial(ctx context.Context) (upstream.Transport, error) {
	// Cancel this attempt if the caller gives up or the source is closed.
	dialCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(s.life, cancel)
	defer stop()

	transport, err := s.dialer.DialContext(dialCtx, s.url)
	if transport != nil && s.connectionReadLimit > 0 && s.supportsBoundedReads {
		if capabilityErr := s.checkConnectionTransport(transport); capabilityErr != nil {
			err = capabilityErr
		}
	}

	s.mu.Lock()
	if s.closed {
		s.retireConnectionLocked(transport)
		s.mu.Unlock()
		if transport != nil {
			transport.Close()
		}
		return nil, ErrClosed
	}
	if err != nil {
		s.retireConnectionLocked(transport)
		s.mu.Unlock()
		if transport != nil {
			transport.Close()
		}
		return nil, err
	}
	if transport == nil {
		s.mu.Unlock()
		return nil, errors.New("pool: dial returned nil transport")
	}
	s.client = transport
	s.mu.Unlock()
	return transport, nil
}

func (s *Source) discardClient(client upstream.Transport) {
	s.mu.Lock()
	if s.client != client || s.closed {
		s.mu.Unlock()
		return
	}
	s.client = nil
	s.retireConnectionLocked(client)
	s.mu.Unlock()
	client.Close()
}

func (s *Source) close() {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.closed = true
	s.cancelLife() // aborts any in-flight dial via dial's AfterFunc
	client := s.client
	s.client = nil
	s.retireConnectionLocked(client)
	dialDone, release := s.dialing, s.connectionOwner
	s.mu.Unlock()

	if client != nil {
		client.Close()
	}
	if release != nil {
		// At most one closer owns this finite source task. Close retains its
		// existing return boundary while the connection owner waits for a late
		// dial and the sole current/retiring reader to actually finish.
		go s.releaseConnectionOwner(dialDone, release)
	}
}

func (s *Source) isClosed() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.closed
}

// recordSuccessfulCall updates health on a completed RPC.
func (s *Source) recordSuccessfulCall(rtt time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return
	}
	s.stats.observeSuccess(rtt)
}

// recordFailedCall updates health on a failed/errored RPC.
func (s *Source) recordFailedCall(err error) {
	rateLimited, serverError := isRateLimitError(err), isProtocolServerError(err)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return
	}
	s.stats.observeClassifiedFailure(err, rateLimited, serverError)
}

// acquireRequest reserves this source's adaptive scheduling budget. Waiting
// is bounded by ctx; a caller that times out has not contacted the upstream.
func (s *Source) acquireRequest(ctx context.Context) (func(), error) {
	if s.isClosed() {
		return nil, ErrClosed
	}
	release, err := s.stats.acquireRequest(ctx)
	if err != nil {
		return nil, err
	}
	if s.isClosed() {
		release()
		return nil, ErrClosed
	}
	return release, nil
}

// hasClient reports whether an established connection exists, without
// dialing. Tip probes use it to keep first contact caller-driven.
func (s *Source) hasClient() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return !s.closed && s.client != nil
}

// isIdentityInvalid reports whether the source failed its chain-ID check.
func (s *Source) isIdentityInvalid() bool {
	s.identityMu.Lock()
	defer s.identityMu.Unlock()
	return s.identityInvalid
}

// recordTip stores one block-height sample from the tip sampler.
func (s *Source) recordTip(height uint64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return
	}
	s.stats.observeTip(height)
}

// tipHeight returns the last sampled block height; ok is false when this
// source has never been sampled.
func (s *Source) tipHeight() (uint64, bool) {
	return s.stats.sampledTip()
}

// freshTip returns the last sampled height only while the observation is
// younger than maxAge. A sample outside the window (or never observed) is
// unknown: it is not evidence that the source is fresh or stale. A
// non-positive maxAge disables expiry for direct low-level callers.
func (s *Source) freshTip(now time.Time, maxAge time.Duration) (uint64, time.Time, bool) {
	s.stats.mu.Lock()
	defer s.stats.mu.Unlock()
	if s.stats.tipObservedAt.IsZero() {
		return 0, time.Time{}, false
	}
	if maxAge > 0 && now.Sub(s.stats.tipObservedAt) > maxAge {
		return 0, s.stats.tipObservedAt, false
	}
	return s.stats.tipHeight, s.stats.tipObservedAt, true
}

// Name returns the configured display name.
// Immutable after construction; no lock required.
func (s *Source) Name() string { return s.name }

// URL returns the dial URL.
// Immutable after construction; no lock required.
func (s *Source) URL() string { return s.url }

// ID returns the deduplication key.
// Immutable after construction; no lock required.
func (s *Source) ID() string { return s.id }

// Ref returns this source's immutable identity, or the zero reference for nil.
func (s *Source) Ref() rpc.SourceRef {
	if s == nil {
		return rpc.SourceRef{}
	}
	return rpc.SourceRef{Name: s.name, URL: s.url, ID: s.id}
}

// Subscribe opens an optional streaming capability on this source. Unary
// transports remain unchanged; adapters without a subscription capability
// return a local error before any notification state is created.
func (s *Source) Subscribe(ctx context.Context, kind string, args ...any) (upstream.Subscription, error) {
	client, err := s.clientForCall(ctx)
	if err != nil {
		return nil, err
	}
	subscriber, ok := client.(upstream.Subscriber)
	if !ok {
		return nil, fmt.Errorf("pool: source %q does not support subscriptions", s.name)
	}
	if err := s.verifyChainID(ctx, client, 0); err != nil {
		s.noteFailedExchange(client, ctx, err)
		return nil, err
	}
	sub, err := subscriber.SubscribeCapability(ctx, kind, args...)
	if err != nil {
		// The reconnect loop relies on this path mirroring the unary
		// transport hygiene: a dead transport must be dropped so the next
		// attempt redials, and the failure must count toward health (unless
		// the caller itself went away), or a closed socket stalls the
		// subscription silently.
		s.noteFailedExchange(client, ctx, err)
		return nil, err
	}
	return sub, nil
}

func (s *Source) SubscribeBounded(ctx context.Context, policy upstream.NotificationPolicy, kind string, args ...any) (upstream.Subscription, error) {
	client, err := s.clientForCall(ctx)
	if err != nil {
		return nil, err
	}
	subscriber, ok := client.(upstream.BoundedSubscriber)
	if !ok {
		return nil, fmt.Errorf("pool: source %q does not support bounded subscriptions", s.name)
	}
	if err := s.verifyChainID(ctx, client, 0); err != nil {
		s.noteFailedExchange(client, ctx, err)
		return nil, err
	}
	stream, err := subscriber.SubscribeBounded(ctx, policy, kind, args...)
	if err != nil {
		s.noteFailedExchange(client, ctx, err)
	}
	return stream, err
}

// CallContext performs one unary request on this source's managed transport.
// It is the narrow same-source Pull seam for subscription compensation; it
// does not alter pool membership or quorum state.
func (s *Source) CallContext(ctx context.Context, method string, args ...any) (json.RawMessage, error) {
	response := s.Call(ctx, method, args...)
	if err := response.Err(); err != nil {
		return nil, err
	}
	return response.Answer.Result, nil
}

// Call retains the managed transport's exchange and answer facts for one
// same-source request. Scheduling, connection hygiene and health have the same
// owner as CallContext; the latter only projects this result for raw callers.
func (s *Source) Call(ctx context.Context, method string, args ...any) rpc.Response {
	release, err := s.acquireRequest(ctx)
	if err != nil {
		return rpc.Response{Exchange: rpc.Exchange{Cause: err}}
	}
	defer release()
	client, err := s.clientForCall(ctx)
	if err != nil {
		if shouldRecordFailure(ctx, err) {
			s.recordFailedCall(err)
		}
		return rpc.Response{Exchange: rpc.Exchange{Cause: err}}
	}
	if err := s.verifyChainID(ctx, client, 0); err != nil {
		s.noteFailedExchange(client, ctx, err)
		return rpc.Response{Exchange: rpc.Exchange{Cause: err}}
	}
	started := time.Now()
	response := client.Call(ctx, method, args...)
	err = response.Err()
	if shouldDiscardClient(err) {
		s.discardClient(client)
	}
	accountAttempt(s, err, time.Since(started), Disposition(response, ctx.Err(), ctx.Err()).HealthDelta)
	return response
}

// noteFailedExchange applies the shared transport hygiene after one failed
// exchange on a source holding a client: a finished connection is dropped so
// the next attempt redials, and the failure counts toward health unless the
// caller itself went away. Both the unary and the subscription paths run it.
func (s *Source) noteFailedExchange(client upstream.Transport, ctx context.Context, err error) {
	if shouldDiscardClient(err) {
		s.discardClient(client)
	}
	if shouldRecordFailure(ctx, err) {
		s.recordFailedCall(err)
	}
}

// Health returns a consistent, read-only snapshot of source observations.
func (s *Source) Health() observe.HealthSnapshot {
	return s.stats.snapshot()
}

// eligible reports whether a source should receive a normal request. A source
// with no observations is eligible for its first lazy dial. After repeated
// failures it is temporarily held out; the cooldown expiry admits a probe.
func (s *Source) eligible(now time.Time) bool {
	if s.isClosed() {
		return false
	}
	s.identityMu.Lock()
	invalid := s.identityInvalid
	s.identityMu.Unlock()
	if invalid {
		return false
	}
	return s.requestable(now)
}

// requestable reports whether the cooldown circuit admits a request to this
// source, independent of closure and identity gates: the voting-basis
// collection consults it alone, so paused members stay in the basis while
// skipping the request (decision 0062).
func (s *Source) requestable(now time.Time) bool {
	consecutive, lastFailure := s.stats.circuitState()
	if consecutive < eligibleFailureThreshold {
		return true
	}
	return lastFailure.IsZero() || now.Sub(lastFailure) >= eligibleFailureCooldown
}

var ErrChainIDMismatch = errors.New("pool: upstream chain ID mismatch")

func (s *Source) verifyChainID(ctx context.Context, client upstream.Transport, responseLimit int64) error {
	if s.expectedChainID == 0 {
		return nil
	}
	s.identityMu.Lock()
	if s.identityInvalid {
		s.identityMu.Unlock()
		return ErrChainIDMismatch
	}
	if s.identityChecked {
		s.identityMu.Unlock()
		return nil
	}
	if s.identityChecking != nil {
		wait := s.identityChecking
		s.identityMu.Unlock()
		select {
		case <-wait:
			return s.verifyChainID(ctx, client, responseLimit)
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	checking := make(chan struct{})
	s.identityChecking = checking
	s.identityMu.Unlock()

	// The winning caller owns this synchronous probe and its response cap.
	// Waiters keep their own contexts and may become the next winner after
	// an error; only the successful identity fact is shared across calls.
	var chainID *big.Int
	var err error
	if responseLimit > 0 {
		bounded, ok := client.(upstream.BoundedIdentityProber)
		if !ok {
			err = upstream.ErrBoundedReadUnsupported
		} else {
			chainID, err = bounded.ChainIDBounded(ctx, responseLimit)
		}
	} else {
		chainID, err = client.ChainID(ctx)
	}
	s.identityMu.Lock()
	s.identityChecking = nil
	defer close(checking)
	defer s.identityMu.Unlock()
	if err != nil {
		return err
	}
	if chainID == nil || chainID.Cmp(new(big.Int).SetUint64(s.expectedChainID)) != 0 {
		s.identityInvalid = true
		return fmt.Errorf("%w: expected %d", ErrChainIDMismatch, s.expectedChainID)
	}
	s.identityChecked = true
	return nil
}
