package runtime

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/internal/rpccall/read"
	"github.com/codermaybe/ethguard/internal/rpccall/sourcecapture"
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

func TestReferenceInternalDeadlineCauseWithLiveOwnerIsNotCutoff(t *testing.T) {
	members := equivPool(t, equivFleet(t)).VotingMembers()
	internal := errors.Join(context.DeadlineExceeded, rpc.ErrInvalidResponseState)
	emissions := make([]pool.Emission, len(members))
	for i, member := range members {
		emissions[i] = pool.Emission{Src: member}
	}
	emissions[0].Attempted = true
	emissions[0].Response = rpc.Response{
		Exchange: rpc.Exchange{Progress: rpc.ExchangeStarted, Cause: context.DeadlineExceeded},
		Answer:   rpc.Answer{Kind: rpc.AnswerResult, Result: []byte(`{}`)},
	}
	common := commonHeadRound{emissions: emissions, err: internal}
	recorder := &cutoffRecorder{}
	e := NewStrictHeadEstablishment(nil, recorder, 0)
	round, err := e.finishCommon(context.Background(), read.FreezeBasis(members, adjudication.Corroboration{Floor: 2}), "latest", adjudication.ReferencePurposeBusiness, common, time.Now())
	ref := round.reference
	if !errors.Is(err, context.DeadlineExceeded) || !errors.Is(err, rpc.ErrInvalidResponseState) || ref.Adjudication.Reason != rpc.ReasonInternalFailure || len(ref.CollectionFaults) != 0 {
		t.Fatalf("internal deadline cause was promoted to caller cutoff: %+v / %v", ref, err)
	}
	internalFaults := 0
	for _, fault := range ref.Faults {
		if errors.Is(fault, rpc.ErrInvalidResponseState) {
			internalFaults++
		}
	}
	if internalFaults != 1 || len(recorder.events) != 1 {
		t.Fatalf("internal diagnostic was not retained exactly once: %+v / %+v", ref.Faults, recorder.events)
	}
}

func TestReferenceJoinedCallerCutoffKeepsInternalDiagnostic(t *testing.T) {
	members := equivPool(t, equivFleet(t)).VotingMembers()
	cause := errors.Join(context.Canceled, rpc.ErrInvalidResponseState)
	ownerCtx, cancel := context.WithCancelCause(context.Background())
	cancel(cause)
	emissions := make([]pool.Emission, len(members))
	for i, member := range members {
		emissions[i] = pool.Emission{Src: member}
	}
	common := commonHeadRound{emissions: emissions, err: errors.Join(context.Canceled, rpc.ErrInvalidResponseState)}
	recorder := &cutoffRecorder{}
	e := NewStrictHeadEstablishment(nil, recorder, 0)
	round, err := e.finishCommon(ownerCtx, read.FreezeBasis(members, adjudication.Corroboration{Floor: 2}), "latest", adjudication.ReferencePurposeBusiness, common, time.Now())
	ref := round.reference
	if !errors.Is(err, context.Canceled) || !errors.Is(err, rpc.ErrInvalidResponseState) || ref.Adjudication.Reason != rpc.ReasonUnassessed || len(ref.CollectionFaults) != 1 || !errors.Is(ref.CollectionFaults[0], context.Canceled) || !errors.Is(ref.CollectionFaults[0], rpc.ErrInvalidResponseState) {
		t.Fatalf("joined cutoff did not project both facts: %+v / %v", ref, err)
	}
	if len(ref.Faults) != 2 || !strings.HasPrefix(ref.Faults[0].Error(), "reference internal failure:") || !strings.HasPrefix(ref.Faults[1].Error(), "collect:") || len(recorder.events) != 1 || recorder.events[0].Faults != len(ref.Faults) {
		t.Fatalf("joined cutoff diagnostics were lost or duplicated: %+v / %+v", ref.Faults, recorder.events)
	}
}

func TestReferenceCancellationAfterRecordedParentRefusal(t *testing.T) {
	cause := errors.New("reference caller stopped after parent refusal")
	members := equivPool(t, equivFleet(t)).VotingMembers()
	refusal := &transport.BodyLimitError{Limit: 64, Source: transport.LocalMethodCap}
	emissions := make([]pool.Emission, len(members))
	for i, member := range members {
		emissions[i] = pool.Emission{Src: member}
	}
	common := commonHeadRound{
		emissions: emissions, err: errors.Join(context.Canceled, cause),
		parentResource: refusal,
		parentFaults:   []rpc.SourceFault{{Source: members[0].Ref(), Err: refusal}},
	}
	if common.parentResource == nil {
		t.Fatal("parent refusal was not recorded before caller cancellation")
	}
	ownerCtx, cancel := context.WithCancelCause(context.Background())
	cancel(cause)
	recorder := &cutoffRecorder{}
	e := NewStrictHeadEstablishment(nil, recorder, 0)
	round, err := e.finishCommon(ownerCtx, read.FreezeBasis(members, adjudication.Corroboration{Floor: 2}), "latest", adjudication.ReferencePurposeBusiness, common, time.Now())
	ref := round.reference
	if !errors.Is(err, context.Canceled) || !errors.Is(err, cause) || ref.Adjudication.Reason != rpc.ReasonUnassessed || len(ref.CollectionFaults) != 1 || !errors.Is(ref.CollectionFaults[0], cause) {
		t.Fatalf("caller cutoff was replaced by parent refusal: %+v / %v", ref, err)
	}
	if len(ref.SourceFaults) != 1 || ref.SourceFaults[0].Source.ID != members[0].ID() || !errors.Is(ref.SourceFaults[0].Err, refusal) {
		t.Fatalf("parent supplier fact was lost: %+v", ref.SourceFaults)
	}
	if len(recorder.events) != 1 {
		t.Fatalf("round record: %+v", recorder.events)
	}
}

