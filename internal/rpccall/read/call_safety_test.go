package read

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/codermaybe/ethguard/internal/jsonsafe"
	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/internal/rpccall/methods"
	"github.com/codermaybe/ethguard/internal/sources/pool"
	nativehttp "github.com/codermaybe/ethguard/internal/sources/transport/http"
	"github.com/codermaybe/ethguard/rpc"
	"github.com/codermaybe/ethguard/rpctest"
)

// Saved evaluation releases the other HTTP responses after the first member
// has been admitted or rejected, including failures before method processing.
// Rejection evidence is therefore observed before a possible early majority.
type callSafetyResolver struct {
	adjudication.Resolver
	adjudication.ProcessedCallResolver
	adjudication.CorroboratingResolver
	adjudication.RPCErrorResolver
	first string
	ready chan struct{}
	once  sync.Once
}

func (r *callSafetyResolver) EvaluateCall(c adjudication.Corroboration, items []adjudication.CallObservation) (rpc.Decision, error) {
	for _, item := range items {
		if item.Source.Source.ID == r.first && item.Source.Answer.Interpretation.State != rpc.InterpretationUnassessed {
			r.once.Do(func() { close(r.ready) })
			break
		}
	}
	return r.ProcessedCallResolver.EvaluateCall(c, items)
}

func callSafetyAggregate(t *testing.T, handlers [3]rpctest.Handler) (rpc.Decision, rpc.SourceRef, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	spec, ok := methods.SpecFor(methods.MethodCall)
	if !ok {
		t.Fatal("missing registered eth_call")
	}
	plan, err := methods.CompilePlan(spec)
	if err != nil {
		t.Fatal(err)
	}
	// No anchor fixture is needed to test source answer admission itself.
	plan.Reference = adjudication.ReferenceSpec{}
	var members []pool.Member
	nodes := make(map[string]*rpctest.Node, 3)
	for i := range 3 {
		node := rpctest.NewNode(0)
		t.Cleanup(node.Close)
		nodes[node.URL()] = node
		members = append(members, pool.Member{Name: fmt.Sprintf("call-safety-%d", i), URL: node.URL()})
	}
	p := fixedPoolWith(t, 0, []pool.PoolOption{pool.WithDialer(nativehttp.NewDialer())}, members...)
	voters := p.VotingMembers()
	first := voters[0].Ref()
	resolver := &callSafetyResolver{
		Resolver: plan.Resolver, ProcessedCallResolver: plan.Resolver.(adjudication.ProcessedCallResolver),
		CorroboratingResolver: plan.Resolver.(adjudication.CorroboratingResolver),
		RPCErrorResolver:      plan.Resolver.(adjudication.RPCErrorResolver),
		first:                 first.ID, ready: make(chan struct{}),
	}
	plan.Resolver = resolver
	for i, voter := range voters {
		handler := handlers[i]
		if handler == nil {
			nodes[voter.URL()].FailHTTP(methods.MethodCall, 503)
			continue
		}
		nodes[voter.URL()].Handle(methods.MethodCall, func(call rpctest.Call) (any, error) {
			if i != 0 {
				select {
				case <-resolver.ready:
				case <-call.Context.Done():
					return nil, call.Context.Err()
				}
			}
			return handler(call)
		})
	}
	shared, err := adjudication.NewCorroboration(rpc.CorroborationMajority, 2)
	if err != nil {
		t.Fatal(err)
	}
	d, err := New(p, shared, WithPlans(map[string]adjudication.ReadPlan{methods.MethodCall: plan})).Aggregate(ctx,
		rpc.Request{Method: methods.MethodCall, Params: []any{map[string]any{}, "0x10"}})
	if ctx.Err() != nil {
		t.Fatalf("call safety fixture reached deadline: %v", ctx.Err())
	}
	return d, first, err
}

func callSafetyError(data string) rpctest.Handler {
	return func(rpctest.Call) (any, error) {
		return nil, rpctest.RPCErrorWithData(3, "execution reverted", json.RawMessage(data), data != "")
	}
}

