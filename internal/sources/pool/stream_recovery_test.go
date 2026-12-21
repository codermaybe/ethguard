package pool

import (
	"context"
	"encoding/json"
	"errors"
	"math/big"
	"strconv"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/codermaybe/ethguard/rpc"
)

type recoveryPeer struct {
	call func(context.Context, string, ...any) rpc.Response
}

func (p *recoveryPeer) Call(ctx context.Context, m string, a ...any) rpc.Response {
	return p.call(ctx, m, a...)
}
func (*recoveryPeer) ChainID(context.Context) (*big.Int, error) { return big.NewInt(1), nil }
func (*recoveryPeer) Close()                                    {}
func recoveredAnswer() rpc.Response {
	return rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeCompleted}, Answer: rpc.Answer{Kind: rpc.AnswerResult, Result: json.RawMessage(`"0x1"`)}}
}
func recoveryPool(t *testing.T, p *recoveryPeer) *Pool {
	t.Helper()
	pool, err := NewWithMembers(0, []Member{{Name: "one", URL: "https://one.example", Dialer: &contractDialer{transport: p}}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	return pool
}

func TestReadStreamRecoversTransientFailuresOnSameFrozenRequest(t *testing.T) {
	for _, status := range []int{429, 503} {
		t.Run(strconv.Itoa(status), func(t *testing.T) {
			var calls atomic.Int32
			peer := &recoveryPeer{call: func(_ context.Context, m string, a ...any) rpc.Response {
				if m != "eth_getBalance" || a[1] != "fixed-hash" {
					t.Errorf("retry changed request: %s %v", m, a)
				}
				if calls.Add(1) == 1 {
					return rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeCompleted, HTTPStatus: status, Cause: errors.New("temporary upstream error")}}
				}
				return recoveredAnswer()
			}}
			p := recoveryPool(t, peer)
			ctx, cancel := context.WithTimeout(t.Context(), time.Second)
			defer cancel()
			stream, err := p.StreamMemberResponses(ctx, "eth_getBalance", []any{"address", "fixed-hash"}, CollectOptions{DeferHealth: true})
			if err != nil {
				t.Fatal(err)
			}
			var all []Emission
			for e := range stream.Results() {
				all = append(all, e)
				e.FinalizeHealth(e.Response.Err())
			}
			stream.Close()
			if cause := stream.Cause(); cause != nil {
				t.Fatalf("completed fan-out acquired a cancellation: %v", cause)
			}
			if len(all) != 1 || all[0].Response.Err() != nil || calls.Load() != 2 {
				t.Fatalf("recovery=%+v calls=%d", all, calls.Load())
			}
			if h := all[0].Src.Health(); h.Failures != 1 || h.Successes != 1 {
				t.Fatalf("lost attempt health: %+v", h)
			}
		})
	}
}

