package read

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/internal/rpccall/methods"
	"github.com/codermaybe/ethguard/internal/rpccall/sourcecapture"
	"github.com/codermaybe/ethguard/internal/sources/pool"
	"github.com/codermaybe/ethguard/internal/sources/transport"
	nativehttp "github.com/codermaybe/ethguard/internal/sources/transport/http"
	"github.com/codermaybe/ethguard/observe"
	"github.com/codermaybe/ethguard/rpc"
	"github.com/codermaybe/ethguard/rpctest"
)

func TestAggregateWithLimitsPreservesGenericGuarantees(t *testing.T) {
	address := "0x" + strings.Repeat("1", 40)
	hash := "0x" + strings.Repeat("a", 64)
	for _, tc := range []struct {
		name, method string
		params       []any
		reply        string
		mode         rpc.CorroborationMode
		status       rpc.Status
		strictError  error
	}{
		{"deterministic singleton", methods.MethodGetCode, []any{address, map[string]any{"blockHash": hash, "requireCanonical": false}}, "0x0102", rpc.CorroborationMajority, rpc.Selected, rpc.ErrGuaranteeNotMet},
		{"forwarded", methods.MethodGetCode, []any{address, map[string]any{"blockHash": hash, "requireCanonical": false}}, "0x0102", rpc.CorroborationForwarded, rpc.Forwarded, nil},
		{"pending local", methods.MethodGetCode, []any{address, "pending"}, "0x0102", rpc.CorroborationMajority, rpc.Selected, nil},
		{"median", methods.MethodGasPrice, nil, "0x7", rpc.CorroborationMajority, rpc.Selected, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			node := rpctest.NewNode(1)
			t.Cleanup(node.Close)
			node.Return(tc.method, tc.reply)
			p := fixedPoolWith(t, 1, nil, pool.Member{Name: "generic", URL: node.URL(), Dialer: nativehttp.NewDialer()})
			plan, err := methods.PlanFor(tc.method)
			if err != nil {
				t.Fatal(err)
			}
			a := New(p, adjudication.Corroboration{Mode: tc.mode, Floor: 1}, WithPlans(map[string]adjudication.ReadPlan{tc.method: plan}))
			req := rpc.Request{Method: tc.method, Params: tc.params}
			ordinary, ordinaryErr := a.Aggregate(t.Context(), req)
			before := len(node.Calls())
			bounded, boundedErr := a.AggregateWithLimits(t.Context(), req, declaredReadLimits())
			if delta := len(node.Calls()) - before; delta != 1 {
				t.Fatalf("bounded generic made %d new requests", delta)
			}
			zero, zeroErr := a.AggregateWithLimits(t.Context(), req, ReceiveLimits{})
			if ordinaryErr != nil || boundedErr != nil || zeroErr != nil || ordinary.Status != tc.status || !reflect.DeepEqual(ordinary, bounded) || !reflect.DeepEqual(ordinary, zero) {
				t.Fatalf("generic guarantee changed: ordinary=%+v/%v bounded=%+v/%v zero=%+v/%v", ordinary, ordinaryErr, bounded, boundedErr, zero, zeroErr)
			}
			strict, strictErr := a.AggregateStrict(t.Context(), req, declaredReadLimits())
			if !errors.Is(strictErr, tc.strictError) || strict.Status != tc.status {
				t.Fatalf("strict comparison lost its distinct gate: %+v/%v want %v", strict, strictErr, tc.strictError)
			}
			if bounded.Prepared == nil || bounded.Reference != nil || bounded.Adjudication.Basis != 1 || bounded.Adjudication.Required != 1 || len(bounded.Sources) != 1 || len(bounded.Value) == 0 {
				t.Fatalf("generic evidence missing: %+v", bounded)
			}
		})
	}
}

type genericBoundedParam struct {
	t     *testing.T
	gate  *readProcessingGate
	calls int
	value string
}

func (p *genericBoundedParam) MarshalJSON() ([]byte, error) {
	p.calls++
	if p.gate != nil {
		select {
		case p.gate.permits <- struct{}{}:
			<-p.gate.permits
		default:
			p.t.Error("generic marshaler held D")
		}
	}
	return json.Marshal(p.value)
}

