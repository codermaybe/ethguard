package pool

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/codermaybe/ethguard/rpc"
)

// MemberResponseStream owns one fixed-basis fan-out. Each member produces exactly one
// emission. Results are buffered by membership, so cancellation can always join
// outstanding calls without requiring a consumer to drain first.
type MemberResponseStream struct {
	results chan Emission
	cancel  context.CancelFunc
	done    chan struct{}
	err     error
	cause   error
	once    sync.Once
}

func (s *MemberResponseStream) Results() <-chan Emission { return s.results }

// Err reports the context class observed when the fan-out finished. Cause
// carries the reason separately; custom causes must not replace this class.
func (s *MemberResponseStream) Err() error {
	<-s.done
	return s.err
}

// Cause reports the fan-out context's terminal cause, frozen before Results
// closes. It waits for all requests to finish; closing an already completed
// stream cannot invent a cancellation.
func (s *MemberResponseStream) Cause() error {
	<-s.done
	return s.cause
}

// Close cancels and joins requests. It does not discard their buffered final
// facts: the owner may drain Results afterwards for complete evidence.
func (s *MemberResponseStream) Close() {
	s.once.Do(func() { s.cancel(); <-s.done })
}

// StreamMemberResponses exposes completed results as they arrive. It performs no
// adjudication and never changes the provided voting basis. It is intended for
// bounded read execution, never transaction replay or broadcast retries.
func (p *Pool) StreamMemberResponses(ctx context.Context, method string, params []any, opts CollectOptions) (*MemberResponseStream, error) {
	if p.isClosed() {
		return nil, ErrClosed
	}
	if err := p.preflightRead(ctx, opts); err != nil {
		return nil, err
	}
	members := append([]*Source(nil), opts.Sources...)
	if opts.Sources == nil {
		if opts.SourceIDs != nil {
			return nil, fmt.Errorf("pool: StreamMemberResponses requires a frozen voting basis")
		}
		members = p.VotingMembers()
	}
	if len(members) == 0 {
		return nil, ErrNoEligibleSource
	}
	callCtx, cancel := boundedFanout(ctx, opts.Timeout)
	s := &MemberResponseStream{results: make(chan Emission, len(members)), cancel: cancel, done: make(chan struct{})}
	sem := symmetricSemaphore(opts.MaxConcurrent, len(members))
	var wg sync.WaitGroup
	for _, src := range members {
		wg.Add(1)
		go func(src *Source) {
			defer wg.Done()
			release, err := awaitReadGate(callCtx, src)
			if err != nil {
				e := Emission{Src: src}
				e.Response.Exchange.Cause = err
				s.results <- e
				return
			}
			defer release()
			if opts.Read != nil {
				// This invocation owns the source's half-open lease. CallSourceWithLimits
				// applies request pacing and bounded retries without re-entering
				// this health gate. Cap composite fan-out just like direct reads.
				if err := acquireFanoutSlot(callCtx, sem); err != nil {
					s.results <- Emission{Src: src, Response: rpc.Response{Exchange: rpc.Exchange{Cause: err}}}
					return
				}
				defer func() { <-sem }()
				started := time.Now()
				e := opts.Read(callCtx, src)
				e.Src, e.Attempted, e.RTT = src, true, time.Since(started)
				accountEmission(callCtx, ctx, &e, opts.DeferHealth)
				s.results <- e
				return
			}
			// Internally canceled minority work is not an upstream failure.
			s.results <- requestReadEmission(callCtx, ctx, sem, src, method, params, opts.DeferHealth, opts.ResponseLimit, opts.IdentityResponseLimit)
		}(src)
	}
	go func() {
		wg.Wait()
		s.err = callCtx.Err()
		if s.err != nil {
			s.cause = context.Cause(callCtx)
		}
		close(s.results)
		close(s.done)
	}()
	return s, nil
}

// requestReadEmission is bounded recovery for an idempotent read. Initial
// communication failures and server/rate-limit failures get two retries under
// the original total context. Protocol answers and malformed payloads are not
// retried here; writes never use MemberResponseStream.
func requestReadEmission(ctx, parent context.Context, sem chan struct{}, src *Source, method string, params []any, deferHealth bool, responseLimit, identityResponseLimit int64) Emission {
	var last Emission
	for attempt := 0; ; attempt++ {
		one, cancel := context.WithTimeout(ctx, 2*time.Second)
		e := requestEmission(one, parent, sem, src, method, params, deferHealth, responseLimit, identityResponseLimit)
		cancel()
		if attempt == 2 || !retryableReadResponse(ctx, e.Response) {
			if !e.Attempted && last.Attempted {
				return stoppedReadRetry(ctx, last, e.Response.Exchange.Cause)
			}
			return e
		}
		if e.Attempted {
			e.FinalizeHealth(e.Response.Err())
			last = e
		}
		timer := time.NewTimer(time.Duration(50*(1<<attempt)) * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			if last.Attempted {
				return stoppedReadRetry(ctx, last, ctx.Err())
			}
			return e
		case <-timer.C:
		}
	}
}

// A local stop is not another observation. Keep the last actual attempt and
// its settled health handle, but never admit its answer as a recovered vote.
func stoppedReadRetry(ctx context.Context, last Emission, stop error) Emission {
	if IsCallerCutoff(ctx, stop) {
		stop = ContextError(ctx)
	}
	last.Response.Exchange.Cause = errors.Join(stop, last.Response.Err())
	return last
}

func retryableReadResponse(ctx context.Context, response rpc.Response) bool {
	return Disposition(response, ctx.Err(), ctx.Err()).Retryable
}

// awaitReadGate lets a cooling source recover during the caller's budget.
// A single shared half-open attempt is allowed at most once per second; all
// waiters keep their source slot and honor cancellation.
func awaitReadGate(ctx context.Context, src *Source) (func(), error) {
	for {
		if src.isIdentityInvalid() {
			return nil, ErrChainIDMismatch
		}
		if src.requestable(time.Now()) {
			return func() {}, nil
		}
		_, failure := src.stats.circuitState()
		src.mu.Lock()
		if src.closed {
			src.mu.Unlock()
			return nil, ErrClosed
		}
		ready := failure.Add(time.Second)
		if next := src.lastReadRecovery.Add(time.Second); next.After(ready) {
			ready = next
		}
		waiting := src.readRecovery
		if waiting == nil && !time.Now().Before(ready) {
			src.readRecovery = make(chan struct{})
			src.lastReadRecovery = time.Now()
			src.mu.Unlock()
			return func() {
				src.mu.Lock()
				close(src.readRecovery)
				src.readRecovery = nil
				src.mu.Unlock()
			}, nil
		}
		src.mu.Unlock()
		delay := time.Until(ready)
		if delay <= 0 || delay > 100*time.Millisecond {
			delay = 100 * time.Millisecond
		}
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, ContextError(ctx)
		case <-src.life.Done():
			timer.Stop()
			return nil, ErrClosed
		case <-waiting:
			timer.Stop()
		case <-timer.C:
		}
	}
}