func TestReferenceCancellationAfterRecordedParentInternal(t *testing.T) {
	cause := errors.New("reference caller stopped after parent integrity failure")
	members := equivPool(t, equivFleet(t)).VotingMembers()
	internal := errors.Join(rpc.ErrInvalidResponseState, referenceProtocolCause{code: -32000})
	emissions := make([]pool.Emission, len(members))
	for i, member := range members {
		emissions[i] = pool.Emission{Src: member}
	}
	common := commonHeadRound{
		emissions:      emissions,
		err:            errors.Join(context.Canceled, cause),
		parentInternal: internal,
		parentFaults:   []rpc.SourceFault{{Source: members[0].Ref(), Err: internal}},
	}
	ownerCtx, cancel := context.WithCancelCause(context.Background())
	cancel(cause)
	recorder := &cutoffRecorder{}
	e := NewStrictHeadEstablishment(nil, recorder, 0)
	round, err := e.finishCommon(ownerCtx, read.FreezeBasis(members, adjudication.Corroboration{Floor: 2}), "latest", adjudication.ReferencePurposeBusiness, common, time.Now())
	ref := round.reference
	if !errors.Is(err, context.Canceled) || !errors.Is(err, cause) || errors.Is(err, internal) {
		t.Fatalf("recorded parent failure replaced caller cutoff: %+v / %v", ref, err)
	}
	if ref.Status != rpc.Unknown || ref.Adjudication.Reason != rpc.ReasonUnassessed || len(ref.CollectionFaults) != 1 || !errors.Is(ref.CollectionFaults[0], cause) {
		t.Fatalf("caller cutoff did not own the reference result: %+v", ref)
	}
	if len(ref.SourceFaults) != 0 {
		t.Fatalf("internal parent failure blamed its supplier: %+v", ref.SourceFaults)
	}
	internalFaults, cutoffFaults := 0, 0
	for _, fault := range ref.Faults {
		if errors.Is(fault, rpc.ErrInvalidResponseState) {
			internalFaults++
		}
		if errors.Is(fault, cause) {
			cutoffFaults++
		}
	}
	if internalFaults != 1 || cutoffFaults != 1 {
		t.Fatalf("cutoff projection lost or duplicated accepted facts: %+v", ref.Faults)
	}
	if len(recorder.events) != 1 || recorder.events[0].Faults != len(ref.Faults) {
		t.Fatalf("cutoff event disagrees with reference evidence: %+v", recorder.events)
	}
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
			round, err := e.finishCommon(ctx, read.FreezeBasis(members, rule), "latest", adjudication.ReferencePurposeBusiness, common, time.Now())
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
	method  string
	hold    func(context.Context)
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
	if method == c.owner.method {
		c.owner.hold(ctx)
	}
	return response
}

func cutoffPool(t *testing.T, nodes []*rpctest.Node, d *cleanupCutoffDialer) *pool.Pool {
	t.Helper()
	members := make([]pool.Member, len(nodes))
	for i, node := range nodes {
		members[i] = pool.Member{Name: fmt.Sprintf("node-%d", i), URL: node.URL()}
	}
	p, err := pool.NewWithMembers(0, members, pool.WithDialer(d))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Close)
	return p
}

