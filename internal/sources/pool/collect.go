package pool

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	upstream "github.com/codermaybe/ethguard/internal/sources/transport"
	"github.com/codermaybe/ethguard/rpc"
)

// Emission is the result of a single upstream fan-out request.
// It carries the raw, unjudged response (or error) from one source; semantic
// comparison is owned by the aggregator, not the pool.
type Emission struct {
	// Response retains communication, protocol and method facts without flattening.
	Response rpc.Response
	// Summary replaces Response when a composite operation failed without a
	// complete result. It preserves real dependency facts, never a chunk body.
	Summary *ResponseSummary
	// Src is the source that answered (or failed).
	Src *Source
	// RTT is the round-trip time of the attempted call; zero when the call
	// never started or failed before reaching the wire.
	RTT time.Duration
	// Attempted reports whether the call was actually issued to this source.
	// False means the fan-out expired while this source waited for a slot;
	// such an emission carries no observation and must not count as one.
	Attempted bool
	// Evidence is populated by an admission stage after collection. It stays
	// attached to this source and is never combined across sources.
	Evidence json.RawMessage

	health *emissionHealth
}

// ResponseSummary is the payload-free alternative to a complete Response.
// Producers must populate exactly one representation in an Emission.
type ResponseSummary struct {
	Exchange rpc.Exchange
	Answer   rpc.AnswerSummary
}

func (e Emission) responseFacts() (rpc.Exchange, rpc.AnswerSummary, error) {
	if e.Summary != nil {
		if e.Response.Exchange.Progress != rpc.ExchangeNotStarted || e.Response.Exchange.HTTPStatus != 0 || e.Response.Exchange.Cause != nil || e.Response.Answer.Kind != rpc.AnswerUnassessed || e.Response.Answer.Result != nil || e.Response.Answer.RPCError != nil || e.Response.Answer.Cause != nil || e.Response.Answer.Interpretation.State != rpc.InterpretationUnassessed || e.Response.Answer.Interpretation.Cause != nil {
			return rpc.Exchange{}, rpc.AnswerSummary{}, rpc.ErrInvalidResponseState
		}
		return e.Summary.Exchange, e.Summary.Answer, e.Summary.Answer.Validate(e.Summary.Exchange)
	}
	r := e.Response
	return r.Exchange, rpc.AnswerSummary{Kind: r.Answer.Kind, Cause: r.Answer.Cause, Interpretation: r.Answer.Interpretation}, r.Validate()
}

// FinalizeHealth completes deferred health accounting once, even across copies
// of an emission. Local method failure or cancellation may refine a completed
// result; original protocol/transport failures remain frozen. Unattempted and already-accounted
// emissions are no-ops. Callers using DeferHealth must call this on every exit.
func (e Emission) FinalizeHealth(responseErr error) {
	if e.health == nil {
		return
	}
	e.health.once.Do(func() {
		h := e.health
		answer := h.answer
		err := h.err
		// A method judgment can refine a successful result, never overwrite a
		// protocol-error or transport failure already frozen at completion.
		methodCanceled := isProcessingWaitCanceled(responseErr) &&
			h.exchange.Progress == rpc.ExchangeCompleted && h.exchange.Cause == nil && h.exchange.HTTPStatus < 400 &&
			answer.Kind == rpc.AnswerResult && answer.Interpretation.State == rpc.InterpretationUnassessed
		if responseErr != nil && err == nil {
			switch {
			case methodCanceled:
				answer.Interpretation = rpc.Interpretation{State: rpc.InterpretationUnassessed, Cause: responseErr}
				err = responseErr
			case errors.Is(responseErr, rpc.ErrMemoryBudget):
				answer.Interpretation = rpc.Interpretation{Cause: responseErr}
				err = responseErr
			case internalResponseCause(responseErr):
				answer.Interpretation = rpc.Interpretation{State: rpc.InterpretationInternalFailure, Cause: responseErr}
				err = responseErr
			case errors.Is(responseErr, rpc.ErrMalformedResponse):
				answer.Interpretation = rpc.Interpretation{State: rpc.InterpretationRejected, Cause: responseErr}
				err = responseErr
			}
		}
		disposition := DispositionFacts(h.exchange, answer, h.callerErr, h.taskErr)
		accountAttempt(h.src, err, h.rtt, disposition.HealthDelta)
	})
}

// CallerCutoff reports whether caller cancellation alone ended this deferred
// attempt. A source-local timeout or independent handoff fault is not a cutoff.
func (e Emission) CallerCutoff() bool {
	return e.health != nil && e.health.callerCutoff
}

