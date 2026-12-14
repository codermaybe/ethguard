package read

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/codermaybe/ethguard/internal/jsonsafe"
	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/internal/sources/pool"
	"github.com/codermaybe/ethguard/internal/sources/transport"
	"github.com/codermaybe/ethguard/rpc"
	"github.com/codermaybe/ethguard/rpctest"
)

func callResourceNormalizer(raw json.RawMessage) (string, error) {
	var value string
	if json.Unmarshal(raw, &value) == nil {
		return "ok|" + value, nil
	}
	var body map[string]json.RawMessage
	if err := json.Unmarshal(raw, &body); err != nil {
		return "", err
	}
	data, ok := body["data"]
	if !ok {
		return "reverted|missing", nil
	}
	key, err := rpc.CanonicalJSON(data)
	return "reverted|" + key, err
}

func callResourceProcessor(view jsonsafe.Value) (adjudication.ProcessedValue, error) {
	key, err := callResourceNormalizer(view.Raw())
	result := adjudication.ProcessedValue{Key: key}
	if err == nil && strings.HasPrefix(key, "ok|") {
		result.Canonical = bytes.Clone(view.Raw())
	}
	return result, err
}

func callResourceResponse(data string, index int) rpc.Response {
	return rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeCompleted, HTTPStatus: 200}, Answer: rpc.ProtocolAnswer(rpctest.RPCErrorWithData(3, fmt.Sprintf("source-%d", index), json.RawMessage(data), data != ""))}
}

func callResourceFixture(t *testing.T, pattern string) (*Aggregator, *invocationState) {
	t.Helper()
	sources := namedSources(t, "a", "b", "c", "d", "e")
	snap := adjudication.Corroboration{Floor: 2}
	engine := adjudication.NewCheckedCallEngine(callResourceProcessor)
	plan := &adjudication.ReadPlan{Method: "m", Engine: engine}
	state := &invocationState{ctx: t.Context(), plan: plan, engine: engine, snap: snap, preparedMethod: "m", invocation: beginInvocation(snap, sources, nil, false)}
	for i, kind := range pattern {
		response := callResourceResponse(`"0xaa"`, i)
		switch kind {
		case '-':
			response = callResourceResponse("", i)
		case 'L':
			response = rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeResponded, HTTPStatus: 200, Cause: &transport.BodyLimitError{Limit: 64, Source: transport.LocalMethodCap}}}
		case 'U':
			response = rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeStarted, Cause: errors.New("upstream failed")}}
		}
		state.slots = append(state.slots, memberSlot{Emission: pool.Emission{Src: sources[i], Attempted: true, Response: response, Evidence: json.RawMessage(fmt.Sprintf(`"from-%d"`, i))}})
	}
	return New(nil, snap), state
}

// Pending members have no delivered response or processed method facts.
func pendingCallResourceResponses(state *invocationState) []rpc.Response {
	responses := make([]rpc.Response, len(state.slots))
	for i := range state.slots {
		responses[i] = state.slots[i].Response
		state.slots[i].Response = rpc.Response{}
		state.slots[i].Attempted = false
	}
	return responses
}

func deliverCallResourceSlot(a *Aggregator, state *invocationState, responses []rpc.Response, i int) {
	state.slots[i].Response = responses[i]
	state.slots[i].Attempted = true
	a.admitSlot(state, i)
}

