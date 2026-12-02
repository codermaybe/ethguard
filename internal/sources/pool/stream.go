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
	now := time.Now()
	freshness := tipReference{}
	if opts.TipFreshness.gatesLatestTip() {
		freshness = p.tipReference(members, now)
	}
	var wg sync.WaitGroup
	for _, src := range members {
		wg.Add(1)
		go func(src *Source) {
			defer wg.Done()
			release, err := awaitReadGate(callCtx, src, freshness)
			if err != nil {
				e := Emission{Src: src}
				e.Response.Exchange.Cause = err
				s.results <- e
				return
			}
			defer release()
			if opts.Read != nil {
				// This invocation owns the source's half-open lease. CallSource
				// applies request pacing and bounded retries without re-entering
				// this health gate. Cap composite fan-out just like direct reads.
				if sem != nil {
					select {
					case sem <- struct{}{}:
						defer func() { <-sem }()
					case <-callCtx.Done():
						s.results <- Emission{Src: src, Response: rpc.Response{Exchange: rpc.Exchange{Cause: callCtx.Err()}}}
						return
					}
				}
				started := time.Now()
				raw, err := opts.Read(callCtx, src)
				e := Emission{Src: src, Attempted: true, RTT: time.Since(started)}
				if err == nil {
					e.Response = rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeCompleted}, Answer: rpc.Answer{Kind: rpc.AnswerResult, Result: raw}}
				} else {
					e.Response.Exchange = rpc.Exchange{Progress: rpc.ExchangeStarted, Cause: err}
				}
				accountEmission(callCtx, ctx, &e, opts.DeferHealth)
				s.results <- e
				return
			}
			// Internally canceled minority work is not an upstream failure.
			s.results <- requestReadEmission(callCtx, ctx, sem, src, method, params, opts.DeferHealth)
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
func requestReadEmission(ctx, parent context.Context, sem chan struct{}, src *Source, method string, params []any, deferHealth bool) Emission {
	var e Emission
	for attempt := 0; attempt < 3; attempt++ {
		one, cancel := context.WithTimeout(ctx, 2*time.Second)
		e = requestEmission(one, parent, sem, src, method, params, deferHealth)
		cancel()
		err := e.Response.Err()
		retry := retryableReadResponse(ctx, e.Response)
		if !retry || attempt == 2 {
			return e
		}
		e.FinalizeHealth(err)
		timer := time.NewTimer(time.Duration(50*(1<<attempt)) * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			return e
		case <-timer.C:
		}
	}
	return e
}

func retryableReadResponse(ctx context.Context, response rpc.Response) bool {
	err := response.Err()
	return ctx.Err() == nil && !errors.Is(err, ErrClosed) && !errors.Is(err, ErrChainIDMismatch) && !errors.Is(err, ErrSourceGated) && (response.Answer.Kind == rpc.AnswerUnassessed || response.Exchange.HTTPStatus == 429 || response.Exchange.HTTPStatus >= 500)
}

// awaitReadGate lets a cooling source recover during the caller's budget.
// A single shared half-open attempt is allowed at most once per second; all
// waiters keep their source slot and honor cancellation. Identity failures and
// explicitly scoped freshness gates remain authoritative.
func awaitReadGate(ctx context.Context, src *Source, freshness tipReference) (func(), error) {
	for {
		gate := votingGate(src, freshness, time.Now())
		if gate == nil {
			return func() {}, nil
		}
		var paused *SourceGateError
		if !errors.As(gate, &paused) || paused.Reason != GateReasonCooldown {
			return nil, gate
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
			return nil, ctx.Err()
		case <-src.life.Done():
			timer.Stop()
			return nil, ErrClosed
		case <-waiting:
			timer.Stop()
		case <-timer.C:
		}
	}
}
