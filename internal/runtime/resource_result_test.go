package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/internal/rpccall/methods"
	"github.com/codermaybe/ethguard/internal/sources/pool"
	"github.com/codermaybe/ethguard/internal/sources/transport"
	nativehttp "github.com/codermaybe/ethguard/internal/sources/transport/http"
	"github.com/codermaybe/ethguard/rpc"
)

func runtimeResourceFleet(t *testing.T, shape string, wireCap int64, mode rpc.CorroborationMode) (*Runtime, []*atomic.Int32) {
	t.Helper()
	ready := make(chan struct{})
	var entered atomic.Int32
	members := make([]pool.Member, len(shape))
	counts := make([]*atomic.Int32, len(shape))
	for i := range len(shape) {
		counts[i] = new(atomic.Int32)
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			var call struct {
				ID     json.RawMessage `json:"id"`
				Method string          `json:"method"`
			}
			if err := json.NewDecoder(req.Body).Decode(&call); err != nil {
				t.Errorf("request decode: %v", err)
				return
			}
			if call.Method != methods.MethodChainID {
				t.Errorf("unexpected reference/dependency request %s", call.Method)
			}
			w.Header().Set("Content-Type", "application/json")
			count := counts[i].Add(1)
			if count == 1 {
				_, _ = fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":"0x1"}`, call.ID)
				return
			}
			if count != 2 {
				t.Errorf("source %d retried: %d", i, count)
			}
			if entered.Add(1) == int32(len(shape)) {
				close(ready)
			}
			select {
			case <-ready:
			case <-req.Context().Done():
				return
			}
			switch shape[i] {
			case 'L':
				_, _ = fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"extra":"%s","result":"0x1"}`, call.ID, strings.Repeat("x", 65<<10))
			case 'A':
				_, _ = fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":"0x1"}`, call.ID)
			case 'B':
				_, _ = fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":"0x2"}`, call.ID)
			}
		}))
		t.Cleanup(server.Close)
		members[i] = pool.Member{Name: fmt.Sprintf("source-%d", i), URL: server.URL}
	}
	p, err := pool.NewWithMembers(1, members, pool.WithDialer(nativehttp.Dialer{BodyLimit: wireCap}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Close)
	floor := 2
	if mode == rpc.CorroborationForwarded {
		floor = 0
	}
	rule, err := adjudication.NewCorroboration(mode, floor)
	if err != nil {
		t.Fatal(err)
	}
	r, err := Build(Inputs{Pool: p, Corroboration: rule})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(r.Close)
	return r, counts
}

func TestRuntimeSingletonStrictKeepsSelectedValue(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		var call struct {
			ID json.RawMessage `json:"id"`
		}
		if err := json.NewDecoder(req.Body).Decode(&call); err != nil {
			t.Error(err)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":"0x1"}`, call.ID)
	}))
	defer server.Close()
	p, err := pool.NewWithMembers(1, []pool.Member{{Name: "only", URL: server.URL}}, pool.WithDialer(nativehttp.Dialer{}))
	if err != nil {
		t.Fatal(err)
	}
	rule, err := adjudication.NewCorroboration(rpc.CorroborationMajority, 1)
	if err != nil {
		p.Close()
		t.Fatal(err)
	}
	r, err := Build(Inputs{Pool: p, Corroboration: rule})
	if err != nil {
		p.Close()
		t.Fatal(err)
	}
	defer r.Close()
	for _, tc := range []struct {
		name   string
		read   func(context.Context, rpc.Request) (*rpc.Decision, error)
		want   error
		reason rpc.DecisionReason
	}{
		{"generic", r.Read, nil, rpc.ReasonAccepted},
		{"strict", r.ReadStrict, rpc.ErrGuaranteeNotMet, rpc.ReasonGuaranteeNotMet},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d, err := tc.read(t.Context(), rpc.Request{Method: methods.MethodChainID})
			if !errors.Is(err, tc.want) || d == nil {
				t.Fatalf("read = %+v, %v; want %v", d, err, tc.want)
			}
			if d.Status != rpc.Selected || string(d.Value) != `"0x1"` || d.Adjudication.Reason != tc.reason || d.Adjudication.Basis != 1 || d.Adjudication.Required != 1 || len(d.Support) != 1 || len(d.Sources) != 1 || len(d.Adjudication.Candidates) != 1 || d.Prepared == nil {
				t.Fatalf("lost formed singleton selection: %+v", d)
			}
		})
	}
}