type emissionHealth struct {
	once               sync.Once
	callerCutoff       bool
	src                *Source
	err                error
	rtt                time.Duration
	exchange           rpc.Exchange
	answer             rpc.AnswerSummary
	callerErr, taskErr error
}

// accountAttempt applies the already projected delta exactly once. Neutral
// exclusions update neither successes/failures nor RTT/cooldown state.
func accountAttempt(src *Source, err error, rtt time.Duration, delta int) {
	switch delta {
	case 1:
		src.recordSuccessfulCall(rtt)
	case -1:
		src.recordFailedCall(err)
	}
}

// accountEmission freezes facts without retaining response payloads. Later
// admission may refine a successful result, while caller cancellation cannot
// rewrite the completion-time transport accounting.
func accountEmission(callCtx, parent context.Context, e *Emission, deferred bool) {
	if !e.Attempted {
		return
	}
	exchange, answer, err := e.responseFacts()
	if err != nil {
		exchange, answer = rpc.Exchange{Cause: err}, rpc.AnswerSummary{}
	} else {
		err = exchange.Cause
		if err == nil {
			err = answer.Interpretation.Cause
		}
		if err == nil {
			err = answer.Cause
		}
	}
	callerErr, taskErr := parent.Err(), callCtx.Err()
	if deferred {
		e.health = &emissionHealth{src: e.Src, err: err, rtt: e.RTT, exchange: exchange,
			answer: answer, callerErr: callerErr, taskErr: taskErr,
			callerCutoff: callerErr != nil && errors.Is(taskErr, callerErr) && IsCallerCutoff(parent, err)}
		return
	}
	accountAttempt(e.Src, err, e.RTT, DispositionFacts(exchange, answer, callerErr, taskErr).HealthDelta)
}

// CollectOptions configures one fan-out. Zero value is a sensible default.
type CollectOptions struct {
	// ResponseLimit is a local per-call ceiling; zero uses the transport default.
	ResponseLimit int64
	// IdentityResponseLimit > 0 explicitly requests a complete bounded read:
	// ResponseLimit must also be positive, and every captured member must
	// declare both bounded business and identity capabilities before any dial.
	// This remains true when expectedChainID is zero and no probe is needed.
	// Zero preserves the legacy path, where only ResponseLimit may be set.
	IdentityResponseLimit int64
	// Read is a source-local, idempotent composite operation used by the
	// read pipeline. Each dependent request still uses CallSourceWithLimits scheduling.
	// The callback transfers either Response or Summary, never both. The pool
	// supplies source, timing, dispatch and health metadata itself.
	Read func(context.Context, *Source) Emission
	// Sources fixes the exact source objects captured by an outer invocation.
	// Closed members remain visible as failed emissions instead of being
	// replaced by a later membership configuration.
	Sources []*Source
	// SourceIDs fixes membership for a continuation of a previous collection.
	// Nil selects current eligible sources. Explicit IDs retain pool order and
	// bypass cooldowns. Identity and lifecycle checks still apply. Unknown or
	// duplicate IDs are rejected.
	SourceIDs []string
	// Timeout bounds the whole fan-out. Zero uses a conservative default.
	Timeout time.Duration
	// MaxConcurrent caps simultaneous in-flight per-source calls.
	// Zero uses the number of eligible sources (unbounded symmetric fan-out).
	MaxConcurrent int
	// DeferHealth leaves final accounting to the caller after response
	// validation. Every returned attempted emission must be finalized with
	// FinalizeHealth, including on cancellation and early returns. The default
	// accounts at transport completion; Broadcast always keeps that behavior.
	DeferHealth bool
}

// ErrSourceGated reports that a voting member's request was skipped by a
// scheduling gate (cooldown circuit or local pacing). The member still
// occupies the invocation's voting basis (decision 0062): this error marks a
// paused request, not a health observation — gated members receive no
// failure accounting.
var ErrSourceGated = errors.New("pool: source gated; request paused, voting basis retained")

// GateReason identifies the scheduling gate that paused a source.
type GateReason string

// GateReasonCooldown is an open availability circuit.
const GateReasonCooldown GateReason = "cooldown"

// SourceGateError is the structured form of a scheduling pause. It unwraps to
// ErrSourceGated and exposes the reason for diagnostics.
type SourceGateError struct {
	Reason GateReason
}

func (e *SourceGateError) Error() string {
	return fmt.Sprintf("%s: source cooldown circuit is open", ErrSourceGated)
}

