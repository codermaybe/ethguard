package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"math/big"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/codermaybe/ethguard/internal/chainpath"
	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/internal/sources/pool"
	"github.com/codermaybe/ethguard/internal/sources/transport"
	"github.com/codermaybe/ethguard/observe"
	"github.com/codermaybe/ethguard/rpc"
	"github.com/codermaybe/ethguard/rpctest"
)

type processingReferenceRecorder struct{ calls atomic.Int32 }

func (r *processingReferenceRecorder) RecordDecision(observe.DecisionEvent) { r.calls.Add(1) }

func TestProcessingReferenceCanceledAfterCollectionKeepsFacts(t *testing.T) {
	parent, parentHash := equivHeader(t, 100, "0x1")
	middle, middleHash := equivHeader(t, 101, parentHash)
	child, _ := equivHeader(t, 102, middleHash)
	other, _ := equivHeader(t, 100, "0x2")
	limit := int64(max(len(parent), len(child), len(other)) + 512)
	large := largeReferenceReply(t, middle, limit)
	nodes := equivFleet(t, rpctest.Value(child), rpctest.Value(parent), rpctest.Value(other))
	for _, node := range nodes {
		node.ReturnRaw("eth_getBlockByHash", large)
	}
	p := equivPool(t, nodes)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	recorder := new(processingReferenceRecorder)
	engine := NewStrictHeadEstablishment(p, recorder, 0)
	engine.responseLimit = limit
	gate := newProcessingGate(1)
	engine.processing = gate
	members := p.VotingMembers()
	rule := adjudication.Corroboration{Mode: rpc.CorroborationMajority, Floor: 2}
	common := engine.collectCommon(ctx, members, rule, "latest")
	if len(common.parentFaults) == 0 || common.parentResource == nil {
		t.Fatalf("fixture did not observe actual parent cap refusal: %+v", common)
	}
	held, err := gate.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer held()
	queued := make(chan struct{})
	engine.processing = processingGateFunc(func(ctx context.Context) (func(), error) { close(queued); return gate.Acquire(ctx) })
	type completed struct {
		round strictHeadRound
		err   error
	}
	done := make(chan completed, 1)
	go func() {
		round, err := engine.finishCommon(ctx, members, rule, "latest", adjudication.ReferencePurposeBusiness, common, time.Now())
		done <- completed{round, err}
	}()
	select {
	case <-queued:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	cancel()
	var out completed
	select {
	case out = <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("D cancellation did not exit")
	}
	ref := out.round.reference
	if !errors.Is(out.err, context.Canceled) || ref.Status != rpc.Unknown || ref.Hash != "" || ref.Adjudication.Basis != 3 || ref.Adjudication.Required != 2 || len(ref.Participants) != 3 || len(ref.Sources) != 3 || len(ref.SourceFaults) < len(common.parentFaults) {
		t.Fatalf("lost collected reference facts: %+v / %v", ref, out.err)
	}
	for _, source := range ref.Sources {
		if source.Answer.Interpretation.State != rpc.InterpretationValidated {
			t.Fatalf("lost observed head validation: %+v", source)
		}
	}
	for _, source := range members {
		if health := source.Health(); health.Successes != 1 || health.Failures != 0 {
			t.Fatalf("D wait rewrote collected head health: %+v", health)
		}
	}
	if recorder.calls.Load() != 1 {
		t.Fatalf("decision events=%d", recorder.calls.Load())
	}
	held()
	if len(gate.slots) != 0 {
		t.Fatal("processing permit leaked")
	}
}

type processingParentDialer struct{ raw json.RawMessage }

func (d processingParentDialer) DialContext(context.Context, string) (transport.Transport, error) {
	return processingParentTransport{d.raw}, nil
}

type processingParentTransport struct{ raw json.RawMessage }

func (t processingParentTransport) Call(context.Context, string, ...any) rpc.Response {
	return rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeCompleted}, Answer: rpc.Answer{Kind: rpc.AnswerResult, Result: t.raw}}
}
func (processingParentTransport) ChainID(context.Context) (*big.Int, error) {
	return big.NewInt(1), nil
}
func (processingParentTransport) Close() {}

