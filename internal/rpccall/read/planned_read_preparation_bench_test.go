package read

import (
	"context"
	"encoding/json"
	"github.com/codermaybe/ethguard/internal/jsonsafe"
	"sync/atomic"
	"testing"
	"time"

	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"

	"github.com/codermaybe/ethguard/internal/rpccall/methods"
	"github.com/codermaybe/ethguard/internal/sources/pool"
	nativehttp "github.com/codermaybe/ethguard/internal/sources/transport/http"
	"github.com/codermaybe/ethguard/rpc"
	"github.com/codermaybe/ethguard/rpctest"
)

// The prepared-read preparation baseline: what one planned invocation spends
// on the preparation pipeline — the one controlled serialization, the
// reference rewrite, the frozen routing facts, and the per-source work the
// frozen route selects — measured over a scripted same-process fleet.
//
// Two routes are measured separately. The probe read runs the full prepare
// order (establishment through the scripted stage, pin rewrite, freeze) on
// the raw strict route; the transaction read runs the compiled canonical
// route with its processor. The counting witnesses report the facts the
// freeze contract cares about per operation: the user marshaler must run
// exactly once per read regardless of the source count, and the per-source
// hook entries (processor, canonical encoder, normalizer, admission) follow
// the frozen route — never both routes' hooks. Absolute times carry no
// provider-network meaning; the value is the per-op work shape and the
// allocation profile of the preparation pipeline itself.

// preparationCounters is one invocation-witness set for the benchmark loops.
type preparationCounters struct {
	marshaler atomic.Int64
	admit     atomic.Int64
	encode    atomic.Int64
	normalize atomic.Int64
	process   atomic.Int64
}

// countedMarshaler is a parameter whose serialization is witnessed; a
// nondeterministic second serialization would fail the whole benchmark, so
// the bytes stay stable and the count does the talking.
type countedMarshaler struct {
	counts *preparationCounters
}

func (m countedMarshaler) MarshalJSON() ([]byte, error) {
	m.counts.marshaler.Add(1)
	return []byte(`"0x1"`), nil
}

// preparationFleet builds a scripted same-process fleet of n members.
func preparationFleet(b *testing.B, n int) ([]*rpctest.Node, *pool.Pool) {
	b.Helper()
	nodes := make([]*rpctest.Node, n)
	members := make([]pool.Member, 0, n)
	for i := range nodes {
		node := rpctest.NewNode(1)
		b.Cleanup(node.Close)
		nodes[i] = node
		members = append(members, pool.Member{Name: string(rune('a' + i)), URL: node.URL()})
	}
	p := fixedPoolWith(b, 1, []pool.PoolOption{pool.WithDialer(nativehttp.NewDialer())}, members...)
	return nodes, p
}

// probePreparationAggregator assembles the probe read over the scripted
// establishment stage: the full prepare order runs on every invocation.
func probePreparationAggregator(b *testing.B, p *pool.Pool) (*Aggregator, adjudication.ReadPlan) {
	b.Helper()
	shared, err := adjudication.NewCorroboration(rpc.CorroborationMajority, 2)
	if err != nil {
		b.Fatal(err)
	}
	plan := probeSpec()
	err = plan.ValidateExecution()
	if err != nil {
		b.Fatal(err)
	}
	return New(p, shared, WithCollectTimeout(2*time.Second), WithReferenceStage(&scriptedStage{ref: rpc.ReferenceEvidence{Hash: "0xabc", Height: 16, Status: rpc.Corroborated}})), plan
}

// transactionPreparationAggregator assembles the transaction read with
// counting wrappers over the registered plan's own hooks.
func transactionPreparationAggregator(b *testing.B, p *pool.Pool, counts *preparationCounters) (*Aggregator, adjudication.ReadPlan) {
	b.Helper()
	spec, lookupErr := methods.PlanFor(methods.MethodGetTransactionByHash)
	if lookupErr != nil {
		b.Fatal("eth_getTransactionByHash is not registered")
	}

	if spec.Normalize != nil {
		original := spec.Normalize
		spec.Normalize = func(value json.RawMessage) (string, error) {
			counts.normalize.Add(1)
			return original(value)
		}
	}
	spec.Engine = preparationEngine{ReadEngine: spec.Engine, counts: counts}
	plan := spec
	err := plan.ValidateExecution()
	if err != nil {
		b.Fatalf("instrumented transaction plan does not compile: %v", err)
	}
	shared, err := adjudication.NewCorroboration(rpc.CorroborationMajority, 2)
	if err != nil {
		b.Fatal(err)
	}
	return New(p, shared), plan
}