func (e *SourceGateError) Unwrap() error { return ErrSourceGated }

// boundedFanout applies the collection-default timeout when the caller left
// the fan-out timeout unset. Every fan-out path shares this preamble.
func boundedFanout(ctx context.Context, timeout time.Duration) (context.Context, context.CancelFunc) {
	if timeout <= 0 {
		return OperationContext(ctx)
	}
	return context.WithTimeout(ctx, timeout)
}

// OperationContext preserves an existing total deadline. Independent internal
// entry points use the same conservative fallback only when no caller bound
// exists; nested stages therefore consume the original remaining budget.
func OperationContext(ctx context.Context) (context.Context, context.CancelFunc) {
	if _, bounded := ctx.Deadline(); bounded {
		return context.WithCancel(ctx)
	}
	return context.WithTimeout(ctx, 30*time.Second)
}

// ContextError snapshots cancellation where it is selected as the stopping
// reason, preserving both the standard class and the first cancellation cause.
// Callers must not use it to reclassify an already completed business result.
func ContextError(ctx context.Context) error {
	err := ctx.Err()
	if err == nil {
		return nil
	}
	if cause := context.Cause(ctx); !errors.Is(err, cause) {
		return errors.Join(err, cause)
	}
	return err
}

// IsCallerCutoff reports whether err contains only the caller's cancellation
// and its cause. The caller can supply an arbitrary cause, including one that
// wraps a structural error; an independent branch must remain observable.
func IsCallerCutoff(ctx context.Context, err error) bool {
	class := ctx.Err()
	if class == nil || err == nil {
		return false
	}
	cause := context.Cause(ctx)
	return (errors.Is(err, class) || errors.Is(err, cause)) && onlyContextTermination(err, cause)
}

func onlyContextTermination(err, callerCause error) bool {
	if err == nil {
		return false
	}
	// Match the caller's whole cause before descending into its own chain.
	if errors.Is(callerCause, err) && errors.Is(err, callerCause) {
		return true
	}
	switch wrapped := err.(type) { //nolint:errorlint // Direct Unwrap traversal preserves every joined cancellation branch.
	case interface{ Unwrap() []error }:
		causes := wrapped.Unwrap()
		for _, cause := range causes {
			if !onlyContextTermination(cause, callerCause) {
				return false
			}
		}
		return len(causes) != 0
	case interface{ Unwrap() error }:
		return onlyContextTermination(wrapped.Unwrap(), callerCause)
	default:
		return errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
	}
}

// gateDeadline distinguishes a scheduling pause from a caller deadline: an
// acquire timeout under a still-live caller is the source's local pacing
// gate, not the request's own deadline.
func gateDeadline(parent context.Context, err error) error {
	if err != nil && parent.Err() == nil && errors.Is(err, context.DeadlineExceeded) {
		return fmt.Errorf("%w: %w", ErrSourceGated, err)
	}
	return err
}

// symmetricSemaphore caps a symmetric fan-out: zero or an over-large cap
// means unbounded across the captured members.
func symmetricSemaphore(cap int, members int) chan struct{} {
	if cap <= 0 || cap > members {
		cap = members
	}
	return make(chan struct{}, cap)
}

// acquireFanoutSlot rechecks cancellation because select can take a free
// slot even when Done is already closed. Only a successful caller owns it.
func acquireFanoutSlot(ctx context.Context, sem chan struct{}) error {
	select {
	case sem <- struct{}{}:
		if err := ContextError(ctx); err != nil {
			<-sem
			return err
		}
		return nil
	case <-ctx.Done():
		return ContextError(ctx)
	}
}

// Collect fans a single request out to all eligible sources symmetrically and
// returns each source's raw response, unjudged.
//
// Concurrency model: eligible sources are scheduled independently under one
// shared context. A single source's failure does not affect the others. Sources
// whose calls actually start report health automatically; expiration while
// waiting for a local concurrency slot does not count against a source.
//
// Explicit Sources or SourceIDs bypass cooldown and pre-dispatch identity
// filtering. A known-invalid identity still fails fast inside its own call.
// StreamMemberResponses retains paused members in the voting basis.
//
// The returned slice has one Emission per eligible source, in pool order.
func (p *Pool) Collect(ctx context.Context, method string, params []any, opts CollectOptions) ([]Emission, error) {
	callCtx, cancel := boundedFanout(ctx, opts.Timeout)
	defer cancel()
	if p.isClosed() {
		return nil, ErrClosed
	}
	if err := p.preflightRead(callCtx, opts); err != nil {
		return nil, err
	}

	sources, err := p.sourcesForCollect(opts)
	if err != nil {
		return nil, err
	}
	if len(sources) == 0 {
		return nil, ErrNoEligibleSource
	}
	sem := symmetricSemaphore(opts.MaxConcurrent, len(sources))
	emissions := make([]Emission, len(sources))
	var wg sync.WaitGroup
	for index, src := range sources {
		dispatchOne(callCtx, ctx, sem, index, src, method, params, emissions, &wg, opts.DeferHealth, opts.ResponseLimit, opts.IdentityResponseLimit)
	}
	wg.Wait()
	return emissions, fanoutVerdict(emissions, callCtx)
}