func TestAggregateWithLimitsRejectsBeforeFreezeAndNetwork(t *testing.T) {
	for _, kind := range []string{"collector", "request", "canceled", "identity", "capability"} {
		t.Run(kind, func(t *testing.T) {
			p, peer, dialer := receiveLimitsPool(t, 1)
			plan, err := methods.PlanFor(methods.MethodGetCode)
			if err != nil {
				t.Fatal(err)
			}
			param := &genericBoundedParam{t: t, value: "0x" + strings.Repeat("1", 40)}
			params := []any{param, "pending"}
			limits := declaredReadLimits()
			ctx := t.Context()
			capture := sourcecapture.NewControlledCollector(sourcecapture.Config{BudgetBytes: 4096}, true)
			want := error(rpc.ErrMemoryBudget)
			switch kind {
			case "collector":
				ctx, want = sourcecapture.WithCollector(ctx, capture), transport.ErrBoundedReadUnsupported
			case "request":
				params = []any{param, strings.Repeat("x", 8192)}
			case "canceled":
				var cancel context.CancelFunc
				ctx, cancel = context.WithCancel(ctx)
				cancel()
				want = context.Canceled
			case "identity":
				limits.IdentityResponseLimit, want = 0, rpc.ErrInvalidRequest
			case "capability":
				// Source capabilities were frozen when the pool was built; use a
				// fresh pool to expose the missing bounded-adapter declaration.
				dialer = &receiveLimitsDialer{peer: peer}
				p = fixedPoolWith(t, 1, []pool.PoolOption{pool.WithDialer(dialer)}, pool.Member{Name: "unsupported", URL: "http://unsupported.test"})
				want = transport.ErrBoundedReadUnsupported
			}
			d, err := New(p, adjudication.Corroboration{Floor: 1}, WithPlans(map[string]adjudication.ReadPlan{plan.Method: plan})).AggregateWithLimits(ctx, rpc.Request{Method: plan.Method, Params: params}, limits)
			if !errors.Is(err, want) || d.Status != rpc.Unknown || d.Prepared != nil || d.Reference != nil || param.calls != 0 || dialer.dials.Load() != 0 || len(peer.businessCaps) != 0 || capture.Snapshot().Bytes != 0 {
				t.Fatalf("preflight performed work: %+v/%v marshal=%d dials=%d", d, err, param.calls, dialer.dials.Load())
			}
		})
	}
}

func TestAggregateWithLimitsD1FreezeNetworkAndRecorder(t *testing.T) {
	gate := newReadProcessingGate()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	node := rpctest.NewNode(1)
	t.Cleanup(node.Close)
	node.Handle(methods.MethodGetCode, func(call rpctest.Call) (any, error) {
		release, err := gate.Acquire(call.Context)
		if err != nil {
			return nil, err
		}
		release()
		return "0x0102", nil
	})
	events := 0
	a, p := processingRead(t, node, methods.MethodGetCode, gate, WithRecorder(processingRecorder(func(event observe.DecisionEvent) {
		events++
		select {
		case gate.permits <- struct{}{}:
			<-gate.permits
		default:
			t.Error("generic recorder held D")
		}
		if event.Status != rpc.Selected.String() || event.Faults != 0 {
			t.Errorf("generic recorder changed guarantee: %+v", event)
		}
	})))
	param := &genericBoundedParam{t: t, gate: gate, value: "0x" + strings.Repeat("1", 40)}
	d, err := a.AggregateWithLimits(ctx, rpc.Request{Method: methods.MethodGetCode, Params: []any{param, "pending"}}, declaredReadLimits())
	if err != nil || d.Status != rpc.Selected || string(d.Value) != `"0x0102"` || param.calls != 1 || events != 1 || len(gate.permits) != 0 || p.VotingMembers()[0].Health().Successes != 1 {
		t.Fatalf("generic D1 execution: %+v/%v marshals=%d events=%d held=%d", d, err, param.calls, events, len(gate.permits))
	}
}

func TestAggregateWithLimitsPassesActualReceiveCeilings(t *testing.T) {
	p, peer, _ := receiveLimitsPool(t, 2)
	plan := receiveQuantityPlan(t)
	a := New(p, adjudication.Corroboration{Floor: 2}, WithPlans(map[string]adjudication.ReadPlan{plan.Method: plan}))
	limits := declaredReadLimits()
	limits.ResponseLimit, limits.IdentityResponseLimit = 777, 333
	d, err := a.AggregateWithLimits(t.Context(), rpc.Request{Method: plan.Method}, limits)
	if err != nil || d.Status != rpc.Corroborated || peer.legacyCalls.Load() != 0 || peer.legacyProbes.Load() != 0 || !reflect.DeepEqual(peer.businessCaps, []int64{777, 777}) || !reflect.DeepEqual(peer.identityCaps, []int64{333, 333}) {
		t.Fatalf("generic bypassed real ceilings: %+v/%v business=%v identity=%v", d, err, peer.businessCaps, peer.identityCaps)
	}
}