type preparationEngine struct {
	adjudication.ReadEngine
	counts *preparationCounters
}

func (e preparationEngine) Process(ctx context.Context, req rpc.Request, obs rpc.Observation, view jsonsafe.Value, caller rpc.AdmissionCaller) adjudication.SlotObservation {
	e.counts.process.Add(1)
	return e.ReadEngine.Process(ctx, req, obs, view, caller)
}

func (e preparationEngine) Intern(table *adjudication.CandidateTable, source rpc.SourceSummary, slot adjudication.ProcessedSlot) (adjudication.ProcessedSlot, error) {
	return e.ReadEngine.(adjudication.SlotInterner).Intern(table, source, slot)
}

// upstreamRequestsBefore snapshots the fleet's request count so the loop can
// report the per-operation upstream request volume alongside the timings.
func upstreamRequestsBefore(nodes []*rpctest.Node) int {
	total := 0
	for _, node := range nodes {
		total += len(node.Calls())
	}
	return total
}

// BenchmarkPlannedReadPreparation runs the two preparation routes over a
// three-member fleet: the probe read exercises the full prepare order with a
// witnessed marshaler, the transaction read exercises the compiled canonical
// route with witnessed per-source hooks.
func BenchmarkPlannedReadPreparation(b *testing.B) {
	const sources = 3
	nodes, p := preparationFleet(b, sources)

	b.Run("probe-rewrite-strict", func(b *testing.B) {
		for _, node := range nodes {
			node.Return(probeMethod, "0x64")
		}
		counts := &preparationCounters{}
		agg, plan := probePreparationAggregator(b, p)
		request := rpc.Request{Method: probeMethod, Params: []any{countedMarshaler{counts: counts}, "latest"}}
		decision, err := agg.ExecutePlan(context.Background(), request, plan, false, receiveLimitsForTests())
		if err != nil || decision.Status != rpc.Corroborated || decision.Prepared == nil {
			b.Fatalf("warm-up = %v, %v", decision.Status, err)
		}
		before := upstreamRequestsBefore(nodes)
		b.ReportAllocs()
		b.ResetTimer()
		for range b.N {
			decision, aggErr := agg.ExecutePlan(context.Background(), request, plan, false, receiveLimitsForTests())
			if aggErr != nil || decision.Status != rpc.Corroborated {
				b.Fatalf("aggregate = %v, %v", decision.Status, aggErr)
			}
		}
		b.StopTimer()
		ops := float64(b.N)
		b.ReportMetric(float64(counts.marshaler.Load())/ops, "marshaler-runs/op")
		b.ReportMetric(float64(upstreamRequestsBefore(nodes)-before)/ops, "upstream-requests/op")
	})

	b.Run("transaction-canonical-route", func(b *testing.B) {
		counts := &preparationCounters{}
		agg, plan := transactionPreparationAggregator(b, p, counts)
		raw, hash, _, _ := minedTransactionVector(b)
		for _, node := range nodes {
			node.ReturnRaw(methods.MethodGetTransactionByHash, raw)
		}
		request := rpc.Request{Method: methods.MethodGetTransactionByHash, Params: []any{hash}}
		decision, err := agg.ExecutePlan(context.Background(), request, plan, false, receiveLimitsForTests())
		if err != nil || decision.Status != rpc.Corroborated || decision.Prepared == nil {
			b.Fatalf("warm-up = %v, %v", decision.Status, err)
		}
		before := upstreamRequestsBefore(nodes)
		b.ReportAllocs()
		b.ResetTimer()
		for range b.N {
			decision, aggErr := agg.ExecutePlan(context.Background(), request, plan, false, receiveLimitsForTests())
			if aggErr != nil || decision.Status != rpc.Corroborated {
				b.Fatalf("aggregate = %v, %v", decision.Status, aggErr)
			}
		}
		b.StopTimer()
		ops := float64(b.N)
		b.ReportMetric(float64(counts.marshaler.Load())/ops, "marshaler-runs/op")
		b.ReportMetric(float64(counts.process.Load())/ops, "processor-entries/op")
		b.ReportMetric(float64(counts.encode.Load())/ops, "encoder-entries/op")
		b.ReportMetric(float64(counts.normalize.Load())/ops, "normalizer-entries/op")
		b.ReportMetric(float64(counts.admit.Load())/ops, "admission-entries/op")
		b.ReportMetric(float64(upstreamRequestsBefore(nodes)-before)/ops, "upstream-requests/op")
	})
}