func TestReadStreamStoppedRetryKeepsLastAttempt(t *testing.T) {
	for _, tc := range []struct {
		name        string
		attempts    int
		deferred    bool
		cancelAfter time.Duration
	}{
		{name: "gated before dispatch"},
		{name: "gated after first", attempts: 1},
		{name: "gated after second", attempts: 2, deferred: true},
		{name: "canceled in backoff", attempts: 1, deferred: true, cancelAfter: 10 * time.Millisecond},
		{name: "canceled at gate", attempts: 1, deferred: true, cancelAfter: time.Second},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				peer := &recoveryPeer{}
				p := recoveryPool(t, peer)
				src := p.VotingMembers()[0]
				pause := func() {
					src.stats.mu.Lock()
					src.stats.scheduleNext = time.Now().Add(time.Minute)
					src.stats.mu.Unlock()
				}
				if tc.attempts == 0 {
					pause()
				}
				original := errors.New("upstream unavailable")
				calls := 0
				peer.call = func(context.Context, string, ...any) rpc.Response {
					calls++
					time.Sleep(time.Duration(calls) * time.Millisecond)
					if calls < tc.attempts {
						return rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeStarted, Cause: errors.New("connection lost")}}
					}
					pause()
					r := recoveredAnswer()
					r.Exchange.HTTPStatus, r.Exchange.Cause = 503, original
					return r
				}
				ctx, cancel := context.WithCancelCause(t.Context())
				defer cancel(nil)
				stop := ErrSourceGated
				class := context.DeadlineExceeded
				if tc.cancelAfter > 0 {
					stop = errors.New("stop recovery")
					class = context.Canceled
					time.AfterFunc(tc.cancelAfter, func() { cancel(stop) })
				}
				ems, err := p.drainReadStream(ctx, "eth_getBalance", nil, CollectOptions{DeferHealth: tc.deferred})
				if !errors.Is(err, ctx.Err()) || len(ems) != 1 || calls != tc.attempts {
					t.Fatalf("emissions=%+v calls=%d err=%v", ems, calls, err)
				}
				e := ems[0]
				r := e.Response
				e.FinalizeHealth(r.Err())
				if e.Src != src || e.Attempted != (calls > 0) || e.RTT != time.Duration(calls)*time.Millisecond || !errors.Is(r.Err(), stop) || !errors.Is(r.Err(), class) {
					t.Fatalf("lost dispatch or stop: %+v err=%v", e, r.Err())
				}
				if calls == 0 {
					if r.Exchange.Progress != rpc.ExchangeNotStarted || r.Exchange.HTTPStatus != 0 || r.Answer.Kind != rpc.AnswerUnassessed {
						t.Fatalf("gate invented a response: %+v", r)
					}
				} else if r.Exchange.Progress != rpc.ExchangeCompleted || r.Exchange.HTTPStatus != 503 || !errors.Is(r.Err(), original) || r.Answer.Kind != rpc.AnswerResult || r.CandidateErr(true) == nil {
					t.Fatalf("lost or admitted failed exchange: %+v", r)
				}
				if h := src.Health(); h.Failures != uint64(calls) || h.Successes != 0 || h.RequestInFlight != 0 || calls > 0 && (!errors.Is(h.LastError, original) || errors.Is(h.LastError, stop)) {
					t.Fatalf("retry stop changed settled health: %+v", h)
				}
			})
		})
	}
}

func TestReadStreamUsesOriginalDeadlineAndJoinsCancellation(t *testing.T) {
	for _, tt := range []struct {
		name       string
		collection bool
		failures   uint64
	}{
		{name: "caller deadline"},
		{name: "collection deadline", collection: true, failures: 1},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var calls, active atomic.Int32
			entered := make(chan struct{}, 1)
			peer := &recoveryPeer{call: func(ctx context.Context, _ string, _ ...any) rpc.Response {
				calls.Add(1)
				active.Add(1)
				defer active.Add(-1)
				entered <- struct{}{}
				<-ctx.Done()
				return rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeStarted, Cause: ctx.Err()}}
			}}
			p := recoveryPool(t, peer)
			ctx := t.Context()
			opts := CollectOptions{DeferHealth: true}
			if tt.collection {
				opts.Timeout = 40 * time.Millisecond
			} else {
				var cancel context.CancelFunc
				ctx, cancel = context.WithTimeout(ctx, 40*time.Millisecond)
				defer cancel()
			}
			stream, err := p.StreamMemberResponses(ctx, "eth_getBalance", nil, opts)
			if err != nil {
				t.Fatal(err)
			}
			<-entered
			for e := range stream.Results() {
				e.FinalizeHealth(e.Response.Err())
				if !errors.Is(e.Response.Err(), context.DeadlineExceeded) {
					t.Fatalf("lost deadline: %v", e.Response.Err())
				}
			}
			stream.Close()
			if cause := stream.Cause(); !errors.Is(cause, context.DeadlineExceeded) {
				t.Fatalf("fan-out cause = %v, want the original deadline", cause)
			}
			if calls.Load() != 1 || active.Load() != 0 {
				t.Fatalf("retry outlived original budget calls=%d active=%d", calls.Load(), active.Load())
			}
			if h := p.VotingMembers()[0].Health(); h.Failures != tt.failures || h.Successes != 0 {
				t.Fatalf("deadline health = %+v, want %d failures and no successes", h, tt.failures)
			}
		})
	}
}

