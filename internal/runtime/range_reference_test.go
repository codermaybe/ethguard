package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/codermaybe/ethguard/internal/rpccall/methods"
	"github.com/codermaybe/ethguard/observe"
	"github.com/codermaybe/ethguard/rpc"
	"github.com/codermaybe/ethguard/rpctest"
)

func TestMixedLogRangeFreezesBothEndpointsAndPreservesEmptyPath(t *testing.T) {
	for _, tc := range []struct {
		name, from, to string
		fork, inverted bool
	}{
		{name: "moving-to-height", from: "safe", to: "0x3"},
		{name: "different-tags", from: "safe", to: "latest"},
		{name: "inverted-tags", from: "latest", to: "safe", inverted: true},
		{name: "forked-endpoints", from: "safe", to: "latest", fork: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw1, h1 := equivHeader(t, 1, "0x1")
			raw2, h2 := equivHeader(t, 2, h1)
			raw3, h3 := equivHeader(t, 3, h2)
			lower := raw1
			if tc.fork {
				lower, _ = equivHeader(t, 1, "0xffff")
			}
			nodes := equivFleet(t)
			for _, node := range nodes {
				node.Handle("eth_getBlockByNumber", func(call rpctest.Call) (any, error) {
					var tag string
					_ = json.Unmarshal(call.Params[0], &tag)
					switch tag {
					case "safe":
						return lower, nil
					case "latest", "0x3":
						return raw3, nil
					default:
						return nil, fmt.Errorf("unexpected bound %s", tag)
					}
				})
				node.Handle("eth_getBlockByHash", func(call rpctest.Call) (any, error) {
					var hash string
					_ = json.Unmarshal(call.Params[0], &hash)
					return map[string]json.RawMessage{h1: raw1, h2: raw2, h3: raw3}[hash], nil
				})
				node.Return("eth_getLogs", []any{})
			}
			bundle, err := Build(Inputs{Pool: equivPool(t, nodes), Recorder: observe.Nop, Corroboration: mustCorroboration(t, rpc.CorroborationMajority, 2)})
			if err != nil {
				t.Fatal(err)
			}
			request := rpc.Request{Method: methods.MethodGetLogs, Params: []any{map[string]any{"fromBlock": tc.from, "toBlock": tc.to}}}
			decision, err := executeRuntimeRead(bundle.aggregator, bundle.plans, context.Background(), request, testReceiveLimits())
			if decision.Reference == nil || decision.Reference.RangeEnd == nil {
				t.Fatalf("missing endpoint evidence: %+v %v", decision, err)
			}
			for _, ref := range []*rpc.ReferenceEvidence{decision.Reference, decision.Reference.RangeEnd} {
				if ref.Adjudication.Basis != 3 || ref.Adjudication.Required != 2 || len(ref.Support) < 2 {
					t.Fatalf("changed endpoint basis: %+v", ref)
				}
			}
			if tc.inverted {
				if !errors.Is(err, rpc.ErrInvalidRequest) {
					t.Fatalf("inverted range error=%v", err)
				}
				for _, node := range nodes {
					for _, call := range node.Calls() {
						if call.Method == "eth_getLogs" {
							t.Fatal("inverted range reached business read")
						}
					}
				}
				return
			}
			if tc.fork {
				if err == nil {
					t.Fatal("empty results concealed mismatched paths")
				}
				return
			}
			if err != nil || decision.Status != rpc.Corroborated || string(decision.Value) != "[]" {
				t.Fatalf("mixed range=%+v err=%v", decision, err)
			}
			if decision.Reference.Hash != h1 || decision.Reference.RangeEnd.Hash != h3 {
				t.Fatal("moving/fixed endpoints changed")
			}
		})
	}
}

func TestMixedLogRangeEndpointsShareOriginalDeadline(t *testing.T) {
	lower, _ := equivHeader(t, 1, "0x1")
	var upperCalls atomic.Int32
	nodes := equivFleet(t)
	for _, node := range nodes {
		node.Handle("eth_getBlockByNumber", func(call rpctest.Call) (any, error) {
			var tag string
			_ = json.Unmarshal(call.Params[0], &tag)
			if tag == "safe" {
				return lower, nil
			}
			upperCalls.Add(1)
			<-call.Context.Done()
			return nil, call.Context.Err()
		})
	}
	bundle, err := Build(Inputs{Pool: equivPool(t, nodes), Recorder: observe.Nop, Corroboration: mustCorroboration(t, rpc.CorroborationMajority, 2)})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	request := rpc.Request{Method: methods.MethodGetLogs, Params: []any{map[string]any{"fromBlock": "safe", "toBlock": "latest"}}}
	decision, err := executeRuntimeRead(bundle.aggregator, bundle.plans, ctx, request, testReceiveLimits())
	if !errors.Is(err, context.DeadlineExceeded) || upperCalls.Load() == 0 || upperCalls.Load() > int32(len(nodes)) {
		t.Fatalf("endpoint budget reset or replayed after deadline: err=%v upper calls=%d", err, upperCalls.Load())
	}
	if decision.Reference == nil || decision.Reference.RangeEnd == nil || decision.Reference.Height != 1 || decision.Reference.RangeEnd.Status != rpc.Unknown {
		t.Fatalf("partial endpoint evidence lost: %+v", decision.Reference)
	}
	for _, node := range nodes {
		for _, call := range node.Calls() {
			if call.Method == methods.MethodGetLogs {
				t.Fatal("business read started without second endpoint")
			}
		}
	}
}
