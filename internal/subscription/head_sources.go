package subscription

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"
	"unsafe"

	"github.com/codermaybe/ethguard/ethapi"
	"github.com/codermaybe/ethguard/internal/client/values"
	"github.com/codermaybe/ethguard/internal/sources/transport"
)

// Each source worker owns one subscription attempt and its cleanup. Epoch
// admission, notifications and decoding share the Head owner and local budget.

func (s *HeadSubscription) runSource(source Source) {
	exhausted := false
	exhaust := func() {
		if exhausted {
			return
		}
		exhausted = true
		s.mu.Lock()
		defer s.mu.Unlock()
		s.sourceProducers--
		if s.sourceProducers == 0 && !s.stopping {
			s.finishLocked(fmt.Errorf("ethguard: all head source attempts ended"))
		}
	}
	defer exhaust()
	for {
		epoch, admitted := s.admitSourceEpoch(source.ID())
		if !admitted {
			return
		}
		inner, err := s.subscribeSource(source)
		setupFailed := err != nil
		if err == nil {
			err = s.life.Err()
			if err == nil {
				err = s.readSource(epoch, inner)
			}
		}
		s.disconnectNow(epoch, err, setupFailed)
		s.mu.Lock()
		retry := !s.stopping && s.policy.RetryDelay > 0
		s.mu.Unlock()
		// Exhaustion closes production before potentially slow network cleanup.
		// This source goroutine alone owns the inner and calls Unsubscribe once.
		if !retry {
			exhaust()
		}
		if inner != nil {
			inner.Unsubscribe()
		}
		if !retry || !waitSubscriptionRetry(s.life.Done(), s.life, s.policy.RetryDelay) {
			return
		}
	}
}

func (s *HeadSubscription) subscribeSource(source Source) (transport.Subscription, error) {
	policy := transport.NotificationPolicy{Messages: s.policy.WireMessages, Bytes: s.policy.WireBytes, MaxMessageBytes: s.policy.MaxMessageBytes, Reserve: s.budget.Reserve}
	if s.control == nil {
		return source.SubscribeBounded(s.life, policy, "newHeads")
	}
	ctx := s.life
	cancel := func() {}
	if s.policy.RequestTimeout > 0 {
		ctx, cancel = context.WithTimeout(ctx, s.policy.RequestTimeout)
	}
	defer cancel()
	round, err := awaitRound(s.control, s.life, s.life, ctx)
	if err != nil {
		return nil, err
	}
	defer round.Release()
	return round.Subscribe(ctx, source, policy, "newHeads")
}

// admitSourceEpoch serializes stopping, attempt opening and tracker binding.
// Once admitted, in-flight SubscribeBounded may finish after cancellation;
// runSource still owns that returned inner and joins its cleanup.
func (s *HeadSubscription) admitSourceEpoch(sourceID string) (SourceEpoch, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopping {
		return SourceEpoch{}, false
	}
	if s.life.Err() != nil {
		s.finishLocked(nil)
		return SourceEpoch{}, false
	}
	epoch, err := s.epochs.Open(sourceID)
	if err == nil {
		err = s.tracker.Bind(epoch, time.Now())
	}
	if err != nil {
		s.epochs.Retire(epoch)
		s.finishLocked(err)
		return SourceEpoch{}, false
	}
	s.driveLocked(time.Now())
	if s.stopping {
		s.epochs.Retire(epoch)
		return SourceEpoch{}, false
	}
	return epoch, true
}

func (s *HeadSubscription) disconnectNow(epoch SourceEpoch, cause error, setup bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	// Retire content suppliers before cleanup can block. The gate's generation
	// check prevents a late disconnect from invalidating a replacement epoch.
	s.epochs.Retire(epoch)
	if s.stopping {
		return
	}
	if lifecycleAdmission(cause) || (s.life.Err() != nil && !committedResource(cause)) {
		s.finishLocked(nil)
		return
	}
	if memoryFailure(cause) {
		s.finishLocked(cause)
		return
	}
	reason := ReasonDisconnected
	switch {
	case errors.Is(cause, transport.ErrBodyTooLarge):
		reason = ReasonMessageTooLarge
	case errors.Is(cause, transport.ErrNotificationBackpressure):
		reason = ReasonNotificationLimit
	case setup:
		reason = ReasonSourceSetupFailure
	}
	if err := s.tracker.Disconnect(epoch, time.Now(), reason); err != nil {
		s.finishLocked(err)
		return
	}
	s.driveLocked(time.Now())
}

