package subscription

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"time"
	"unsafe"
)

// Recovery requests keep immutable targets while source epochs and path
// evidence change. The Head lock owns scheduling; fetchOne performs I/O outside it.

// ObjectRequest is independent of a particular evaluation. Its immutable
// target remains useful when witnesses or the preparation target change.
type ObjectRequest struct {
	ID     uint64
	Hash   [32]byte
	Number uint64
}

type ObjectResult struct {
	Request ObjectRequest
	Epoch   SourceEpoch
	Node    AnchorNode
	Header  PayloadLease
	Err     error
	Reason  AuditReason
}

type headFetchTarget struct {
	source Source
	epoch  SourceEpoch
}

type headFetch struct {
	request      ObjectRequest
	targets      []headFetchTarget
	next, active int
	ctx          context.Context
	cancel       context.CancelFunc
	done         bool
	release      func()
}

func (s *HeadSubscription) driveLocked(now time.Time) {
	if s.stopping {
		return
	}
	for {
		p, r, err := s.tracker.Prepare(now)
		if err != nil {
			s.finishLocked(err)
			return
		}
		if p == nil {
			if r != nil {
				s.startFetchLocked(*r, now)
			}
			break
		}
		target := *p.Event.Evaluation.Target
		support := len(p.Event.Evaluation.Witnesses)
		spread, count := s.tracker.ArrivalSample(target)
		if err = s.tracker.Publish(s.queue, p); err != nil {
			s.finishLocked(err)
			return
		}
		state := s.tracker.State()
		basis := s.tracker.Basis()
		s.progress.report(Progress{Stage: "path", At: now, Block: state.Tip, Version: state.PathVersion, Support: support, Required: basis.Quorum, Basis: len(basis.Members)})
		s.gateDeadline = time.Time{}
		if s.policy.Gate.Estimate != nil && count >= 2 {
			s.sample = &HeadCommittedSample{Node: target, ArrivalSpread: spread, Sources: count}
			select {
			case s.sampleWake <- struct{}{}:
			default:
			}
		}
	}
	if s.gateDuration > 0 && s.tracker.PendingAudit() > 0 && s.gateDeadline.IsZero() {
		s.gateDeadline = now.Add(s.gateDuration)
	}
	s.pumpFetchLocked(now)
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

func (s *HeadSubscription) startFetchLocked(r ObjectRequest, now time.Time) {
	bytes := uint64(len(s.sources))*uint64(unsafe.Sizeof(headFetchTarget{})) + uint64(unsafe.Sizeof(headFetch{})) + 256
	release, err := s.budget.Reserve(bytes)
	if err != nil {
		s.finishLocked(err)
		return
	}
	ctx, cancel := context.WithCancel(s.life)
	f := &headFetch{request: r, ctx: ctx, cancel: cancel, release: release}
	for _, source := range s.sources {
		session, err := s.epochs.Current(source.ID())
		if err == nil {
			f.targets = append(f.targets, headFetchTarget{source, session})
		}
	}
	s.fetches = append(s.fetches, f)
}

func (s *HeadSubscription) pumpFetchLocked(now time.Time) {
	if s.stopping {
		return
	}
	for _, f := range s.fetches {
		if !f.done && !s.tracker.RequestPending(f.request) {
			f.done = true
			f.cancel()
		}
		if f.done {
			continue
		}
		for f.next < len(f.targets) && s.activeRequests < s.policy.MaxConcurrentRequests {
			target := f.targets[f.next]
			f.next++
			f.active++
			s.activeRequests++
			s.launchLocked(func() { s.fetchOne(f, target) })
		}
		if f.active == 0 && f.next == len(f.targets) {
			if err := s.tracker.ExhaustRequest(f.request, now, s.policy.RetryDelay); err != nil {
				s.finishLocked(err)
				return
			}
			f.done = true
			f.cancel()
		}
	}
	// Completed/abandoned groups never retain their sources or cancellation closures.
	out := s.fetches[:0]
	for _, f := range s.fetches {
		if f.done && f.active == 0 {
			f.release()
			f.targets = nil
		} else {
			out = append(out, f)
		}
	}
	clear(s.fetches[len(out):])
	if len(out) == 0 {
		s.fetches = nil
	} else if cap(out)/4 > len(out) {
		s.fetches = append([]*headFetch(nil), out...)
	} else {
		s.fetches = out
	}
}

func (s *HeadSubscription) fetchOne(f *headFetch, target headFetchTarget) {
	ctx := f.ctx
	cancel := func() {}
	if s.policy.RequestTimeout > 0 {
		ctx, cancel = context.WithTimeout(ctx, s.policy.RequestTimeout)
	}
	defer cancel()
	result := ObjectResult{Request: f.request, Epoch: target.epoch, Reason: ReasonRequestFailure}
	fetchRelease, localErr := s.hooks.acquireFetch(ctx)
	if localErr == nil {
		response := target.source.Call(ctx, "eth_getBlockByHash", "0x"+hex.EncodeToString(f.request.Hash[:]), false)
		result.Err = response.Err()
		if result.Err != nil {
			// A failed reply is ready for the Head owner now. Decide it before
			// fetch cleanup can cancel the request or retire its epoch. The
			// release runs outside the lock and remains joined by Close.
			defer fetchRelease()
		} else {
			fetchRelease()
			raw := response.Answer.Result
			result.Reason = ReasonInvalidObject
			if bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
				result.Reason = ReasonNullObject
			}
			result.Node, result.Header, localErr = s.decodeWithContext(ctx, raw)
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.activeRequests--
	f.active--
	if s.stopping || f.done {
		result.Header.Release()
		s.pumpFetchLocked(time.Now())
		return
	}
	// Only a local admission refusal is independent of supplier validity.
	// Even a fatal reply must belong to this live request at receipt.
	if !memoryFailure(localErr) {
		if s.life.Err() != nil {
			result.Header.Release()
			s.finishLocked(nil)
			return
		}
		if stale := s.epochs.Accept(target.epoch); stale != nil {
			localErr = stale
		} else if canceled := ctx.Err(); canceled != nil {
			localErr = canceled
		}
	}
	if localErr != nil {
		result.Header.Release()
		result.Header = PayloadLease{}
		result.Err = localErr
	}
	if fatalContentError(result.Err) {
		s.finishLocked(result.Err)
		return
	}
	if errors.Is(result.Err, context.DeadlineExceeded) {
		result.Reason = ReasonRequestTimeout
	}
	now := time.Now()
	acceptErr := s.tracker.AcceptObject(result, now)
	if acceptErr != nil && !errors.Is(acceptErr, ErrEpochStale) && !errors.Is(acceptErr, ErrStaleAttempt) {
		s.finishLocked(acceptErr)
		return
	}
	if !s.tracker.RequestPending(f.request) {
		f.done = true
		f.cancel()
	}
	s.driveLocked(now)
}
