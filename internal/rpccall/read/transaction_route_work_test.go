package read

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/codermaybe/ethguard/internal/jsonsafe"
	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/internal/rpcschema/conformance"
	"github.com/codermaybe/ethguard/internal/rpcschema/spec"

	"github.com/codermaybe/ethguard/internal/rpccall/methods"
	"github.com/codermaybe/ethguard/internal/sources/pool"
	nativehttp "github.com/codermaybe/ethguard/internal/sources/transport/http"
	"github.com/codermaybe/ethguard/rpc"
	"github.com/codermaybe/ethguard/rpctest"
)

// Counters observe registered hook entries, independently of JSON parse counts.
// Historical raw-route measurements remain in Git and the recorded baseline.
type workCounters struct {
	admit     atomic.Int64
	encode    atomic.Int64
	normalize atomic.Int64
	process   atomic.Int64
}

type observedEngine struct {
	adjudication.ReadEngine
	adjudication.SlotInterner
	observe func(jsonsafe.Value, adjudication.SlotObservation)
}

func (e observedEngine) Process(ctx context.Context, req rpc.Request, obs rpc.Observation, view jsonsafe.Value, call rpc.AdmissionCaller) adjudication.SlotObservation {
	slot := e.ReadEngine.Process(ctx, req, obs, view, call)
	e.observe(view, slot)
	return slot
}

// instrumentedPlan compiles the registered transaction spec with counting
// wrappers over its own hook functions — same functions, same composition,
// same compiler — so the counts are the registered plan's real work.
func instrumentedPlan(tb testing.TB, method string, counts *workCounters) adjudication.ReadPlan {
	tb.Helper()
	spec, ok := methods.SpecFor(method)
	if !ok {
		tb.Fatalf("%s is not a registered method", method)
	}

	if spec.Normalize != nil {
		original := spec.Normalize
		spec.Normalize = func(value json.RawMessage) (string, error) {
			counts.normalize.Add(1)
			return original(value)
		}
	}
	interner, ok := spec.Engine.(adjudication.SlotInterner)
	if !ok {
		tb.Fatalf("%s is missing its canonical engine", method)
	}
	spec.Engine = observedEngine{
		ReadEngine: spec.Engine, SlotInterner: interner,
		observe: func(jsonsafe.Value, adjudication.SlotObservation) {
			counts.process.Add(1)
		},
	}
	plan, err := methods.CompilePlan(spec)
	if err != nil {
		tb.Fatalf("instrumented %s plan does not compile: %v", method, err)
	}
	return plan
}

// minedTransactionVector loads the first official mined by-hash vector — a
// successful result with a real inclusion context — and returns its bytes
// with the declared identity members unquoted, the shape a real request
// carries.
func minedTransactionVector(tb testing.TB) (json.RawMessage, string, string, string) {
	tb.Helper()
	type found struct {
		raw   json.RawMessage
		hash  string
		block string
		index string
	}
	var hit found
	err := fs.WalkDir(spec.VectorsFS(), "vectors/eth_getTransactionByHash", func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() || !strings.HasSuffix(path, ".io") {
			return nil
		}
		vectors, err := conformance.ParseVector(spec.VectorsFS(), path)
		if err != nil {
			return err
		}
		for _, vector := range vectors {
			if len(vector.Error) > 0 || bytes.Equal(bytes.TrimSpace(vector.Result), []byte("null")) {
				continue
			}
			var context struct {
				Hash             string  `json:"hash"`
				BlockHash        *string `json:"blockHash"`
				TransactionIndex string  `json:"transactionIndex"`
			}
			if err := json.Unmarshal(vector.Result, &context); err != nil {
				return err
			}
			if context.BlockHash == nil || !strings.HasPrefix(context.TransactionIndex, "0x") {
				continue // pending shape: no block binding to witness
			}
			hit = found{raw: vector.Result, hash: context.Hash, block: *context.BlockHash, index: context.TransactionIndex}
			return fs.SkipAll
		}
		return nil
	})
	if err != nil {
		tb.Fatal(err)
	}
	if hit.raw == nil {
		tb.Fatal("no official mined transaction vector found")
	}
	return hit.raw, hit.hash, hit.block, hit.index
}

