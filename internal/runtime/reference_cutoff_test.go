package runtime

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/internal/rpccall/read"
	"github.com/codermaybe/ethguard/internal/sources/pool"
	"github.com/codermaybe/ethguard/internal/sources/transport"
	nativehttp "github.com/codermaybe/ethguard/internal/sources/transport/http"
	"github.com/codermaybe/ethguard/observe"
	"github.com/codermaybe/ethguard/rpc"
	"github.com/codermaybe/ethguard/rpctest"
)

// Err is queried by collectCommon after consuming ready emissions. Observing
// deferred health here signals actual admission, not merely an HTTP response.
// The observer never changes Err or the collector's cancellation decision.
type admissionSignalContext struct {
	context.Context
	admitted func() bool
	once     sync.Once
	ready    chan struct{}
}

func (c *admissionSignalContext) Err() error {
	if c.admitted() {
		c.once.Do(func() { close(c.ready) })
	}
	return c.Context.Err()
}

func TestReferenceCancellationAfterAdmittedTip(t *testing.T) {
	raw, hash := equivHeader(t, 100, "0x1")
	for _, malformed := range []bool{false, true} {
		t.Run(fmt.Sprintf("malformed=%v", malformed), func(t *testing.T) {
			ready := make(chan struct{})
			var entered atomic.Int32
			nodes := equivFleet(t)
			for i, node := range nodes {
				node.Handle("eth_getBlockByNumber", func(call rpctest.Call) (any, error) {
					if entered.Add(1) == 3 {
						close(ready)
					}
					select {
					case <-ready:
					case <-call.Context.Done():
						return nil, call.Context.Err()
					}
					if i == 0 {
						return raw, nil
					}
					if malformed && i == 1 {
						return json.RawMessage(`{"duplicate":1,"duplicate":2}`), nil
					}
					<-call.Context.Done()
					return nil, call.Context.Err()
				})
			}
			p := equivPool(t, nodes)
			members := p.VotingMembers()
			base, cancel := context.WithCancelCause(t.Context())
			defer cancel(nil)
			ctx := &admissionSignalContext{Context: base, ready: make(chan struct{}), admitted: func() bool {
				return members[0].Health().Successes == 1 && (!malformed || members[1].Health().Failures == 1)
			}}
			cause := errors.New("reference caller stopped")
			go func() {
				select {
				case <-ctx.ready:
					cancel(cause)
				case <-base.Done():
				}
			}()
			recorder := &cutoffRecorder{}
			e := NewStrictHeadEstablishment(p, recorder, 0)
			rule := adjudication.Corroboration{Floor: 2}
			common := e.collectCommon(ctx, members, rule, "latest")
			if !errors.Is(common.err, context.Canceled) || !errors.Is(common.err, cause) || common.found || len(common.tips) != 1 || common.tips[members[0].ID()].Hash != hash {
				t.Fatalf("canceled collection lost admitted tip: %+v", common)
			}
			round, err := e.finishCommon(read.FreezeBasis(members, rule), "latest", adjudication.ReferencePurposeBusiness, common, time.Now())
			ref := round.reference
			if !errors.Is(err, context.Canceled) || !errors.Is(err, cause) || errors.Is(err, rpc.ErrInsufficientSupport) || ref.Status != rpc.Unknown || ref.Hash != "" || ref.Adjudication.Reason != rpc.ReasonUnassessed || len(ref.Participants) != 3 || len(ref.Sources) != 3 || len(ref.CollectionFaults) != 1 || !errors.Is(ref.CollectionFaults[0], cause) {
				t.Fatalf("canceled round was adjudicated or lost evidence: %+v / %v", ref, err)
			}
			if ref.Sources[0].Answer.Interpretation.State != rpc.InterpretationValidated || !bytes.Equal(round.emissions[0].Response.Answer.Result, raw) {
				t.Fatalf("admitted source changed: %+v", round)
			}
			if malformed && !errors.Is(ref.Sources[1].Answer.Interpretation.Cause, rpc.ErrMalformedResponse) {
				t.Fatalf("malformed minority lost: %+v", ref.Sources[1])
			}
			for i, member := range members {
				h := member.Health()
				wantSuccess, wantFailure := uint64(0), uint64(0)
				if i == 0 {
					wantSuccess = 1
				}
				if malformed && i == 1 {
					wantFailure = 1
				}
				if h.Successes != wantSuccess || h.Failures != wantFailure || h.RequestInFlight != 0 {
					t.Fatalf("source %d health not settled once: %+v", i, h)
				}
				assertReferenceCallCount(t, nodes[i], "eth_getBlockByNumber", 1)
			}
			if len(recorder.events) != 1 || recorder.events[0].Status != "failed" || len(recorder.events[0].Attempts) != 3 {
				t.Fatalf("round events: %+v", recorder.events)
			}
		})
	}
}