// dispatchOne attempts one member's call under the shared semaphore and
// records its emission. Attempted calls report health here unless the read
// coordinator explicitly defers accounting through response validation. A
// caller that never acquires a local slot records nothing. Shared by the
// read paths and Broadcast: a broadcast failure cools the source for reads
// too, and a read failure cools it for writes.
func dispatchOne(callCtx, parent context.Context, sem chan struct{}, i int, src *Source, method string, params []any, emissions []Emission, wg *sync.WaitGroup, deferHealth bool, responseLimit, identityResponseLimit int64) {
	wg.Add(1)
	go func() {
		defer wg.Done()
		emissions[i] = requestEmission(callCtx, parent, sem, src, method, params, deferHealth, responseLimit, identityResponseLimit)
	}()
}

func requestEmission(callCtx, parent context.Context, sem chan struct{}, src *Source, method string, params []any, deferHealth bool, responseLimit, identityResponseLimit int64) Emission {
	emission := Emission{Src: src}
	if err := acquireFanoutSlot(callCtx, sem); err != nil {
		emission.Response.Exchange.Cause = err
		return emission
	}
	defer func() { <-sem }()
	release, err := src.acquireRequest(callCtx)
	if err != nil {
		emission.Response.Exchange.Cause = gateDeadline(parent, err)
		return emission
	}
	defer release()
	emission.Attempted = true
	emission.Response, emission.RTT = collectOne(callCtx, src, method, params, responseLimit, identityResponseLimit)
	accountEmission(callCtx, parent, &emission, deferHealth)
	return emission
}

// Forward sends a request to one eligible source at a time, in deterministic
// pool order. It fails over only after a transport-level failure. A JSON-RPC
// response error is an answer from that source and stops the sequence.
//
// Unlike Collect, this method deliberately avoids symmetric fan-out for
// unknown, heavy, or non-idempotent methods. The returned emissions contain
// only sources that were actually attempted.
func (p *Pool) Forward(ctx context.Context, method string, params []any, opts CollectOptions) ([]Emission, error) {
	callCtx, cancel := boundedFanout(ctx, opts.Timeout)
	defer cancel()
	if p.isClosed() {
		return nil, ErrClosed
	}
	if err := p.preflightRead(callCtx, opts); err != nil {
		return nil, err
	}

	sources, err := p.sourcesForCollect(opts)
	if err != nil {
		return nil, err
	}
	if len(sources) == 0 {
		return nil, ErrNoEligibleSource
	}

	emissions := make([]Emission, 0, len(sources))
	for _, src := range sources {
		if err := ContextError(callCtx); err != nil {
			return emissions, err
		}
		release, waitErr := src.acquireRequest(callCtx)
		if waitErr != nil {
			waitErr = gateDeadline(ctx, waitErr)
			emissions = append(emissions, Emission{Src: src, Response: rpc.Response{Exchange: rpc.Exchange{Cause: waitErr}}})
			// The caller's cancellation is not fleet silence. In particular,
			// the final member may never have acquired a scheduling slot;
			// preserve that cause instead of falling through to AllSourcesDown.
			if err := ContextError(ctx); err != nil {
				return emissions, err
			}
			// A local scheduling gate is not an upstream transport failure;
			// Forward must not turn it into an implicit source failover.
			if errors.Is(waitErr, ErrSourceGated) {
				return emissions, waitErr
			}
			continue
		}
		response, rtt := collectWithSlot(callCtx, src, method, params, release, opts.ResponseLimit, opts.IdentityResponseLimit)
		emission := Emission{Src: src, Response: response, RTT: rtt, Attempted: true}
		callErr := emission.Response.Err()

		accountEmission(callCtx, ctx, &emission, opts.DeferHealth)
		emissions = append(emissions, emission)

		// An adapter's internal failure is not a provider failure to fail over.
		// Preserve it even when the original cause chain includes a protocol
		// error: only a valid protocol answer stops forwarding successfully.
		if internalResponseCause(callErr) {
			return emissions, callErr
		}
		if callErr == nil || isJSONRPCResponseError(callErr) {
			return emissions, nil
		}
		if errors.Is(callErr, ErrChainIDMismatch) || Disposition(response, ctx.Err(), callCtx.Err()).LocalExcluded {
			return emissions, callErr
		}
	}
	// The final attempt has no next iteration to observe cancellation.
	if err := ContextError(callCtx); err != nil {
		return emissions, err
	}
	return emissions, ErrAllSourcesDown
}