func TestProcessingReferenceParentWaitUsesRootDeadline(t *testing.T) {
	parent, parentHash := equivHeader(t, 100, "0x1")
	synctest.Test(t, func(t *testing.T) {
		p, err := pool.NewWithMembers(0, []pool.Member{{Name: "node-a", URL: "http://parent.invalid"}}, pool.WithDialer(processingParentDialer{parent}))
		if err != nil {
			t.Fatal(err)
		}
		defer p.Close()
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		gate := newProcessingGate(1)
		held, err := gate.Acquire(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer held()
		queued := make(chan struct{})
		engine := NewStrictHeadEstablishment(p, observe.Nop, 0)
		engine.processing = processingGateFunc(func(ctx context.Context) (func(), error) { close(queued); return gate.Acquire(ctx) })
		type completed struct {
			node chainpath.PathNode
			err  error
		}
		done := make(chan completed, 1)
		go func() {
			node, _, err := engine.lookupParentWithFaults(ctx, p.VotingMembers(), chainpath.PathNode{Number: 101, ParentHash: parentHash})
			done <- completed{node, err}
		}()
		<-queued
		synctest.Wait()
		time.Sleep(3 * time.Second) // virtual: the completed I/O's two-second timer has expired.
		held()
		synctest.Wait()
		out := <-done
		if out.err != nil || out.node.Hash != parentHash || out.node.Number != 100 || ctx.Err() != nil {
			t.Fatalf("D wait inherited expired network timer: %+v / %v", out.node, out.err)
		}
		if len(gate.slots) != 0 {
			t.Fatal("processing permit leaked")
		}
	})
}

func TestProcessingReferenceReceivedHeadWaitCanceledIsNeutral(t *testing.T) {
	raw, _ := equivHeader(t, 100, "0x1")
	bodyReady := make(chan struct{})
	var bodyOnce sync.Once
	defer bodyOnce.Do(func() { close(bodyReady) })
	node := rpctest.NewNode(1)
	t.Cleanup(node.Close)
	node.Handle("eth_getBlockByNumber", func(call rpctest.Call) (any, error) {
		select {
		case <-bodyReady:
			return raw, nil
		case <-call.Context.Done():
			return nil, call.Context.Err()
		}
	})
	p := equivPool(t, []*rpctest.Node{node})
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	gate := newProcessingGate(1)
	initialDone, queued := make(chan struct{}), make(chan struct{})
	var acquisitions atomic.Int32
	engine := NewStrictHeadEstablishment(p, observe.Nop, 0)
	engine.processing = processingGateFunc(func(ctx context.Context) (func(), error) {
		n := acquisitions.Add(1)
		if n == 2 {
			close(queued)
		}
		release, err := gate.Acquire(ctx)
		if n == 1 && err == nil {
			return func() { release(); close(initialDone) }, nil
		}
		return release, err
	})
	done := make(chan commonHeadRound, 1)
	go func() {
		done <- engine.collectCommon(ctx, p.VotingMembers(), adjudication.Corroboration{Mode: rpc.CorroborationMajority, Floor: 1}, "latest")
	}()
	// The server withholds its body until the initial empty-path evaluation
	// has released D. The next acquisition is necessarily the received head.
	select {
	case <-initialDone:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	held, err := gate.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer held()
	bodyOnce.Do(func() { close(bodyReady) })
	select {
	case <-queued:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	cancel()
	var common commonHeadRound
	select {
	case common = <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("head D cancellation did not exit")
	}
	if !errors.Is(common.err, context.Canceled) || len(common.emissions) != 1 {
		t.Fatalf("lost canceled round: %+v", common)
	}
	response := common.emissions[0].Response
	if response.Answer.Kind != rpc.AnswerResult || len(response.Answer.Result) == 0 || response.Answer.Interpretation.State != rpc.InterpretationUnassessed || !errors.Is(response.Answer.Interpretation.Cause, context.Canceled) {
		t.Fatalf("waiting head lost its observed/unprocessed facts: %+v", response)
	}
	if health := p.VotingMembers()[0].Health(); health.Successes != 0 || health.Failures != 0 {
		t.Fatalf("unprocessed D-canceled head changed health: %+v", health)
	}
	held()
	if len(gate.slots) != 0 {
		t.Fatal("processing permit leaked")
	}
}