func TestCallResourceEarlyStopWaitsForDataAndPendingRepresentative(t *testing.T) {
	t.Run("execution quorum alone", func(t *testing.T) {
		a, state := callResourceFixture(t, "xx-UL")
		responses := pendingCallResourceResponses(state)
		for _, i := range []int{0, 1, 2} {
			deliverCallResourceSlot(a, state, responses, i)
		}
		evaluated, evaluationErr := state.engine.Evaluate(&state.snap, state.slotObservations())
		if evaluationErr != nil || len(evaluated.Dimensions) != 2 || !evaluated.Dimensions[0].Returned || evaluated.Dimensions[1].Returned {
			t.Fatalf("pending facts obscured the data stability check: %+v %v", evaluated, evaluationErr)
		}
		if state.canStop() {
			t.Fatal("execution quorum triggered completion before protected data stabilized")
		}
		deliverCallResourceSlot(a, state, responses, 3)
		deliverCallResourceSlot(a, state, responses, 4)
		if state.canStop() {
			t.Fatal("resource-unknown data triggered successful early completion")
		}
		d, err := state.resolveValue()
		if !errors.Is(err, rpc.ErrMemoryBudget) || d.Status != rpc.Unknown || d.Value != nil || len(d.Dimensions) != 2 || !d.Dimensions[0].Returned || d.Dimensions[1].Returned {
			t.Fatalf("resource data projection: %+v %v", d, err)
		}
	})
	for _, predecessor := range []string{"L", "U", "x"} {
		t.Run("representative-"+predecessor, func(t *testing.T) {
			a, state := callResourceFixture(t, "-"+predecessor+"xxx")
			responses := pendingCallResourceResponses(state)
			for _, i := range []int{0, 2, 3, 4} {
				deliverCallResourceSlot(a, state, responses, i)
			}
			evaluated, evaluationErr := state.engine.Evaluate(&state.snap, state.slotObservations())
			if evaluationErr != nil || len(evaluated.Dimensions) != 2 || !evaluated.Dimensions[1].Returned || evaluated.Representative != state.slots[2].Src.Ref() {
				t.Fatalf("pending facts obscured representative stability: %+v %v", evaluated, evaluationErr)
			}
			if state.canStop() {
				t.Fatal("pending predecessor could still replace the data representative")
			}
			deliverCallResourceSlot(a, state, responses, 1)
			if !state.canStop() {
				t.Fatal("completed predecessor continued blocking stable data")
			}
			d, err := state.resolveValue()
			rep := 2
			if predecessor == "x" {
				rep = 1
			}
			if err != nil || d.Status != rpc.Corroborated || d.Representative != state.slots[rep].Src.Ref() || string(d.Value) != `{"data":"0xaa"}` || string(d.Provenance) != fmt.Sprintf(`"from-%d"`, rep) || d.Revert == nil || d.Revert.Message != fmt.Sprintf("source-%d", rep) {
				t.Fatalf("representative material changed: %+v %v", d, err)
			}
		})
	}
}

// Use a real stream to prove that a local cap response arriving after the
// observation cutoff only participates in cleanup, never in the saved votes.
func TestCallResourceLateLocalDoesNotReopenFrozenDecision(t *testing.T) {
	lateStarted := make(chan struct{})
	allStarted := make(chan struct{})
	var entered atomic.Int32
	var joined atomic.Bool
	var normalized atomic.Int32
	dialer := slotScriptDialer{}
	members := make([]pool.Member, 5)
	for i := range members {
		name := fmt.Sprintf("call-%d", i)
		url := "http://" + name + ".test"
		members[i] = pool.Member{Name: name, URL: url}
		dialer[url] = func(ctx context.Context, method string) rpc.Response {
			if method != "m" {
				return slotResult(`"0x1"`)
			}
			if entered.Add(1) == 5 {
				close(allStarted)
			}
			select {
			case <-allStarted:
			case <-ctx.Done():
				return rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeStarted, Cause: ctx.Err()}}
			}
			if i == 4 {
				close(lateStarted)
				<-ctx.Done()
				joined.Store(true)
				return rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeResponded, HTTPStatus: 200, Cause: &transport.BodyLimitError{Limit: 64, Source: transport.LocalMethodCap}}}
			}
			select {
			case <-lateStarted:
			case <-ctx.Done():
			}
			if i == 3 {
				<-ctx.Done()
				return callResourceResponse(`"0xbb"`, i)
			}
			return callResourceResponse(`"0xaa"`, i)
		}
	}
	p := fixedPoolWith(t, 1, []pool.PoolOption{pool.WithDialer(dialer)}, members...)
	resolver := adjudication.NewCheckedCallEngine(func(view jsonsafe.Value) (adjudication.ProcessedValue, error) {
		normalized.Add(1)
		return callResourceProcessor(view)
	})
	plan := adjudication.ReadPlan{Method: "m", Workload: adjudication.WorkloadSmall, Engine: resolver}
	a := New(p, adjudication.Corroboration{Floor: 2}, WithPlans(map[string]adjudication.ReadPlan{"m": plan}))
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	d, err := a.Aggregate(ctx, rpc.Request{Method: "m"}, TestReceiveLimits())
	if err != nil || ctx.Err() != nil || !joined.Load() || normalized.Load() != 3 || d.Status != rpc.Corroborated || string(d.Value) != `{"data":"0xaa"}` || len(d.Support) != 3 || len(d.Dimensions) != 2 || !d.Dimensions[1].Returned {
		t.Fatalf("late response reopened decision: %+v %v normalize=%d joined=%t", d, err, normalized.Load(), joined.Load())
	}
	for _, source := range d.Sources {
		if strings.HasSuffix(source.Source.Name, "-3") || strings.HasSuffix(source.Source.Name, "-4") {
			if source.Answer.Kind != rpc.AnswerUnassessed || !errors.Is(source.Exchange.Cause, rpc.ErrDecisionComplete) || adjudication.SourceResourceCause(source) != nil {
				t.Fatalf("late facts entered frozen votes: %+v", source)
			}
		}
	}
}
