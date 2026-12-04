package runtime

import (
	"context"
	"errors"
	"fmt"
	"reflect"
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

func standaloneServiceLimits() read.ReceiveLimits {
	return read.ReceiveLimits{ResponseLimit: 32, IdentityResponseLimit: 512, ReferenceResponseLimit: 4096}
}

func TestReferenceServiceBoundedKeepsTagsAndStandaloneGuarantee(t *testing.T) {
	for _, n := range []int{1, 2} {
		for _, tag := range []string{"", "latest", "safe", "finalized"} {
			t.Run(fmt.Sprintf("members=%d/tag=%s", n, tag), func(t *testing.T) {
				raw, hash := equivHeader(t, 100, "0x1")
				handlers := make([]headHandler, n)
				for i := range handlers {
					handlers[i] = rpctest.Value(raw)
				}
				nodes := equivFleet(t, handlers...)
				stage := NewReferenceStage(ReferenceStageConfig{Pool: equivPool(t, nodes), Recorder: observe.Nop})
				rule := adjudication.Corroboration{Mode: rpc.CorroborationMajority, Floor: n}
				if n == 1 {
					rule = adjudication.Corroboration{Mode: rpc.CorroborationForwarded}
				}
				service := NewReferenceService(stage, rule)
				ordinary, ordinaryErr := service.ReferenceForTag(t.Context(), tag)
				before := make([]int, n)
				for i, node := range nodes {
					before[i] = len(node.Calls())
				}
				bounded, boundedErr := service.ReferenceForTagBounded(t.Context(), strings.ToUpper(tag), standaloneServiceLimits())
				for i, node := range nodes {
					if delta := len(node.Calls()) - before[i]; delta != 1 {
						t.Fatalf("bounded reference made %d new requests at source %d", delta, i)
					}
				}
				ordinary.ObservedAt, bounded.ObservedAt = time.Time{}, time.Time{}
				if !reflect.DeepEqual(ordinary, bounded) || (ordinaryErr == nil) != (boundedErr == nil) {
					t.Fatalf("standalone bounded evidence differs: ordinary=%+v/%v bounded=%+v/%v", ordinary, ordinaryErr, bounded, boundedErr)
				}
				if bounded.Adjudication.Basis != n || bounded.Adjudication.Required != n || len(bounded.Support) != n || len(bounded.Sources) != n {
					t.Fatalf("standalone lost fixed support: %+v", bounded)
				}
				if n == 1 {
					if !errors.Is(boundedErr, rpc.ErrGuaranteeNotMet) || bounded.Status != rpc.Forwarded || bounded.Hash != "" || bounded.Adjudication.Reason != rpc.ReasonGuaranteeNotMet {
						t.Fatalf("bounded standalone adopted business guarantee: %+v/%v", bounded, boundedErr)
					}
				} else if boundedErr != nil || bounded.Status != rpc.Corroborated || bounded.Hash != hash || bounded.Height != 100 {
					t.Fatalf("standalone failed: %+v/%v", bounded, boundedErr)
				}
				wantTag := tag
				if tag == "latest" {
					wantTag = ""
				}
				if bounded.Tag != wantTag || stage.strict.responseLimit != 0 || stage.strict.identityResponseLimit != 0 {
					t.Fatalf("tag or shared config changed: %+v", bounded)
				}
			})
		}
	}
}

func TestReferenceServiceBoundedRejectsBeforeBasisAndNetwork(t *testing.T) {
	for _, kind := range []string{"collector mismatch", "collector missing", "undeclared collector", "canceled", "closed", "identity", "reference", "long tag"} {
		t.Run(kind, func(t *testing.T) {
			nodes := equivFleet(t)
			p := equivPool(t, nodes)
			var processing atomic.Int32
			stage := NewReferenceStage(ReferenceStageConfig{Pool: p, Recorder: observe.Nop, ProcessingGate: processingGateFunc(func(context.Context) (func(), error) {
				processing.Add(1)
				return func() {}, nil
			})})
			service := NewReferenceService(stage, adjudication.Corroboration{Floor: 2})
			first := sourcecapture.NewControlledCollector(sourcecapture.Config{BudgetBytes: 4096}, true)
			second := sourcecapture.NewControlledCollector(sourcecapture.Config{BudgetBytes: 4096}, true)
			ctx, limits := t.Context(), standaloneServiceLimits()
			tag, want := "latest", error(transport.ErrBoundedReadUnsupported)
			switch kind {
			case "collector mismatch":
				ctx, limits.EvidenceCollector = sourcecapture.WithCollector(ctx, first), second
			case "collector missing":
				limits.EvidenceCollector = first
			case "undeclared collector":
				ctx = sourcecapture.WithCollector(ctx, first)
			case "canceled":
				var cancel context.CancelFunc
				ctx, cancel = context.WithCancel(ctx)
				cancel()
				want = context.Canceled
			case "closed":
				p.Close()
				want = pool.ErrClosed
			case "identity":
				limits.IdentityResponseLimit, want = 0, rpc.ErrInvalidRequest
			case "reference":
				limits.ReferenceResponseLimit, want = -1, rpc.ErrInvalidRequest
			case "long tag":
				tag, want = strings.Repeat("LONG", 1<<18), rpc.ErrInvalidRequest
			}
			ref, err := service.ReferenceForTagBounded(ctx, tag, limits)
			if !errors.Is(err, want) || !reflect.DeepEqual(ref, rpc.ReferenceEvidence{}) || processing.Load() != 0 {
				t.Fatalf("rejection copied basis or lost cause: %+v/%v processing=%d", ref, err, processing.Load())
			}
			if len(err.Error()) > 512 {
				t.Fatal("bounded rejection retained arbitrary tag text")
			}
			for _, capture := range []*sourcecapture.Capture{first, second} {
				if got := capture.Snapshot(); got.Bytes != 0 || got.Dropped != 0 || len(got.Raw) != 0 {
					t.Fatal("rejection wrote unauthorized collector")
				}
			}
			for _, node := range nodes {
				if len(node.Calls()) != 0 {
					t.Fatal("preflight performed network")
				}
			}
		})
	}
}

func TestReferenceServiceBoundedTagAndZeroCompatibility(t *testing.T) {
	nodes := equivFleet(t)
	stage := NewReferenceStage(ReferenceStageConfig{Pool: equivPool(t, nodes), Recorder: observe.Nop})
	service := NewReferenceService(stage, adjudication.Corroboration{Floor: 3})
	ref, err := service.ReferenceForTagBounded(t.Context(), "unknown", standaloneServiceLimits())
	if !errors.Is(err, rpc.ErrInvalidRequest) || ref.Hash != "" {
		t.Fatalf("bounded tag accepted unknown intent: %+v/%v", ref, err)
	}
	for _, node := range nodes {
		if len(node.Calls()) != 0 {
			t.Fatal("unknown bounded tag reached network")
		}
	}
	ref, err = service.ReferenceForTagBounded(t.Context(), "unknown", read.ReceiveLimits{})
	if err != nil || ref.Status != rpc.Corroborated || ref.Tag != "" || ref.Height != 100 {
		t.Fatalf("zero limits changed ordinary tag compatibility: %+v/%v", ref, err)
	}
	stage.strict.responseLimit = 64
	ref, err = service.ReferenceForTagBounded(t.Context(), "latest", read.ReceiveLimits{})
	assertReferenceBodyLimit(t, err, 64)
	if ref.Adjudication.Reason != rpc.ReasonResourceLimit || ref.Adjudication.Basis != 3 {
		t.Fatalf("zero limits ignored ordinary stage configuration: %+v", ref)
	}
}

func TestReferenceServiceBoundedIdentityFailureAndRecovery(t *testing.T) {
	nodes := equivFleet(t)
	members := make([]pool.Member, len(nodes))
	for i, node := range nodes {
		members[i] = pool.Member{Name: fmt.Sprintf("identity-%d", i), URL: node.URL()}
	}
	p, err := pool.NewWithMembers(1, members, pool.WithDialer(nativehttp.NewDialer()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Close)
	service := NewReferenceService(NewReferenceStage(ReferenceStageConfig{Pool: p, Recorder: observe.Nop}), adjudication.Corroboration{Floor: 3})
	limits := standaloneServiceLimits()
	limits.IdentityResponseLimit = 16
	ref, err := service.ReferenceForTagBounded(t.Context(), "safe", limits)
	assertReferenceBodyLimit(t, err, 16)
	if ref.Status != rpc.Unknown || ref.Adjudication.Basis != 3 || ref.Adjudication.Required != 3 || ref.Adjudication.Reason != rpc.ReasonResourceLimit || len(ref.Sources) != 3 || ref.Tag != "safe" {
		t.Fatalf("identity failure lost standalone evidence: %+v", ref)
	}
	for i, node := range nodes {
		assertReferenceCallCount(t, node, "eth_chainId", 1)
		assertReferenceCallCount(t, node, "eth_getBlockByNumber", 0)
		if h := p.VotingMembers()[i].Health(); h.Successes != 0 || h.Failures != 0 {
			t.Fatalf("identity local refusal blamed source: %+v", h)
		}
	}
	ref, err = service.ReferenceForTagBounded(t.Context(), "safe", standaloneServiceLimits())
	if err != nil || ref.Status != rpc.Corroborated || ref.Hash == "" {
		t.Fatalf("identity local refusal poisoned service: %+v/%v", ref, err)
	}
}

type standaloneRecorder func(observe.DecisionEvent)

func (f standaloneRecorder) RecordDecision(event observe.DecisionEvent) { f(event) }

func TestReferenceServiceBoundedD1CaptureAndConcurrentCeilings(t *testing.T) {
	raw, hash := equivHeader(t, 100, "0x1")
	gate := newProcessingGate(1)
	ready := make(chan struct{})
	var calls atomic.Int32
	nodes := equivFleet(t, rpctest.Value(raw), rpctest.Value(raw))
	for _, node := range nodes {
		node.Handle("eth_getBlockByNumber", func(call rpctest.Call) (any, error) {
			release, err := gate.Acquire(call.Context)
			if err != nil {
				return nil, err
			}
			release()
			if calls.Add(1) == 4 {
				close(ready)
			}
			select {
			case <-ready:
				return raw, nil
			case <-call.Context.Done():
				return nil, call.Context.Err()
			}
		})
	}
	var events atomic.Int32
	stage := NewReferenceStage(ReferenceStageConfig{Pool: equivPool(t, nodes), ProcessingGate: gate, Recorder: standaloneRecorder(func(observe.DecisionEvent) {
		events.Add(1)
		probe, cancel := context.WithTimeout(t.Context(), 3*time.Second)
		defer cancel()
		release, err := gate.Acquire(probe)
		if err != nil {
			t.Errorf("standalone recorder could not acquire D: %v", err)
			return
		}
		release()
	})})
	service := NewReferenceService(stage, adjudication.Corroboration{Floor: 2})
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	var workers sync.WaitGroup
	for _, cap := range []int64{64, 4096} {
		workers.Go(func() {
			capture := sourcecapture.NewControlledCollector(sourcecapture.Config{BudgetBytes: 1 << 20}, true)
			limits := standaloneServiceLimits()
			limits.ReferenceResponseLimit, limits.EvidenceCollector = cap, capture
			ref, err := service.ReferenceForTagBounded(sourcecapture.WithCollector(ctx, capture), "latest", limits)
			if ref.Adjudication.Basis != 2 || ref.Adjudication.Required != 2 || len(ref.Sources) != 2 {
				t.Errorf("concurrent service lost frozen basis: %+v/%v", ref, err)
			}
			if cap == 64 {
				var body *transport.BodyLimitError
				if !errors.Is(err, rpc.ErrMemoryBudget) || !errors.As(err, &body) || body.Limit != cap || ref.Adjudication.Reason != rpc.ReasonResourceLimit || ref.Status != rpc.Unknown {
					t.Errorf("small standalone cap lost local cause: %+v/%v", ref, err)
				}
			} else if err != nil || ref.Status != rpc.Corroborated || ref.Hash != hash {
				t.Errorf("large standalone call contaminated: %+v/%v", ref, err)
			}
			if evidence := capture.Snapshot(); len(evidence.Raw) < 2 || evidence.Dropped != 0 {
				t.Errorf("standalone capture missing received records: %+v", evidence)
			}
		})
	}
	workers.Wait()
	if calls.Load() != 4 || events.Load() != 2 || len(gate.slots) != 0 || stage.strict.responseLimit != 0 || stage.strict.identityResponseLimit != 0 {
		t.Fatalf("concurrent stage changed ownership: calls=%d events=%d held=%d", calls.Load(), events.Load(), len(gate.slots))
	}
	for _, source := range stage.pool.VotingMembers() {
		if health := source.Health(); health.Successes != 1 || health.Failures != 0 {
			t.Fatalf("local cap changed transport health: %+v", health)
		}
	}
}

func TestReferenceServiceBoundedCanceledBasisWaitDoesNotDispatch(t *testing.T) {
	nodes := equivFleet(t)
	gate := newProcessingGate(1)
	held, err := gate.Acquire(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer held()
	queued := make(chan struct{})
	stage := NewReferenceStage(ReferenceStageConfig{Pool: equivPool(t, nodes), Recorder: observe.Nop, ProcessingGate: processingGateFunc(func(ctx context.Context) (func(), error) {
		close(queued)
		return gate.Acquire(ctx)
	})})
	service := NewReferenceService(stage, adjudication.Corroboration{Floor: 2})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	type completed struct {
		ref rpc.ReferenceEvidence
		err error
	}
	done := make(chan completed, 1)
	go func() {
		ref, err := service.ReferenceForTagBounded(ctx, "latest", standaloneServiceLimits())
		done <- completed{ref, err}
	}()
	select {
	case <-queued:
	case <-time.After(3 * time.Second):
		t.Fatal("standalone basis did not wait for D")
	}
	cancel()
	select {
	case got := <-done:
		if !errors.Is(got.err, context.Canceled) || !reflect.DeepEqual(got.ref, rpc.ReferenceEvidence{}) {
			t.Fatalf("canceled basis formed reference: %+v/%v", got.ref, got.err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("canceled basis wait did not exit")
	}
	for _, node := range nodes {
		if len(node.Calls()) != 0 {
			t.Fatal("canceled basis wait performed network")
		}
	}
	held()
	if len(gate.slots) != 0 {
		t.Fatal("canceled basis wait retained D")
	}
}

func TestReferenceServiceBoundedAncestorKeepsReferenceCeilingAndCapture(t *testing.T) {
	parent, parentHash := equivHeader(t, 100, "0x1")
	middle, middleHash := equivHeader(t, 101, parentHash)
	child, _ := equivHeader(t, 102, middleHash)
	nodes := equivFleet(t, rpctest.Value(child), rpctest.Value(parent))
	gate := newProcessingGate(1)
	var dependencies atomic.Int32
	for _, node := range nodes {
		node.Handle("eth_getBlockByHash", func(call rpctest.Call) (any, error) {
			release, err := gate.Acquire(call.Context)
			if err != nil {
				return nil, err
			}
			release()
			dependencies.Add(1)
			if len(call.Params) != 2 || string(call.Params[0]) != `"`+middleHash+`"` || string(call.Params[1]) != "false" {
				return nil, rpctest.RPCError(-32602, "unexpected ancestor")
			}
			return middle, nil
		})
	}
	stage := NewReferenceStage(ReferenceStageConfig{Pool: equivPool(t, nodes), Recorder: observe.Nop, ProcessingGate: gate})
	service := NewReferenceService(stage, adjudication.Corroboration{Floor: 2})
	capture := sourcecapture.NewControlledCollector(sourcecapture.Config{BudgetBytes: 1 << 20}, true)
	limits := standaloneServiceLimits()
	limits.EvidenceCollector, limits.DependencyResponseLimit = capture, 16
	ctx, cancel := context.WithTimeout(sourcecapture.WithCollector(t.Context(), capture), 5*time.Second)
	defer cancel()
	ref, err := service.ReferenceForTagBounded(ctx, "latest", limits)
	if err != nil || ref.Status != rpc.Corroborated || ref.Hash != parentHash || ref.Height != 100 || len(ref.Support) != 2 || dependencies.Load() == 0 || len(gate.slots) != 0 {
		t.Fatalf("standalone ancestor lost its reference ceiling: %+v/%v dependencies=%d", ref, err, dependencies.Load())
	}
	var initial, dependency int
	for _, item := range capture.Snapshot().Raw {
		switch item.Stage {
		case "response":
			initial++
		case "dependency":
			dependency++
		}
	}
	if initial != 2 || dependency == 0 || capture.Snapshot().Dropped != 0 {
		t.Fatalf("standalone ancestor evidence missing: initial=%d dependency=%d", initial, dependency)
	}
}