func TestRuntimeResourceResultUnanimity(t *testing.T) {
	for _, tc := range []struct {
		shape                   string
		err                     error
		reason                  rpc.DecisionReason
		support, reject, groups int
	}{
		{"LAAAA", rpc.ErrMemoryBudget, rpc.ReasonResourceLimit, 4, 0, 1},
		{"LBAAA", rpc.ErrConflict, rpc.ReasonConflictingCandidates, 3, 1, 2},
	} {
		t.Run(tc.shape, func(t *testing.T) {
			r, calls := runtimeResourceFleet(t, tc.shape, 0, rpc.CorroborationUnanimity)
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			d, err := r.ReadStrict(ctx, rpc.Request{Method: methods.MethodChainID})
			if !errors.Is(err, tc.err) || errors.Is(err, rpc.ErrMemoryBudget) != errors.Is(tc.err, rpc.ErrMemoryBudget) || errors.Is(err, rpc.ErrConflict) != errors.Is(tc.err, rpc.ErrConflict) {
				t.Fatalf("unanimity wrong conclusion: %+v error=%v want=%v", d, err, tc.err)
			}
			if d.Status != rpc.Unknown || d.Value != nil || d.Adjudication.Reason != tc.reason || d.Adjudication.Basis != 5 || d.Adjudication.Required != 3 || d.Prepared == nil || d.Prepared.Method != methods.MethodChainID || d.Prepared.Params != nil || len(d.Sources) != 5 || len(d.Participants) != 5 || len(d.Support) != tc.support || len(d.Reject) != tc.reject || len(d.Adjudication.Candidates) != tc.groups {
				t.Fatalf("unanimity lost observed facts: %+v", d)
			}
			local := d.Sources[0]
			cause := adjudication.SourceCause(local, false)
			var limit *transport.BodyLimitError
			if !local.Attempted || local.Exchange.Progress != rpc.ExchangeResponded || local.Exchange.HTTPStatus != http.StatusOK || local.Answer.Kind != rpc.AnswerUnassessed || !errors.Is(cause, rpc.ErrMemoryBudget) || !errors.Is(cause, transport.ErrBodyTooLarge) || !errors.As(cause, &limit) || limit.Source != transport.LocalMethodCap {
				t.Fatalf("unanimity lost local receive cause: %+v error=%v", local, cause)
			}
			if errors.Is(tc.err, rpc.ErrMemoryBudget) && (!errors.Is(err, transport.ErrBodyTooLarge) || !errors.As(err, &limit) || limit.Source != transport.LocalMethodCap) {
				t.Fatalf("resource conclusion lost original cap cause: %v", err)
			}
			for i, snapshot := range r.Sources() {
				if err := d.Sources[i].Answer.Validate(d.Sources[i].Exchange); err != nil {
					t.Fatalf("source %d has invalid facts: %v / %+v", i, err, d.Sources[i])
				}
				if calls[i].Load() != 2 || d.Sources[i].Source != snapshot.Source || d.Participants[i] != snapshot.Source {
					t.Fatalf("source %d lost fixed membership or retried: calls=%d decision=%+v", i, calls[i].Load(), d)
				}
				if i == 0 {
					if d.Sources[i].Relation != rpc.VerdictUnusable || d.Sources[i].Answer.Interpretation.State != rpc.InterpretationUnassessed {
						t.Fatalf("local receive refusal invented a method judgment: %+v", d.Sources[i])
					}
					if h := snapshot.Health; h.Successes != 0 || h.Failures != 0 || h.ConsecutiveFailures != 0 || !h.LastSuccess.IsZero() || !h.LastFailure.IsZero() || h.LatencyEWMA != 0 {
						t.Fatalf("local refusal changed health: %+v", h)
					}
				} else if snapshot.Health.Successes != 1 || snapshot.Health.Failures != 0 || d.Sources[i].Exchange.HTTPStatus != http.StatusOK || d.Sources[i].Exchange.Progress != rpc.ExchangeCompleted {
					t.Fatalf("valid source %d health/facts: %+v %+v", i, snapshot, d.Sources[i])
				}
			}
			for i := 1; i < len(tc.shape); i++ {
				want := rpc.VerdictSupported
				if tc.shape[i] == 'B' {
					want = rpc.VerdictDissented
				}
				if d.Sources[i].Relation != want {
					t.Fatalf("source %d candidate relation=%v, want %v", i, d.Sources[i].Relation, want)
				}
			}
			grouped := 0
			for _, group := range d.Adjudication.Candidates {
				grouped += len(group.Sources)
			}
			if grouped != tc.support+tc.reject {
				t.Fatalf("candidate groups lost observed membership: %+v", d.Adjudication)
			}
			if s := r.MemoryStatus(); s.InFlightLight != 0 || s.WaitingCalls != 0 {
				t.Fatalf("read leaked lane slot: %+v", s)
			}
		})
	}
}

