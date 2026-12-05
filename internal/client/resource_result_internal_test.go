package client

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/internal/rpccall/methods"
	"github.com/codermaybe/ethguard/internal/runtime"
	"github.com/codermaybe/ethguard/internal/sources/transport"
	"github.com/codermaybe/ethguard/rpc"
)

// resourceClient sends every business request before any business response is
// released. L is a real HTTP 200 body exceeding the per-call cap; U is HTTP 503
// and retains the pool's normal two retries (three business attempts).
// Leading L/B/U slots precede the first A representative, so early stopping
// cannot hide their observed facts. No server-write signal pretends to prove
// that the client has already processed a response.
func resourceClient(t *testing.T, shape string, waitLast bool) (*Client, []*atomic.Int32) {
	t.Helper()
	ready := make(chan struct{})
	var entered atomic.Int32
	cfg := Config{ChainID: 1}
	counts := make([]*atomic.Int32, 0, len(shape))
	for i := range len(shape) {
		kind := shape[i]
		url, count := memoryHTTP(t, func(w http.ResponseWriter, r *http.Request, id json.RawMessage, call int32) {
			if call == 1 {
				memoryHTTPResult(w, id)
				return
			}
			maxCalls := int32(2)
			if kind == 'U' && !(waitLast && i == len(shape)-1) {
				maxCalls = 4 // identity probe plus the three ordinary HTTP 503 attempts
			}
			if call > maxCalls {
				t.Errorf("source %d exceeded its retry contract: request %d, maximum %d", i, call, maxCalls)
			}
			if call == 2 && entered.Add(1) == int32(len(shape)) {
				close(ready)
			}
			select {
			case <-ready:
			case <-r.Context().Done():
				return
			}
			if waitLast && i == len(shape)-1 {
				<-r.Context().Done()
				return
			}
			switch kind {
			case 'A':
				memoryHTTPResult(w, id)
			case 'B':
				_, _ = fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":"0x2"}`, id)
			case 'L':
				_, _ = fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"extra":"%s","result":"0x1"}`, id, strings.Repeat("x", 2048))
			case 'U':
				w.WriteHeader(http.StatusServiceUnavailable)
				_, _ = w.Write([]byte("provider unavailable"))
			default:
				t.Errorf("unknown resource fixture kind %c", kind)
			}
		})
		cfg.Endpoints = append(cfg.Endpoints, url)
		counts = append(counts, count)
	}
	c, err := openWithCallMemory(cfg, clientMemoryPolicy(len(shape)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)
	return c, counts
}

func assertResourceResult(t *testing.T, value *big.Int, result CallResult, err, want error, reason rpc.DecisionReason) {
	t.Helper()
	if result.Err != err || result.Decision == nil { //nolint:errorlint // Return, committed result and capture must share the exact error instance; equivalence would hide replacement.
		t.Fatalf("result delivery: value=%v result=%+v error=%v", value, result, err)
	}
	d := result.Decision
	if d.Adjudication.Basis != 5 || d.Adjudication.Required != 3 || d.Adjudication.Reason != reason || d.Prepared == nil || d.Prepared.Method != methods.MethodChainID || d.Prepared.Params != nil || d.Reference != nil || len(d.Sources) != 5 || len(d.Participants) != 5 {
		t.Fatalf("resource result lost fixed facts: %+v error=%v", d, err)
	}
	if want == nil {
		if err != nil || value == nil || value.Int64() != 1 || d.Status != rpc.Corroborated || string(d.Value) != `"0x1"` {
			t.Fatalf("stable partial success: %v %+v %v", value, d, err)
		}
		return
	}
	if value != nil || d.Status != rpc.Unknown || d.Value != nil || !errors.Is(err, want) {
		t.Fatalf("failed resource result: %v %+v %v; want %v", value, d, err, want)
	}
	if errors.Is(err, rpc.ErrMemoryBudget) != errors.Is(want, rpc.ErrMemoryBudget) || errors.Is(err, rpc.ErrConflict) != errors.Is(want, rpc.ErrConflict) {
		t.Fatalf("top-level result joined mutually exclusive classes: %v", err)
	}
	if errors.Is(want, rpc.ErrMemoryBudget) {
		var limit *transport.BodyLimitError
		if !errors.Is(err, transport.ErrBodyTooLarge) || !errors.As(err, &limit) || limit.Source != transport.LocalMethodCap || limit.Limit != 1024 {
			t.Fatalf("resource result lost actual local ceiling: %v", err)
		}
	}
}

func assertResourceSources(t *testing.T, c *Client, shape string, counts []*atomic.Int32, d *rpc.Decision, waitLast bool) {
	t.Helper()
	snapshots := c.Sources()
	var supports, rejects []rpc.SourceRef
	var observedCandidates int
	for i, kind := range []byte(shape) {
		source, health := d.Sources[i], snapshots[i].Health
		wantCalls := int32(2)
		if kind == 'U' && !(waitLast && i == len(shape)-1) {
			wantCalls = 4
		}
		if source.Source != snapshots[i].Source || d.Participants[i] != source.Source || !source.Attempted || counts[i].Load() != wantCalls {
			t.Fatalf("source %d identity/attempt changed: %+v requests=%d want=%d", i, source, counts[i].Load(), wantCalls)
		}
		if err := source.Answer.Validate(source.Exchange); err != nil {
			t.Fatalf("source %d invalid facts: %v / %+v", i, err, source)
		}
		cause := adjudication.SourceCause(source, false)
		if source.Relation == rpc.VerdictSupported {
			supports = append(supports, source.Source)
		}
		if source.Relation == rpc.VerdictDissented {
			rejects = append(rejects, source.Source)
		}
		if waitLast && i == len(shape)-1 {
			if !errors.Is(cause, rpc.ErrDecisionComplete) || health.Successes != 0 || health.Failures != 0 || errors.Is(cause, rpc.ErrMemoryBudget) {
				t.Fatalf("early-stop source became resource/provider failure: %+v health=%+v", source, health)
			}
			continue
		}
		switch kind {
		case 'L':
			var limit *transport.BodyLimitError
			if source.Exchange.HTTPStatus != http.StatusOK || source.Exchange.Progress != rpc.ExchangeResponded || source.Answer.Kind != rpc.AnswerUnassessed || !errors.Is(cause, rpc.ErrMemoryBudget) || !errors.As(cause, &limit) || limit.Source != transport.LocalMethodCap {
				t.Fatalf("source %d lost local receive facts: %+v cause=%v", i, source, cause)
			}
			if source.Relation != rpc.VerdictUnusable || source.Answer.Interpretation.State != rpc.InterpretationUnassessed {
				t.Fatalf("local receive refusal invented a method judgment: %+v", source)
			}
			if health.Successes != 0 || health.Failures != 0 || health.ConsecutiveFailures != 0 || !health.LastSuccess.IsZero() || !health.LastFailure.IsZero() || health.LatencyEWMA != 0 || health.LatencyP95 != 0 || health.LatencyP99 != 0 {
				t.Fatalf("local source %d changed health: %+v", i, health)
			}
		case 'U':
			if source.Exchange.HTTPStatus != http.StatusServiceUnavailable || source.Exchange.Progress != rpc.ExchangeCompleted || source.Answer.Kind != rpc.AnswerUnassessed || cause == nil || errors.Is(cause, rpc.ErrMemoryBudget) || health.Failures != 3 || health.Successes != 0 {
				t.Fatalf("source %d lost HTTP fault attribution: %+v health=%+v", i, source, health)
			}
		case 'A', 'B':
			// With four As, the fourth body may be beyond the actual cutoff.
			// It must then remain the real early-stop observation, not a vote.
			if errors.Is(cause, rpc.ErrDecisionComplete) {
				if shape != "LAAAA" || kind != 'A' || source.Relation == rpc.VerdictSupported || health.Failures != 0 {
					t.Fatalf("unexpected omitted source %d: %+v health=%+v", i, source, health)
				}
				continue
			}
			observedCandidates++
			wantRelation := rpc.VerdictSupported
			if kind == 'B' {
				wantRelation = rpc.VerdictDissented
			}
			if source.Relation != wantRelation || source.Exchange.HTTPStatus != http.StatusOK || source.Exchange.Progress != rpc.ExchangeCompleted || source.Answer.Kind != rpc.AnswerResult || cause != nil || health.Successes != 1 || health.Failures != 0 {
				t.Fatalf("source %d lost valid answer: %+v health=%+v", i, source, health)
			}
		}
	}
	if !slices.Equal(d.Support, supports) || !slices.Equal(d.Reject, rejects) {
		t.Fatalf("support/reject lost observed source relations: decision=%+v support=%v reject=%v", d, supports, rejects)
	}
	grouped := 0
	for _, group := range d.Adjudication.Candidates {
		grouped += len(group.Sources)
	}
	if grouped != observedCandidates || len(d.Support)+len(d.Reject) != observedCandidates {
		t.Fatalf("candidate membership differs from observed answers: decision=%+v observed=%d", d, observedCandidates)
	}
	assertMemoryIdle(t, c)
}

func TestClientResourceResultMatrix(t *testing.T) {
	for _, tc := range []struct {
		name, shape string
		err         error
		reason      rpc.DecisionReason
		groups      int
		waitLast    bool
	}{
		{"four agree plus local", "LAAAA", nil, rpc.ReasonAccepted, 1, false},
		{"majority with dissent and local", "LBAAA", nil, rpc.ReasonAccepted, 2, false},
		{"one candidate could become conflict", "LAUUU", rpc.ErrMemoryBudget, rpc.ReasonResourceLimit, 1, false},
		{"unknown can reach quorum", "LLAAU", rpc.ErrMemoryBudget, rpc.ReasonResourceLimit, 1, false},
		{"conflict cannot become accepted", "LABUU", rpc.ErrConflict, rpc.ReasonConflictingCandidates, 2, false},
		{"all local", "LLLLL", rpc.ErrMemoryBudget, rpc.ReasonResourceLimit, 0, false},
		{"no candidate could become insufficient", "LUUUU", rpc.ErrMemoryBudget, rpc.ReasonResourceLimit, 0, false},
		{"all provider failures", "UUUUU", ErrAllSourcesDown, rpc.ReasonUnassessed, 0, false},
		{"stable insufficient without local", "AUUUU", rpc.ErrInsufficientSupport, rpc.ReasonInsufficientSupport, 1, false},
		{"earlier terminal local cannot represent", "LUAAA", nil, rpc.ReasonAccepted, 1, false},
		{"terminal local permits stable early stop", "LAAAU", nil, rpc.ReasonAccepted, 1, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, counts := resourceClient(t, tc.shape, tc.waitLast)
			type completed struct {
				value  *big.Int
				result CallResult
				err    error
			}
			done := make(chan completed, 1)
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			go func() { value, result, err := c.ChainID(ctx); done <- completed{value, result, err} }()
			out := memoryReceive(t, done)
			assertResourceResult(t, out.value, out.result, out.err, tc.err, tc.reason)
			d := out.result.Decision
			if len(d.Adjudication.Candidates) != tc.groups {
				t.Fatalf("candidate groups=%+v, want %d", d.Adjudication.Candidates, tc.groups)
			}
			if tc.err == nil {
				first := strings.IndexByte(tc.shape, 'A')
				if d.Representative != c.Sources()[first].Source || len(d.Support) < 3 {
					t.Fatalf("local refusal supplied representative or changed quorum: %+v", d)
				}
			}
			assertResourceSources(t, c, tc.shape, counts, d, tc.waitLast)
		})
	}
}

func TestClientResourceResultFinalCancellationWins(t *testing.T) {
	for _, tc := range []struct {
		shape string
		err   error
	}{
		{"LAUUU", rpc.ErrMemoryBudget},
		{"LABUU", rpc.ErrConflict},
	} {
		t.Run(tc.shape, func(t *testing.T) {
			c, counts := resourceClient(t, tc.shape, false)
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			var observed *rpc.Decision
			value, result, err := executeOperation(c, ctx, runtime.CallEntryNativeQuantity, methods.MethodChainID, func(e *execution) (*big.Int, CallResult, error) {
				value, result, err := readQuantityExec(e.ctx, c, e.reservation, methods.MethodChainID)
				if !errors.Is(err, tc.err) || result.Decision == nil {
					t.Fatalf("underlying result before cancellation: %+v / %v", result, err)
				}
				observed = result.Decision
				cancel()
				if u := c.runtime.CallMemoryUsage(); u.ReservedBytes == 0 || u.Entries != 1 {
					t.Fatalf("cancel refunded a still-running root: %+v", u)
				}
				return value, result, err
			})
			if value != nil || !errors.Is(err, context.Canceled) || errors.Is(err, rpc.ErrMemoryBudget) || errors.Is(err, rpc.ErrConflict) || result.Err != err || result.Decision == observed { //nolint:errorlint // Return, committed result and capture must share the exact error instance; equivalence would hide replacement.
				t.Fatalf("final cancellation did not take precedence: %v %+v %v", value, result, err)
			}
			expected := *observed
			expected.Status, expected.Value, expected.Adjudication.Reason = rpc.Unknown, nil, rpc.ReasonUnassessed
			if !reflect.DeepEqual(*result.Decision, expected) {
				t.Fatalf("cancel changed real source facts: %+v expected=%+v", result.Decision, expected)
			}
			assertResourceSources(t, c, tc.shape, counts, result.Decision, false)
		})
	}
}