func TestReadStreamCanceledBeforeCompositeDispatch(t *testing.T) {
	p := recoveryPool(t, &recoveryPeer{})
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	// Both the free concurrency slot and the cancellation are ready. A
	// dispatch that wins the slot must still leave the member unattempted.
	opts := CollectOptions{Read: func(context.Context, *Source) Emission {
		t.Error("composite read started after cancellation")
		return Emission{Response: rpc.Response{Exchange: rpc.Exchange{Cause: context.Canceled}}}
	}}
	for range 32 {
		emissions, err := runBoundedReadRoute(ctx, p, "stream", opts)
		if !errors.Is(err, context.Canceled) || len(emissions) != 1 || emissions[0].Attempted || !errors.Is(emissions[0].Response.Err(), context.Canceled) {
			t.Fatalf("canceled composite read: emissions=%+v err=%v", emissions, err)
		}
	}
}

func TestReadStreamCloseDoesNotPenalizeCanceledMinority(t *testing.T) {
	for _, tt := range []struct {
		name      string
		composite bool
		deferred  bool
	}{
		{name: "direct immediate"},
		{name: "direct deferred", deferred: true},
		{name: "composite immediate", composite: true},
		{name: "composite deferred", composite: true, deferred: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			entered := make(chan struct{}, 1)
			peer := &recoveryPeer{call: func(ctx context.Context, _ string, _ ...any) rpc.Response {
				entered <- struct{}{}
				<-ctx.Done()
				return rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeStarted, Cause: ctx.Err()}}
			}}
			p := recoveryPool(t, peer)
			opts := CollectOptions{DeferHealth: tt.deferred}
			if tt.composite {
				opts.Read = func(ctx context.Context, src *Source) Emission {
					return Emission{Response: p.CallSourceWithLimits(ctx, src, "eth_getBalance", nil, 0, 0)}
				}
			}
			stream, err := p.StreamMemberResponses(t.Context(), "eth_getBalance", nil, opts)
			if err != nil {
				t.Fatal(err)
			}
			<-entered
			stream.Close()
			for e := range stream.Results() {
				if !errors.Is(e.Response.Err(), context.Canceled) {
					t.Fatalf("local cancellation lost its source cause: %v", e.Response.Err())
				}
				e.FinalizeHealth(e.Response.Err())
			}
			if cause := stream.Cause(); !errors.Is(cause, context.Canceled) {
				t.Fatalf("fan-out cause = %v, want the local cancellation", cause)
			}
			if h := p.VotingMembers()[0].Health(); h.Failures != 0 || h.Successes != 0 {
				t.Fatalf("local completion was classified as provider failure: %+v", h)
			}
		})
	}
}

func TestReadStreamRecoversCoolingSourceWithoutShrinkingBasis(t *testing.T) {
	peer := &recoveryPeer{call: func(context.Context, string, ...any) rpc.Response { return recoveredAnswer() }}
	p := recoveryPool(t, peer)
	src := p.VotingMembers()[0]
	for range eligibleFailureThreshold {
		src.stats.observeFailure(errors.New("down"))
	}
	src.stats.mu.Lock()
	src.stats.lastFailure = time.Now().Add(-2 * time.Second)
	src.stats.mu.Unlock()
	if src.requestable(time.Now()) {
		t.Fatal("fixture did not open circuit")
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	stream, err := p.StreamMemberResponses(ctx, "eth_getBalance", nil, CollectOptions{})
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	for e := range stream.Results() {
		count++
		if e.Src != src || e.Response.Err() != nil {
			t.Fatalf("recovery lost original member: %+v", e)
		}
	}
	stream.Close()
	if count != 1 || !src.requestable(time.Now()) {
		t.Fatalf("circuit failed to recover: %+v", src.Health())
	}
}

func TestBroadcastDoesNotReplayRetryableFailure(t *testing.T) {
	var calls atomic.Int32
	peer := &recoveryPeer{call: func(context.Context, string, ...any) rpc.Response {
		calls.Add(1)
		return rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeCompleted, HTTPStatus: 503, Cause: errors.New("temporary")}}
	}}
	p := recoveryPool(t, peer)
	_, _ = p.Broadcast(t.Context(), "eth_sendRawTransaction", []any{"0x01"})
	if calls.Load() != 1 {
		t.Fatalf("broadcast replayed %d times", calls.Load())
	}
}