// CallSourceWithLimitsStarted is the same bounded dependent request with a
// once-only notification when the supplier call enters bounded admission.
// Reference suppliers use it to dispatch every member before an early
// successful supplier cancels the remaining work.
func (p *Pool) CallSourceWithLimitsStarted(ctx context.Context, src *Source, method string, params []any, responseLimit, identityResponseLimit int64, started func()) rpc.Response {
	return p.callSourceWithLimits(ctx, src, method, params, responseLimit, identityResponseLimit, started)
}

// CallSourceWithLimits applies the parent call's response and identity ceilings
// to a dependent request on the same captured source.
func (p *Pool) CallSourceWithLimits(ctx context.Context, src *Source, method string, params []any, responseLimit, identityResponseLimit int64) rpc.Response {
	return p.callSourceWithLimits(ctx, src, method, params, responseLimit, identityResponseLimit, nil)
}

func (p *Pool) callSourceWithLimits(ctx context.Context, src *Source, method string, params []any, responseLimit, identityResponseLimit int64, started func()) rpc.Response {
	var notify func()
	if started != nil {
		var once sync.Once
		notify = func() { once.Do(started) }
		notify()
	}
	if responseLimit != 0 || identityResponseLimit != 0 {
		if err := ContextError(ctx); err != nil {
			return rpc.Response{Exchange: rpc.Exchange{Cause: err}}
		}
		if err := validateReadLimits(responseLimit, identityResponseLimit); err != nil {
			return rpc.Response{Exchange: rpc.Exchange{Cause: err}}
		}
	}
	if src == nil {
		return rpc.Response{Exchange: rpc.Exchange{Cause: ErrNoEligibleSource}}
	}
	if identityResponseLimit > 0 {
		if err := checkBoundedReadMembers([]*Source{src}, responseLimit, identityResponseLimit); err != nil {
			return rpc.Response{Exchange: rpc.Exchange{Cause: err}}
		}
	}
	// Admission dependencies are part of validating one primary response;
	// malformed or unavailable optional content must not alter source health,
	// but they still consume the source's shared scheduling budget.
	var response rpc.Response
	for attempt := range 3 {
		one, cancel := context.WithTimeout(ctx, 2*time.Second)
		release, err := src.acquireRequest(one)
		if err != nil {
			cancel()
			response.Exchange.Cause = errors.Join(err, response.Exchange.Cause)
			return response
		}
		response, _ = collectOneStarted(one, src, method, params, responseLimit, identityResponseLimit, notify)
		release()
		cancel()
		if !retryableReadResponse(ctx, response) || attempt == 2 {
			return response
		}
		timer := time.NewTimer(time.Duration(50*(1<<attempt)) * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			// Waiting for recovery is local work. Preserve the final actual
			// exchange, including its HTTP status and protocol answer.
			response.Exchange.Cause = errors.Join(ContextError(ctx), response.Exchange.Cause)
			return response
		case <-timer.C:
		}
	}
	panic("unreachable read retry")
}
func shouldRecordFailure(parent context.Context, err error) bool {
	return err != nil && Disposition(rpc.Response{Exchange: rpc.Exchange{Cause: err}}, parent.Err(), nil).HealthDelta < 0
}

