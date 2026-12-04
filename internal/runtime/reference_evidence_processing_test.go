package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/codermaybe/ethguard/internal/chainpath"
	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/internal/rpccall/read"
	"github.com/codermaybe/ethguard/internal/rpccall/sourcecapture"
	"github.com/codermaybe/ethguard/internal/sources/pool"
	"github.com/codermaybe/ethguard/internal/sources/transport"
	"github.com/codermaybe/ethguard/observe"
	"github.com/codermaybe/ethguard/rpc"
	"github.com/codermaybe/ethguard/rpctest"
)

func TestReferenceEvidenceRequiresExactCollectorBeforeNetwork(t *testing.T) {
	nodes := equivFleet(t)
	stage := NewReferenceStage(ReferenceStageConfig{Pool: equivPool(t, nodes), Recorder: observe.Nop})
	a := sourcecapture.NewControlledCollector(sourcecapture.Config{BudgetBytes: 4096}, true)
	b := sourcecapture.NewControlledCollector(sourcecapture.Config{BudgetBytes: 4096}, true)
	for _, kind := range []string{"context", "invocation", "missing"} {
		t.Run(kind, func(t *testing.T) {
			ctx := sourcecapture.WithCollector(t.Context(), a)
			invctx := ctx
			limits := read.ReceiveLimits{ResponseLimit: 4096, IdentityResponseLimit: 256, EvidenceCollector: a}
			switch kind {
			case "context":
				limits.EvidenceCollector = b
			case "invocation":
				invctx = sourcecapture.WithCollector(ctx, b)
			case "missing":
				ctx = t.Context()
			}
			inv := facadeInvocation(invctx, stage.memberRefs(), adjudication.Corroboration{Floor: 2})
			ref, err := stage.EstablishBounded(ctx, inv, rpc.ReferenceRequest{Kind: rpc.ReferenceLatest}, limits)
			if !errors.Is(err, transport.ErrBoundedReadUnsupported) || ref != nil {
				t.Fatalf("unauthorized reference: %+v %v", ref, err)
			}
		})
	}
	if a.Snapshot().Bytes != 0 || b.Snapshot().Bytes != 0 || a.Snapshot().Dropped != 0 || b.Snapshot().Dropped != 0 {
		t.Fatal("unauthorized collector was written")
	}
	for _, node := range nodes {
		if len(node.Calls()) != 0 {
			t.Fatal("unauthorized reference performed network")
		}
	}
}

func TestReferenceEvidenceD1InitialAndAncestorMaterial(t *testing.T) {
	parent, parentHash := equivHeader(t, 100, "0x1")
	_, childHash := equivHeader(t, 101, parentHash)
	gate := newProcessingGate(1)
	var parentCalls atomic.Int32
	parentsReady := make(chan struct{})
	nodes := equivFleet(t, rpctest.Value(parent), rpctest.Value(parent))
	parentHandler := func(call rpctest.Call) (any, error) {
		release, err := gate.Acquire(call.Context)
		if err != nil {
			return nil, err
		}
		release()
		if parentCalls.Add(1) == int32(len(nodes)) {
			close(parentsReady)
		}
		select {
		case <-parentsReady:
			return parent, nil
		case <-call.Context.Done():
			return nil, call.Context.Err()
		}
	}
	for _, node := range nodes {
		node.Handle("eth_getBlockByHash", parentHandler)
	}
	p := equivPool(t, nodes)
	stage := NewReferenceStage(ReferenceStageConfig{Pool: p, Recorder: observe.Nop, ProcessingGate: gate})
	capture := sourcecapture.NewControlledCollector(sourcecapture.Config{BudgetBytes: 1 << 20}, true)
	ctx, cancel := context.WithTimeout(sourcecapture.WithCollector(t.Context(), capture), 3*time.Second)
	defer cancel()
	inv := facadeInvocation(ctx, stage.memberRefs(), adjudication.Corroboration{Mode: rpc.CorroborationMajority, Floor: 2})
	limits := read.ReceiveLimits{ResponseLimit: 4096, IdentityResponseLimit: 256, EvidenceCollector: capture}
	ref, err := stage.EstablishBounded(ctx, inv, rpc.ReferenceRequest{Kind: rpc.ReferenceLatest}, limits)
	if err != nil || ref == nil || ref.Hash != parentHash || ref.Status != rpc.Corroborated || ref.Adjudication.Basis != 2 || ref.Adjudication.Required != 2 || len(ref.Support) != 2 {
		t.Fatalf("reference failed: %+v %v", ref, err)
	}
	engine := *stage.strict
	engine.responseLimit = 4096
	engine.identityResponseLimit = 256
	node, faults, err := engine.lookupParentWithFaults(ctx, p.VotingMembers(), chainpath.PathNode{Number: 101, Hash: childHash, ParentHash: parentHash})
	if err != nil || node.Hash != parentHash || len(faults) != 0 || parentCalls.Load() != 2 || len(gate.slots) != 0 {
		t.Fatalf("ancestor failed: %+v faults=%v err=%v", node, faults, err)
	}
	var initial, dependency int
	for _, item := range capture.Snapshot().Raw {
		if item.Stage == "response" {
			initial++
		}
		if item.Stage == "dependency" {
			dependency++
		}
	}
	if initial != 2 || dependency != 2 {
		t.Fatalf("missing reference material: initial=%d dependency=%d", initial, dependency)
	}
}

type referenceEvidenceError struct {
	t     *testing.T
	gate  *processingGate
	calls int
}

func (e *referenceEvidenceError) Error() string {
	e.calls++
	select {
	case e.gate.slots <- struct{}{}:
		<-e.gate.slots
	default:
		e.t.Error("reference error callback held D")
	}
	return "reference evidence error"
}

type customInvocationCapture struct{ records int }

func (c *customInvocationCapture) Record(string, string, rpc.SourceRef, []byte, string) { c.records++ }

func TestReferenceEvidenceCallbackAndCanceledDropPreserveOrdinaryCapture(t *testing.T) {
	gate := newProcessingGate(1)
	capture := sourcecapture.NewControlledCollector(sourcecapture.Config{BudgetBytes: 4096}, true)
	inv := adjudication.NewInvocation("test", adjudication.Basis{}, adjudication.WithInvocationCapture(capture))
	cause := &referenceEvidenceError{t: t, gate: gate}
	emissions := []pool.Emission{{Response: rpc.Response{Exchange: rpc.Exchange{Cause: cause}}}}
	captureEmission(t.Context(), gate, inv, emissions, cause)
	if cause.calls != 2 || len(capture.Snapshot().Raw) != 2 || len(gate.slots) != 0 {
		t.Fatal("reference error evidence escaped processing")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	captureEmission(ctx, gate, inv, emissions, cause)
	if material := capture.Snapshot(); material.Dropped != 2 || len(material.Raw) != 2 {
		t.Fatalf("canceled reference retained material: %+v", material)
	}
	custom := &customInvocationCapture{}
	ordinary := adjudication.NewInvocation("ordinary", adjudication.Basis{}, adjudication.WithInvocationCapture(custom))
	captureEmission(ctx, gate, ordinary, []pool.Emission{{Response: rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeCompleted}, Answer: rpc.Answer{Kind: rpc.AnswerResult, Result: json.RawMessage(`1`)}}}}, nil)
	if custom.records != 1 {
		t.Fatal("ordinary custom invocation capture changed")
	}
}
