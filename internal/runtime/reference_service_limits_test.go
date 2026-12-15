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

func testReceiveLimits() read.ReceiveLimits {
	return read.ReceiveLimits{
		Request: adjudication.RequestLimits{
			MaxBytes:        MaxRequestBytes,
			MaxItems:        16384,
			MaxDepth:        32,
			MaxDependencies: 1024,
		},
		ResponseLimit:            64 << 10,
		IdentityResponseLimit:    512,
		ReferenceResponseLimit:   64 << 10,
		DependencyResponseLimit:  8 << 20,
		MaxRetainedResponseBytes: 32 << 20,
	}
}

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
				bounded, boundedErr := service.Establish(t.Context(), strings.ToUpper(tag), standaloneServiceLimits())
				for i, node := range nodes {
					if delta := len(node.Calls()); delta != 1 {
						t.Fatalf("bounded reference made %d new requests at source %d", delta, i)
					}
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
	for _, kind := range []string{"canceled", "closed", "identity", "reference", "long tag"} {
		t.Run(kind, func(t *testing.T) {
			nodes := equivFleet(t)
			p := equivPool(t, nodes)
			stage := NewReferenceStage(ReferenceStageConfig{Pool: p, Recorder: observe.Nop})
			service := NewReferenceService(stage, adjudication.Corroboration{Floor: 2})
			ctx, limits := t.Context(), standaloneServiceLimits()
			tag, want := "latest", rpc.ErrInvalidRequest
			switch kind {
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
			ref, err := service.Establish(ctx, tag, limits)
			if !errors.Is(err, want) || !reflect.DeepEqual(ref, rpc.ReferenceEvidence{}) {
				t.Fatalf("rejection copied basis or lost cause: %+v/%v", ref, err)
			}
			if len(err.Error()) > 512 {
				t.Fatal("bounded rejection retained arbitrary tag text")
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
	ref, err := service.Establish(t.Context(), "unknown", standaloneServiceLimits())
	if !errors.Is(err, rpc.ErrInvalidRequest) || ref.Hash != "" {
		t.Fatalf("bounded tag accepted unknown intent: %+v/%v", ref, err)
	}
	ref, err = service.Establish(t.Context(), "latest", read.ReceiveLimits{})
	if !errors.Is(err, rpc.ErrInvalidRequest) || ref.Hash != "" {
		t.Fatalf("zero limits bypassed bounded check: %+v/%v", ref, err)
	}
	for _, node := range nodes {
		if len(node.Calls()) != 0 {
			t.Fatal("rejected establish reached network")
		}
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
	ref, err := service.Establish(t.Context(), "safe", limits)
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
	ref, err = service.Establish(t.Context(), "safe", standaloneServiceLimits())
	if err != nil || ref.Status != rpc.Corroborated || ref.Hash == "" {
		t.Fatalf("identity local refusal poisoned service: %+v/%v", ref, err)
	}
}

type standaloneRecorder func(observe.DecisionEvent)

func (f standaloneRecorder) RecordDecision(event observe.DecisionEvent) { f(event) }

func TestReferenceServiceBoundedCaptureAndConcurrentCeilings(t *testing.T) {
	raw, hash := equivHeader(t, 100, "0x1")
	ready := make(chan struct{})
	var calls atomic.Int32
	nodes := equivFleet(t, rpctest.Value(raw), rpctest.Value(raw))
	for _, node := range nodes {
		node.Handle("eth_getBlockByNumber", func(call rpctest.Call) (any, error) {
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
	stage := NewReferenceStage(ReferenceStageConfig{Pool: equivPool(t, nodes), Recorder: standaloneRecorder(func(observe.DecisionEvent) {
		events.Add(1)
	})})
	service := NewReferenceService(stage, adjudication.Corroboration{Floor: 2})
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	var workers sync.WaitGroup
	for _, cap := range []int64{64, 4096} {
		workers.Go(func() {
			capture := sourcecapture.New(sourcecapture.Config{BudgetBytes: 1 << 20})
			limits := standaloneServiceLimits()
			limits.ReferenceResponseLimit = cap
			ref, err := service.Establish(sourcecapture.WithCapture(ctx, capture), "latest", limits)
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
	if calls.Load() != 4 || events.Load() != 2 || stage.strict.responseLimit != 0 || stage.strict.identityResponseLimit != 0 {
		t.Fatalf("concurrent stage changed ownership: calls=%d events=%d", calls.Load(), events.Load())
	}
	for _, source := range stage.pool.VotingMembers() {
		if health := source.Health(); health.Successes != 1 || health.Failures != 0 {
			t.Fatalf("local cap changed transport health: %+v", health)
		}
	}
}

func TestReferenceServiceBoundedAncestorKeepsReferenceCeilingAndCapture(t *testing.T) {
	parent, parentHash := equivHeader(t, 100, "0x1")
	middle, middleHash := equivHeader(t, 101, parentHash)
	child, _ := equivHeader(t, 102, middleHash)
	nodes := equivFleet(t, rpctest.Value(child), rpctest.Value(parent))
	var dependencies atomic.Int32
	for _, node := range nodes {
		node.Handle("eth_getBlockByHash", func(call rpctest.Call) (any, error) {
			dependencies.Add(1)
			if len(call.Params) != 2 || string(call.Params[0]) != `"`+middleHash+`"` || string(call.Params[1]) != "false" {
				return nil, rpctest.RPCError(-32602, "unexpected ancestor")
			}
			return middle, nil
		})
	}
	stage := NewReferenceStage(ReferenceStageConfig{Pool: equivPool(t, nodes), Recorder: observe.Nop})
	service := NewReferenceService(stage, adjudication.Corroboration{Floor: 2})
	capture := sourcecapture.New(sourcecapture.Config{BudgetBytes: 1 << 20})
	limits := standaloneServiceLimits()
	limits.DependencyResponseLimit = 16
	ctx, cancel := context.WithTimeout(sourcecapture.WithCapture(t.Context(), capture), 5*time.Second)
	defer cancel()
	ref, err := service.Establish(ctx, "latest", limits)
	if err != nil || ref.Status != rpc.Corroborated || ref.Hash != parentHash || ref.Height != 100 || len(ref.Support) != 2 || dependencies.Load() == 0 {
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