func TestReadStreamRetryBudgetStopsAfterThreeAttempts(t *testing.T) {
	var calls atomic.Int32
	peer := &recoveryPeer{call: func(context.Context, string, ...any) rpc.Response {
		calls.Add(1)
		return rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeCompleted, HTTPStatus: 503, Cause: errors.New("still unavailable")}}
	}}
	p := recoveryPool(t, peer)
	stream, err := p.StreamMemberResponses(t.Context(), "eth_getBalance", nil, CollectOptions{DeferHealth: true})
	if err != nil {
		t.Fatal(err)
	}
	for e := range stream.Results() {
		e.FinalizeHealth(e.Response.Err())
		if e.Response.Err() == nil {
			t.Fatal("exhausted recovery produced success")
		}
	}
	stream.Close()
	if calls.Load() != 3 || p.VotingMembers()[0].Health().Failures != 3 {
		t.Fatalf("recovery budget calls=%d health=%+v", calls.Load(), p.VotingMembers()[0].Health())
	}
}

func TestCompositeReadRecoversCoolingSourceWithoutNestedLease(t *testing.T) {
	var calls atomic.Int32
	p := recoveryPool(t, &recoveryPeer{call: func(context.Context, string, ...any) rpc.Response {
		calls.Add(1)
		return recoveredAnswer()
	}})
	src := p.VotingMembers()[0]
	for range eligibleFailureThreshold {
		src.stats.observeFailure(errors.New("previous outage"))
	}
	src.stats.mu.Lock()
	src.stats.lastFailure = time.Now().Add(-2 * time.Second)
	src.stats.mu.Unlock()
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	stream, err := p.StreamMemberResponses(ctx, "eth_getLogs", nil, CollectOptions{Read: func(ctx context.Context, member *Source) Emission {
		return Emission{Response: p.CallSourceWithLimits(ctx, member, "eth_getBlockByHash", []any{"fixed", false}, 0, 0)}
	}})
	if err != nil {
		t.Fatal(err)
	}
	for e := range stream.Results() {
		if e.Response.Err() != nil {
			t.Fatalf("composite recovery blocked itself: %v", e.Response.Err())
		}
	}
	stream.Close()
	if calls.Load() != 1 {
		t.Fatalf("composite dependency calls=%d, want 1", calls.Load())
	}
}

func TestReadStreamFreezesContextClassAndCustomCause(t *testing.T) {
	cause := errors.New("custom fan-out cancellation")
	entered := make(chan struct{})
	peer := &recoveryPeer{call: func(ctx context.Context, _ string, _ ...any) rpc.Response {
		close(entered)
		<-ctx.Done()
		return rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeStarted, Cause: ctx.Err()}}
	}}
	p := recoveryPool(t, peer)
	ctx, cancel := context.WithCancelCause(t.Context())
	defer cancel(nil)
	stream, err := p.StreamMemberResponses(ctx, "eth_getBalance", nil, CollectOptions{})
	if err != nil {
		t.Fatal(err)
	}
	<-entered
	cancel(cause)
	for range stream.Results() {
	}
	stream.Close()
	if stream.Err() != context.Canceled || !errors.Is(stream.Cause(), cause) { //nolint:errorlint // Err must remain the frozen Context.Err sentinel; the custom cause is reported separately.
		t.Fatalf("termination = %v / %v", stream.Err(), stream.Cause())
	}
}