// A usable answer takes precedence over the fan-out deadline in both
// Collect and Broadcast. Classify failures independently of arrival order.
func fanoutVerdict(emissions []Emission, callCtx context.Context) error {
	for _, emission := range emissions {
		if emission.Response.CandidateErr(true) == nil {
			return nil
		}
	}
	if err := ContextError(callCtx); err != nil {
		return err
	}
	for _, emission := range emissions {
		if errors.Is(emission.Response.Err(), ErrChainIDMismatch) {
			return emission.Response.Err()
		}
	}
	for _, emission := range emissions {
		if errors.Is(emission.Response.Err(), upstream.ErrBoundedReadUnsupported) {
			return emission.Response.Err()
		}
	}
	for _, emission := range emissions {
		cause := emission.Response.Err()
		if errors.Is(cause, rpc.ErrInvalidCanonicalResult) || errors.Is(cause, rpc.ErrInvalidOutcome) {
			return cause
		}
	}
	for _, emission := range emissions {
		response := emission.Response
		cause := response.Err()
		if response.Exchange.Cause == nil && response.Answer.Interpretation.Cause == nil {
			continue
		}
		if response.Answer.Interpretation.State == rpc.InterpretationInternalFailure ||
			response.Exchange.HTTPStatus >= 400 || errors.Is(cause, context.Canceled) ||
			errors.Is(cause, context.DeadlineExceeded) || errors.Is(cause, rpc.ErrDecisionComplete) {
			continue
		}
		if Disposition(response, nil, nil).LocalExcluded && errors.Is(cause, rpc.ErrMemoryBudget) {
			return cause
		}
	}
	return ErrAllSourcesDown
}

func isJSONRPCResponseError(err error) bool {
	var rpcErr rpc.ProtocolError
	return errors.As(err, &rpcErr)
}

func isHealthyRPCResponse(err error) bool {
	if err == nil {
		return true
	}
	if isRateLimitError(err) {
		return false
	}
	var rpcErr rpc.ProtocolError
	if !errors.As(err, &rpcErr) {
		return false
	}
	// These codes mean the peer could not process a valid JSON-RPC exchange.
	return !isProtocolServerError(err) && rpcErr.ErrorCode() != -32700 && rpcErr.ErrorCode() != -32600
}

// collectWithSlot runs collectOne with the source's pacing slot held,
// releasing it even when collectOne panics — parity with dispatchOne's
// defer release, so a panicking adapter cannot permanently wedge the
// source's scheduling budget. The caller records health after the call so
// recording still happens with the slot already freed.
func collectWithSlot(ctx context.Context, src *Source, method string, params []any, release func(), responseLimit, identityResponseLimit int64) (rpc.Response, time.Duration) {
	defer release()
	return collectOne(ctx, src, method, params, responseLimit, identityResponseLimit)
}

// collectOne retains the transport response and measures only the call, keeping
// lazy connection setup and identity probing outside the measured window.
func collectOne(ctx context.Context, src *Source, method string, params []any, responseLimit, identityResponseLimit int64) (rpc.Response, time.Duration) {
	return collectOneStarted(ctx, src, method, params, responseLimit, identityResponseLimit, nil)
}

func collectOneStarted(ctx context.Context, src *Source, method string, params []any, responseLimit, identityResponseLimit int64, started func()) (rpc.Response, time.Duration) {
	if started != nil {
		started()
	}
	client, err := src.clientForCall(ctx)
	if err != nil {
		return rpc.Response{Exchange: rpc.Exchange{Cause: err}}, 0
	}
	if identityResponseLimit > 0 {
		if err := checkBoundedReadTransport(client); err != nil {
			return rpc.Response{Exchange: rpc.Exchange{Cause: err}}, 0
		}
	}
	if err := src.verifyChainID(ctx, client, identityResponseLimit); err != nil {
		if shouldDiscardClient(err) {
			src.discardClient(client)
		}
		return rpc.Response{Exchange: rpc.Exchange{Cause: err}}, 0
	}
	start := time.Now()
	var response rpc.Response
	if responseLimit > 0 {
		bounded, ok := client.(upstream.BoundedCaller)
		if !ok {
			return rpc.Response{Exchange: rpc.Exchange{Cause: fmt.Errorf("transport has no bounded-call capability: %w", upstream.ErrBoundedReadUnsupported)}}, 0
		}
		response = bounded.CallBounded(ctx, responseLimit, method, params...)
	} else {
		response = client.Call(ctx, method, params...)
	}
	response = checkedTransportResponse(response)
	rtt := time.Since(start)
	if src.isClosed() && !errors.Is(response.Exchange.Cause, rpc.ErrInvalidOutcome) {
		response.Exchange.Cause = ErrClosed
	}
	if shouldDiscardClient(response.Err()) {
		src.discardClient(client)
	}
	return response, rtt
}

// shouldDiscardClient reports whether the connection is finished and must be
// dropped, classified on the neutral lifecycle sentinel every adapter maps
// its own closed-connection error onto.
func shouldDiscardClient(err error) bool {
	return errors.Is(err, upstream.ErrConnectionClosed)
}
