package read

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/internal/sources/pool"
	"github.com/codermaybe/ethguard/rpc"
)

func TestVotingGatedRetryRetainsAttemptEvidence(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		limited := errors.New("rate limit exceeded")
		dialer := slotScriptDialer{
			"https://a.test": func(context.Context, string) rpc.Response { return slotResult(`"ok"`) },
			"https://b.test": func(context.Context, string) rpc.Response {
				time.Sleep(time.Millisecond)
				return rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeResponded, HTTPStatus: 429, Cause: limited}}
			},
		}
		p := fixedPoolWith(t, 0, []pool.PoolOption{pool.WithDialer(dialer)},
			pool.Member{Name: "a", URL: "https://a.test"}, pool.Member{Name: "b", URL: "https://b.test"})
		// Prime pacing, then let the first business call start immediately.
		// Its next permit falls beyond the collection deadline, after backoff.
		b := p.VotingMembers()[1]
		if err := b.Call(t.Context(), "prime").Err(); !errors.Is(err, limited) {
			t.Fatal(err)
		}
		time.Sleep(b.Health().RequestPace)
		recorder := &captureRecorder{}
		agg := New(p, mustCorroboration(t, rpc.CorroborationMajority, 2), WithCollectTimeout(65*time.Millisecond), WithRecorder(recorder))
		plan := rawHealthPlan()
		plan.Method, plan.Workload = "m", adjudication.WorkloadSmall
		d, err := agg.ExecutePlan(t.Context(), rpc.Request{Method: "m"}, plan, false, receiveLimitsForTests())
		if !errors.Is(err, rpc.ErrInsufficientSupport) || len(d.Sources) != 2 || len(d.Support) != 1 || d.Support[0].Name != "a" {
			t.Fatalf("gated retry changed support: %+v err=%v", d, err)
		}
		s := d.Sources[1]
		if s.Source != b.Ref() || !s.Attempted || s.Relation != rpc.VerdictUnusable || s.Exchange.Progress != rpc.ExchangeResponded || s.Exchange.HTTPStatus != 429 {
			t.Fatalf("lost attempt evidence: %+v", s)
		}
		if len(d.SourceFaults) != 1 || d.SourceFaults[0].Source != b.Ref() || !errors.Is(d.SourceFaults[0].Err, limited) || !errors.Is(d.SourceFaults[0].Err, pool.ErrSourceGated) {
			t.Fatalf("lost upstream or local stop cause: %+v", d.SourceFaults)
		}
		if len(recorder.events) != 1 || len(recorder.events[0].Attempts) != 2 {
			t.Fatalf("attempt events: %+v", recorder.events)
		}
		if attempt := recorder.events[0].Attempts[1]; attempt.Source != "b" || !attempt.Failed || attempt.RTT != time.Millisecond {
			t.Fatalf("attempt event: %+v", attempt)
		}
		if h := b.Health(); h.Failures != 2 || h.RateLimited != 2 || h.Successes != 0 || errors.Is(h.LastError, pool.ErrSourceGated) {
			t.Fatalf("gate changed original health: %+v", h)
		}
	})
}