func TestReferenceCleanupFreezesVotesAndPaths(t *testing.T) {
	head, hash := equivHeader(t, 100, "0x1")
	other, _ := equivHeader(t, 100, "0x2")
	middle, middleHash := equivHeader(t, 101, hash)
	child, _ := equivHeader(t, 102, middleHash)
	for _, tc := range []struct {
		name   string
		late   json.RawMessage
		parent bool
		fault  bool
	}{
		{name: "same", late: head},
		{name: "different", late: other},
		{name: "malformed", late: json.RawMessage(`{"duplicate":1,"duplicate":2}`)},
		{name: "internal", late: head, fault: true},
		{name: "parent", late: middle, parent: true},
		{name: "parent-failure", late: middle, parent: true, fault: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			held := make(chan struct{})
			wait := func(call rpctest.Call) (any, error) {
				select {
				case <-held:
					return head, nil
				case <-call.Context.Done():
					return nil, call.Context.Err()
				}
			}
			nodes := equivFleet(t, wait, wait, rpctest.Value(tc.late))
			d := &cleanupCutoffDialer{Dialer: nativehttp.NewDialer(), blocked: nodes[2].URL(), method: "eth_getBlockByNumber", hold: func(ctx context.Context) {
				close(held)
				<-ctx.Done()
			}}
			if tc.parent {
				// The child lacks a path until its missing parent is supplied.
				// Release the second matching head while that supply is in flight.
				nodes[1].ReturnRaw("eth_getBlockByNumber", head)
				nodes[2].ReturnRaw("eth_getBlockByNumber", child)
				d.method = "eth_getBlockByHash"
				for _, node := range nodes[:2] {
					node.Handle(d.method, func(rpctest.Call) (any, error) { return nil, rpctest.RPCError(-32000, "missing parent") })
				}
				nodes[2].ReturnRaw(d.method, tc.late)
				if tc.fault {
					d.Dialer = referenceContractFaultDialer{Dialer: d.Dialer, method: d.method}
				}
			}
			if tc.fault && !tc.parent {
				d.Dialer = referenceContractFaultDialer{Dialer: d.Dialer, method: d.method, endpoint: d.blocked}
			}
			p := cutoffPool(t, nodes, d)
			capture := sourcecapture.New(sourcecapture.Config{BudgetBytes: 1 << 20})
			ctx := sourcecapture.WithCapture(t.Context(), capture)
			recorder := &cutoffRecorder{}
			stage := NewReferenceStage(ReferenceStageConfig{Pool: p, Recorder: recorder})
			basis := read.FreezeBasis(p.VotingMembers(), adjudication.Corroboration{Floor: 2})
			ref, err := stage.establish(ctx, basis, rpc.ReferenceRequest{Kind: rpc.ReferenceLatest}, adjudication.ReferencePurposeBusiness)
			wantFaults := 0
			if tc.fault && !tc.parent {
				wantFaults = 1
			}
			if err != nil || ref.Status != rpc.Corroborated || ref.Hash != hash || len(ref.Support) != 2 || len(ref.Paths) != 2 || len(ref.Reject) != 0 || len(ref.Adjudication.Candidates) != 1 || len(ref.Faults) != wantFaults {
				t.Fatalf("cleanup changed reference: %+v / %v", ref, err)
			}
			if tc.fault && !tc.parent && (len(ref.SourceFaults) != 0 || len(ref.Faults) != 1 || !errors.Is(ref.Faults[0], rpc.ErrInvalidOutcome)) {
				t.Fatalf("late internal fault was attributed to a provider or lost: %+v", ref)
			}
			if len(recorder.events) != 1 || recorder.events[0].Status != "corroborated" || len(recorder.events[0].Attempts) != 3 {
				t.Fatalf("round events: %+v", recorder.events)
			}
			third := ref.Sources[2]
			if tc.parent {
				if third.Relation != rpc.VerdictExcluded {
					t.Fatalf("late parent extended child path: %+v", third)
				}
			} else if tc.fault && (third.Relation != rpc.VerdictUnusable || third.Answer.Interpretation.State != rpc.InterpretationUnassessed || !errors.Is(third.Exchange.Cause, rpc.ErrInvalidOutcome)) {
				t.Fatalf("late internal response was judged or lost its cause: %+v", third)
			} else if !tc.fault && (third.Relation != rpc.VerdictUnassessed || third.Answer.Interpretation.State != rpc.InterpretationUnassessed || third.Exchange.Progress != rpc.ExchangeCompleted || third.Answer.Kind != rpc.AnswerResult) {
				t.Fatalf("late head was judged or lost its answer: %+v", third)
			}
			seen := 0
			for _, entry := range capture.Snapshot().Raw {
				if entry.Source == third.Source && (tc.parent && entry.Stage == "dependency" || !tc.parent && entry.Stage == "response") {
					seen++
					if tc.fault && entry.Error != rpc.ErrInvalidOutcome.Error() || !tc.fault && !bytes.Equal(entry.Value, tc.late) {
						t.Fatalf("lost late material: %+v", entry)
					}
				}
			}
			if seen != 1 {
				t.Fatalf("late material recorded %d times", seen)
			}
			for i, member := range p.VotingMembers() {
				assertReferenceCallCount(t, nodes[i], "eth_getBlockByNumber", 1)
				wantSuccess := uint64(1)
				if tc.fault && !tc.parent && i == 2 {
					wantSuccess = 0
				}
				if h := member.Health(); h.Successes != wantSuccess || h.Failures != 0 || h.RequestInFlight != 0 {
					t.Fatalf("source %d health: %+v", i, h)
				}
			}
		})
	}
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
	ctx, cancel := context.WithCancelCause(t.Context())
	defer cancel(nil)
	cause := errors.New("caller canceled during join")
	p := cutoffPool(t, nodes, &cleanupCutoffDialer{Dialer: nativehttp.NewDialer(), blocked: nodes[2].URL(), method: "eth_getBlockByNumber", hold: func(context.Context) {
		cancel(cause)
	}})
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