func (s *HeadSubscription) readSource(epoch SourceEpoch, inner transport.Subscription) error {
	events, errs := inner.Events(), inner.Err()
	var sequence uint64
	var terminal error
	for events != nil || errs != nil {
		select {
		case <-s.life.Done():
			return s.life.Err()
		case err, ok := <-errs:
			if !ok {
				errs = nil
			} else if err != nil {
				terminal = err
				errs = nil
			}
		case event, ok := <-events:
			if !ok {
				events = nil
				continue
			}
			if (event.SourceID != "" && event.SourceID != epoch.SourceID) || (event.Generation != 0 && event.Generation != epoch.Generation) {
				if event.Release != nil {
					event.Release()
				}
				continue
			}
			sequence++
			node, lease, decodeErr := s.decodeNotification(event.Result)
			if event.Release != nil {
				event.Release()
				event.Release = nil
			}
			event.Raw = nil
			event.Result = nil
			s.mu.Lock()
			if s.stopping || lifecycleAdmission(decodeErr) || (s.life.Err() != nil && !committedResource(decodeErr)) {
				lease.Release()
				s.finishLocked(nil)
				s.mu.Unlock()
				return s.life.Err()
			}
			now := time.Now()
			var err error
			if decodeErr != nil {
				if memoryFailure(decodeErr) {
					err = decodeErr
				} else {
					reason := ReasonInvalidPush
					if errors.Is(decodeErr, transport.ErrBodyTooLarge) {
						reason = ReasonMessageTooLarge
					}
					err = s.tracker.Reject(epoch, sequence, now, reason)
				}
			} else {
				err = s.tracker.Observe(TipObservation{Epoch: epoch, ReadSequence: sequence, Node: node, Header: lease}, now)
				if errors.Is(err, ErrInvalidCandidate) {
					err = s.tracker.Reject(epoch, sequence, now)
				} else if err == nil {
					s.progress.report(Progress{Stage: "source", At: now})
				}
			}
			if err != nil && !errors.Is(err, ErrEpochStale) && !errors.Is(err, ErrReadSequence) {
				s.finishLocked(err)
			} else {
				s.driveLocked(now)
			}
			s.mu.Unlock()
		}
	}
	return terminal
}

func (s *HeadSubscription) decodeNotification(raw []byte) (AnchorNode, PayloadLease, error) {
	if s.work == nil {
		return s.decode(raw)
	}
	round, err := awaitRound(s.work, s.life, s.life, s.life)
	if err != nil {
		return AnchorNode{}, PayloadLease{}, err
	}
	defer round.Release()
	return s.decodeWithRound(s.life, raw, round)
}

func (s *HeadSubscription) decode(raw []byte) (AnchorNode, PayloadLease, error) {
	return s.decodeWithRound(s.life, raw, nil)
}

func (s *HeadSubscription) decodeWithRound(ctx context.Context, raw []byte, round Round) (AnchorNode, PayloadLease, error) {
	activity := s.observation.activity()
	defer releaseObservation(activity)
	if uint64(len(raw)) > s.policy.MaxMessageBytes {
		return AnchorNode{}, PayloadLease{}, transport.ErrBodyTooLarge
	}
	working, err := RoundWorkingBytes(uint64(len(raw)))
	if err != nil {
		return AnchorNode{}, PayloadLease{}, ErrMemoryBudget
	}
	// JSON token/maps, string decoding, canonical projections and hash bridge
	// use more space than wire bytes. Charge a conservative structural allowance
	// before parsing; this is allocation accounting, not a Go heap/RSS limit.
	var release func()
	var reserveErr error
	if round == nil {
		release, reserveErr = s.budget.Reserve(working)
	} else {
		release, reserveErr = round.AcquireProcessing(ctx)
	}
	if reserveErr != nil {
		return AnchorNode{}, PayloadLease{}, reserveErr
	}
	defer release()
	h, err := values.DecodeHeader(raw)
	if err != nil {
		return AnchorNode{}, PayloadLease{}, err
	}
	node, err := headerNode(h)
	if err != nil {
		return node, PayloadLease{}, err
	}
	p, err := s.arena.Store(h, uint64(len(raw))*2+uint64(unsafe.Sizeof(*h)))
	return node, p, err
}

func headerNode(h *ethapi.Header) (AnchorNode, error) {
	n, err := values.QuantityHeight(h.Number)
	if err != nil {
		return AnchorNode{}, err
	}
	hash, err := decodeHeaderHash(string(h.Hash))
	if err != nil {
		return AnchorNode{}, err
	}
	parent, err := decodeHeaderHash(string(h.ParentHash))
	return AnchorNode{Number: n, Hash: hash, ParentHash: parent}, err
}

func decodeHeaderHash(value string) ([32]byte, error) {
	var h [32]byte
	b, err := hex.DecodeString(strings.TrimPrefix(value, "0x"))
	if err != nil || len(b) != 32 {
		return h, fmt.Errorf("invalid header hash")
	}
	copy(h[:], b)
	return h, nil
}