// The fan-out's local deadline can expire without canceling the invoking call.
// Its completed valid tips still undergo the normal fixed-basis adjudication.
func TestReferenceSourceDeadlineIsNotCallCancellation(t *testing.T) {
	raw, _ := equivHeader(t, 100, "0x1")
	entered := make(chan struct{})
	nodes := equivFleet(t)
	for _, node := range nodes[:2] {
		node.Handle("eth_getBlockByNumber", func(call rpctest.Call) (any, error) {
			select {
			case <-entered:
				return raw, nil
			case <-call.Context.Done():
				return nil, call.Context.Err()
			}
		})
	}
	nodes[2].Handle("eth_getBlockByNumber", func(call rpctest.Call) (any, error) {
		close(entered)
		<-call.Context.Done()
		return nil, call.Context.Err()
	})
	p := equivPool(t, nodes)
	recorder := &cutoffRecorder{}
	e := NewStrictHeadEstablishment(p, recorder, 100*time.Millisecond)
	round, err := e.establish(t.Context(), p.VotingMembers(), read.FreezeBasis(p.VotingMembers(), adjudication.Corroboration{Floor: 3}), "latest", adjudication.ReferencePurposeBusiness)
	ref := round.reference
	if !errors.Is(err, rpc.ErrInsufficientSupport) || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || t.Context().Err() != nil || ref.Status != rpc.Unknown || len(ref.Support) != 2 || ref.Adjudication.Required != 3 || len(ref.CollectionFaults) != 0 || !errors.Is(ref.Sources[2].Exchange.Cause, context.DeadlineExceeded) {
		t.Fatalf("source deadline became call cancellation: %+v / %v", ref, err)
	}
	if len(recorder.events) != 1 || recorder.events[0].Status != "failed" {
		t.Fatalf("events: %+v", recorder.events)
	}
	for i, member := range p.VotingMembers() {
		if h := member.Health(); h.RequestInFlight != 0 {
			t.Fatalf("source %d not joined: %+v", i, h)
		}
		assertReferenceCallCount(t, nodes[i], "eth_getBlockByNumber", 1)
	}
}

type cutoffRecorder struct{ events []observe.DecisionEvent }

func (r *cutoffRecorder) RecordDecision(event observe.DecisionEvent) {
	r.events = append(r.events, event)
}

// Holding the canceled transport return keeps stream.Close in its join. Its
// cancellation signal proves the collector already chose a complete reference.
type cleanupCutoffDialer struct {
	transport.Dialer
	blocked string
	joining chan struct{}
	release chan struct{}
}

func (d *cleanupCutoffDialer) DialContext(ctx context.Context, endpoint string) (transport.Transport, error) {
	conn, err := d.Dialer.DialContext(ctx, endpoint)
	if err != nil {
		return nil, err
	}
	if endpoint != d.blocked {
		return conn, nil
	}
	return &cleanupCutoffTransport{Transport: conn, owner: d}, nil
}

type cleanupCutoffTransport struct {
	transport.Transport
	owner *cleanupCutoffDialer
}

func (c *cleanupCutoffTransport) Call(ctx context.Context, method string, params ...any) rpc.Response {
	response := c.Transport.Call(ctx, method, params...)
	if method == "eth_getBlockByNumber" {
		close(c.owner.joining)
		<-c.owner.release
	}
	return response
}

func TestReferenceCancellationDuringCleanupKeepsCompletedRound(t *testing.T) {
	raw, hash := equivHeader(t, 100, "0x1")
	entered := make(chan struct{})
	nodes := equivFleet(t)
	for _, node := range nodes[:2] {
		node.Handle("eth_getBlockByNumber", func(call rpctest.Call) (any, error) {
			select {
			case <-entered:
				return raw, nil
			case <-call.Context.Done():
				return nil, call.Context.Err()
			}
		})
	}
	nodes[2].Handle("eth_getBlockByNumber", func(call rpctest.Call) (any, error) {
		close(entered)
		<-call.Context.Done()
		return nil, call.Context.Err()
	})
	d := &cleanupCutoffDialer{Dialer: nativehttp.NewDialer(), blocked: nodes[2].URL(), joining: make(chan struct{}), release: make(chan struct{})}
	members := make([]pool.Member, 3)
	for i, node := range nodes {
		members[i] = pool.Member{Name: fmt.Sprintf("node-%d", i), URL: node.URL()}
	}
	p, err := pool.NewWithMembers(0, members, pool.WithDialer(d))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Close)
	ctx, cancel := context.WithCancelCause(t.Context())
	defer cancel(nil)
	cause := errors.New("caller canceled during join")
	go func() {
		select {
		case <-d.joining:
			cancel(cause)
			close(d.release)
		case <-ctx.Done():
			close(d.release)
		}
	}()
	recorder := &cutoffRecorder{}
	e := NewStrictHeadEstablishment(p, recorder, 0)
	round, err := e.establish(ctx, p.VotingMembers(), read.FreezeBasis(p.VotingMembers(), adjudication.Corroboration{Floor: 2}), "latest", adjudication.ReferencePurposeBusiness)
	ref := round.reference
	if err != nil || ctx.Err() == nil || ref.Status != rpc.Corroborated || ref.Hash != hash || len(ref.Support) != 2 || len(ref.Paths) != 2 || len(ref.CollectionFaults) != 0 || !errors.Is(ref.Sources[2].Exchange.Cause, rpc.ErrDecisionComplete) {
		t.Fatalf("cleanup cancellation revised completed reference: %+v / %v", ref, err)
	}
	if len(recorder.events) != 1 || recorder.events[0].Status != "corroborated" {
		t.Fatalf("events: %+v", recorder.events)
	}
	for i, member := range p.VotingMembers() {
		h := member.Health()
		want := uint64(1)
		if i == 2 {
			want = 0
		}
		if h.Successes != want || h.Failures != 0 || h.RequestInFlight != 0 {
			t.Fatalf("source %d health: %+v", i, h)
		}
		assertReferenceCallCount(t, nodes[i], "eth_getBlockByNumber", 1)
	}
}