func callSafetyRejected(t *testing.T, d rpc.Decision, bad rpc.SourceRef, kind rpc.AnswerKind, cause error) {
	t.Helper()
	if d.Adjudication.Basis != 3 || d.Adjudication.Required != 2 {
		t.Fatalf("changed fixed N/Q: %+v", d.Adjudication)
	}
	for _, supporter := range d.Support {
		if supporter.ID == bad.ID {
			t.Fatalf("malformed source contributed support: %+v", d)
		}
	}
	found := false
	for _, source := range d.Sources {
		if source.Source.ID != bad.ID {
			continue
		}
		found = true
		if source.Answer.Kind != kind || source.Relation != rpc.VerdictUnusable || source.Answer.Interpretation.State != rpc.InterpretationRejected {
			t.Fatalf("bad source facts = %+v", source)
		}
		if cause != nil && !errors.Is(source.Answer.Interpretation.Cause, cause) {
			t.Fatalf("bad source cause = %v, want %v", source.Answer.Interpretation.Cause, cause)
		}
		if kind == rpc.AnswerProtocolError {
			var protocol rpc.ProtocolError
			if !errors.As(source.Answer.Cause, &protocol) || protocol.ErrorCode() != 3 || protocol.Error() != "execution reverted" {
				t.Fatalf("protocol error facts changed: %+v", source.Answer)
			}
		}
	}
	if !found {
		t.Fatalf("rejected source missing: %+v", d.Sources)
	}
	if d.Extensions != nil {
		for _, field := range d.Extensions.Fields {
			for _, source := range field.Sources {
				if source.ID == bad.ID {
					t.Fatalf("malformed source contributed extension: %+v", field)
				}
			}
		}
	}
}

func TestCallSafetyRegisteredResultCannotVoteAsRevert(t *testing.T) {
	bad := rpctest.Value(json.RawMessage(`{"code":3,"message":"execution reverted","data":"0x1111","Data":"0xdeadbeef","badOnly":true}`))
	for _, tc := range []struct {
		name  string
		third rpctest.Handler
		want  error
	}{
		{name: "successful third source", third: rpctest.Value(json.RawMessage(`"0xbeef"`)), want: rpc.ErrConflict},
		{name: "unavailable third source", want: rpc.ErrInsufficientSupport},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d, first, err := callSafetyAggregate(t, [3]rpctest.Handler{bad, callSafetyError(""), tc.third})
			if !errors.Is(err, tc.want) || d.Status != rpc.Unknown {
				t.Fatalf("false revert quorum: status=%s value=%s support=%+v err=%v", d.Status, d.Value, d.Support, err)
			}
			callSafetyRejected(t, d, first, rpc.AnswerResult, nil)
		})
	}
	for _, tc := range []struct {
		name string
		good rpctest.Handler
		want string
	}{
		{name: "successful majority", good: rpctest.Value(json.RawMessage(`"0xbeef"`)), want: `"0xbeef"`},
		{name: "revert majority", good: callSafetyError(`"0xdead"`), want: `{"data":"0xdead"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d, first, err := callSafetyAggregate(t, [3]rpctest.Handler{bad, tc.good, tc.good})
			if err != nil || d.Status != rpc.Corroborated || len(d.Support) != 2 || string(d.Value) != tc.want {
				t.Fatalf("legal majority lost: status=%s value=%s support=%+v err=%v", d.Status, d.Value, d.Support, err)
			}
			callSafetyRejected(t, d, first, rpc.AnswerResult, nil)
		})
	}
}

func TestCallSafetyRegisteredUnsafeErrorDataCannotVote(t *testing.T) {
	var keys strings.Builder
	keys.WriteByte('{')
	for i := range jsonsafe.MaxObjectKeys + 1 {
		if i > 0 {
			keys.WriteByte(',')
		}
		fmt.Fprintf(&keys, `"k%d":0`, i)
	}
	keys.WriteByte('}')
	for _, tc := range []struct {
		name  string
		data  string
		cause error
	}{
		{name: "duplicate", data: `{"reason":1,"reason":2}`, cause: jsonsafe.ErrDuplicateKey},
		{name: "escaped duplicate", data: `{"reason":1,"reas\u006fn":2}`, cause: jsonsafe.ErrDuplicateKey},
		{name: "nesting", data: strings.Repeat("[", jsonsafe.MaxNestingDepth+1) + "0" + strings.Repeat("]", jsonsafe.MaxNestingDepth+1), cause: jsonsafe.ErrTooDeep},
		{name: "object keys", data: keys.String(), cause: jsonsafe.ErrTooManyKeys},
		{name: "document values", data: "[" + strings.Repeat("0,", jsonsafe.MaxValues) + "0]", cause: jsonsafe.ErrTooManyValues},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d, first, err := callSafetyAggregate(t, [3]rpctest.Handler{callSafetyError(tc.data), callSafetyError(""), rpctest.Value(json.RawMessage(`"0xbeef"`))})
			if !errors.Is(err, rpc.ErrConflict) || d.Status != rpc.Unknown {
				t.Fatalf("unsafe error formed revert quorum: status=%s value=%s err=%v", d.Status, d.Value, err)
			}
			callSafetyRejected(t, d, first, rpc.AnswerProtocolError, tc.cause)
		})
	}
}