func TestRuntimeResourceResultWireLimitIsNotLocalUnknown(t *testing.T) {
	// The transport ceiling is lower than the call's 64KiB cap. The same
	// oversized response is now a real wire fault, not a local resource vote.
	r, calls := runtimeResourceFleet(t, "L", 128, rpc.CorroborationForwarded)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	d, err := r.ReadStrict(ctx, rpc.Request{Method: methods.MethodChainID})
	if err == nil || errors.Is(err, rpc.ErrMemoryBudget) || d.Adjudication.Reason == rpc.ReasonResourceLimit || d.Status != rpc.Unknown || d.Value != nil || len(d.Sources) != 1 {
		t.Fatalf("wire failure became local uncertainty: %+v / %v", d, err)
	}
	source := d.Sources[0]
	if err := source.Answer.Validate(source.Exchange); err != nil {
		t.Fatalf("invalid source facts: %v / %+v", err, source)
	}
	cause := adjudication.SourceCause(source, false)
	var limit *transport.BodyLimitError
	if source.Exchange.Progress != rpc.ExchangeResponded || source.Exchange.HTTPStatus != http.StatusOK || !errors.Is(cause, transport.ErrBodyTooLarge) || errors.Is(cause, rpc.ErrMemoryBudget) || !errors.As(cause, &limit) || limit.Source != transport.WireLimit || limit.Limit != 128 {
		t.Fatalf("wire limit attribution: %+v / %v", source, cause)
	}
	if h := r.Sources()[0].Health; h.Successes != 0 || h.Failures != 1 || calls[0].Load() != 2 {
		t.Fatalf("wire fault health/retry: %+v requests=%d", h, calls[0].Load())
	}
	if s := r.MemoryStatus(); s.InFlightLight != 0 || s.WaitingCalls != 0 {
		t.Fatalf("wire failure leaked lane slot: %+v", s)
	}
}

func TestRuntimeResourceResultSingleLocalCap(t *testing.T) {
	// Identical oversized body to the wire-limit control, but the effective
	// ceiling now comes from the call reservation, so the provider is neutral.
	r, calls := runtimeResourceFleet(t, "L", 0, rpc.CorroborationForwarded)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	d, err := r.ReadStrict(ctx, rpc.Request{Method: methods.MethodChainID})
	var limit *transport.BodyLimitError
	if !errors.Is(err, rpc.ErrMemoryBudget) || !errors.Is(err, transport.ErrBodyTooLarge) || !errors.As(err, &limit) || limit.Source != transport.LocalMethodCap || limit.Limit != 64<<10 || errors.Is(err, pool.ErrAllSourcesDown) {
		t.Fatalf("single local cap lost actual resource cause: %+v / %v", d, err)
	}
	if d.Status != rpc.Unknown || d.Value != nil || d.Adjudication.Reason != rpc.ReasonResourceLimit || d.Adjudication.Basis != 1 || d.Adjudication.Required != 1 || len(d.Adjudication.Candidates) != 0 || len(d.Support) != 0 || len(d.Reject) != 0 || d.Prepared == nil || d.Prepared.Method != methods.MethodChainID || len(d.Sources) != 1 || len(d.Participants) != 1 {
		t.Fatalf("single local cap invented or lost facts: %+v", d)
	}
	source := d.Sources[0]
	cause := adjudication.SourceCause(source, false)
	if validateErr := source.Answer.Validate(source.Exchange); validateErr != nil {
		t.Fatalf("invalid source facts: %v / %+v", validateErr, source)
	}
	if !source.Attempted || source.Exchange.Progress != rpc.ExchangeResponded || source.Exchange.HTTPStatus != http.StatusOK || source.Answer.Kind != rpc.AnswerUnassessed || source.Answer.Interpretation.State != rpc.InterpretationUnassessed || source.Relation != rpc.VerdictUnusable || !errors.Is(cause, rpc.ErrMemoryBudget) || !errors.As(cause, &limit) || limit.Source != transport.LocalMethodCap {
		t.Fatalf("single local cap changed source facts: %+v / %v", source, cause)
	}
	snapshot := r.Sources()[0]
	if h := snapshot.Health; source.Source != snapshot.Source || d.Participants[0] != source.Source || calls[0].Load() != 2 || h.Successes != 0 || h.Failures != 0 || h.ConsecutiveFailures != 0 || !h.LastSuccess.IsZero() || !h.LastFailure.IsZero() || h.LatencyEWMA != 0 || h.LatencyP95 != 0 || h.LatencyP99 != 0 {
		t.Fatalf("local cap changed membership, retried or updated health: %+v requests=%d", snapshot, calls[0].Load())
	}
	if s := r.MemoryStatus(); s.InFlightLight != 0 || s.WaitingCalls != 0 {
		t.Fatalf("local cap leaked lane slot: %+v", s)
	}
}