// transactionWorkFleet installs one plan over three scripted HTTP sources,
// all answering the method with the same official body.
func transactionWorkFleet(tb testing.TB, method string, plan adjudication.ReadPlan, body json.RawMessage) *Aggregator {
	tb.Helper()
	// Work counters target object processing, independently of reference IO.
	plan.Reference, plan.Bind = adjudication.ReferenceSpec{}, nil

	var members []pool.Member
	for i := range 3 {
		node := rpctest.NewNode(0)
		node.ReturnRaw(method, body)
		tb.Cleanup(node.Close)
		members = append(members, pool.Member{Name: fmt.Sprintf("work-%d", i), URL: node.URL()})
	}
	p := collectedResponsePool(tb, 0, method, members, nil)
	shared, err := adjudication.NewCorroboration(rpc.CorroborationUnanimity, 2)
	if err != nil {
		tb.Fatal(err)
	}
	return New(p, shared, WithPlans(map[string]adjudication.ReadPlan{method: plan}))
}

// forwardedFleet installs one plan over one scripted source under the
// Forwarded corroboration mode: one bounded single-source attempt, no
// agreement claimed.
func forwardedFleet(tb testing.TB, method string, plan adjudication.ReadPlan, body json.RawMessage) *Aggregator {
	tb.Helper()
	// Work counters target object processing, independently of reference IO.
	plan.Reference, plan.Bind = adjudication.ReferenceSpec{}, nil

	node := rpctest.NewNode(0)
	node.ReturnRaw(method, body)
	tb.Cleanup(node.Close)
	p := fixedPoolWith(tb, 0, []pool.PoolOption{pool.WithDialer(nativehttp.NewDialer())},
		pool.Member{Name: "forwarded-0", URL: node.URL()})
	shared, err := adjudication.NewCorroboration(rpc.CorroborationForwarded, 0)
	if err != nil {
		tb.Fatal(err)
	}
	return New(p, shared, WithPlans(map[string]adjudication.ReadPlan{method: plan}))
}

// Explicit unanimity observes all members so per-source work counts are exact.
// No prepared result is cached across invocations.
func TestTransactionRouteWorkCounts(t *testing.T) {
	raw, hash, blockHash, index := minedTransactionVector(t)
	for _, method := range []string{methods.MethodGetTransactionByHash, methods.MethodGetTransactionByBlockHashAndIndex} {
		request := rpc.Request{Method: method, Params: []any{hash}}
		if method == methods.MethodGetTransactionByBlockHashAndIndex {
			request = rpc.Request{Method: method, Params: []any{blockHash, index}}
		}
		t.Run(method, func(t *testing.T) {
			t.Run("canonical", func(t *testing.T) {
				counts := &workCounters{}
				plan := instrumentedPlan(t, method, counts)
				agg := transactionWorkFleet(t, method, plan, raw)
				for round := 1; round <= 2; round++ {
					decision, err := agg.Aggregate(context.Background(), request, TestReceiveLimits())
					if err != nil || decision.Status != rpc.Corroborated || len(decision.Support) != 3 {
						t.Fatalf("round %d = %+v, %v", round, decision, err)
					}
				}
				if counts.process.Load() != 6 {
					t.Fatalf("canonical route ran the processor %d times, want 3 per invocation × 2 rounds", counts.process.Load())
				}
				if counts.admit.Load() != 0 || counts.encode.Load() != 0 || counts.normalize.Load() != 0 {
					t.Fatalf("canonical route re-ran raw hooks: admit=%d encode=%d normalize=%d", counts.admit.Load(), counts.encode.Load(), counts.normalize.Load())
				}
			})

		})
	}
}
