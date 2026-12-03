package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/codermaybe/ethguard/internal/chainpath"
	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/internal/rpccall/read"
	"github.com/codermaybe/ethguard/internal/sources/pool"
	"github.com/codermaybe/ethguard/internal/sources/transport"
	nativehttp "github.com/codermaybe/ethguard/internal/sources/transport/http"
	"github.com/codermaybe/ethguard/observe"
	"github.com/codermaybe/ethguard/rpc"
	"github.com/codermaybe/ethguard/rpctest"
)

func boundedReferenceInvocation(ctx context.Context, stage *ReferenceStage) adjudication.Invocation {
	return facadeInvocation(ctx, stage.memberRefs(), adjudication.Corroboration{Mode: rpc.CorroborationMajority, Floor: 3})
}

func assertReferenceBodyLimit(t *testing.T, err error, limit int64) {
	t.Helper()
	var body *transport.BodyLimitError
	if !errors.Is(err, rpc.ErrMemoryBudget) || !errors.Is(err, transport.ErrBodyTooLarge) || !errors.As(err, &body) || body.Source != transport.LocalMethodCap || body.Limit != limit || errors.Is(err, pool.ErrAllSourcesDown) {
		t.Fatalf("reference lost actual local ceiling %d: %v", limit, err)
	}
}

func TestReferenceCallLimitsConcurrentIsolationAndOrdinaryFallback(t *testing.T) {
	raw, hash := equivHeader(t, 100, "0x1")
	ready := make(chan struct{})
	var mu sync.Mutex
	entered := 0
	nodes := equivFleet(t)
	for _, node := range nodes {
		node.Handle("eth_getBlockByNumber", func(call rpctest.Call) (any, error) {
			mu.Lock()
			entered++
			if entered == 6 {
				close(ready)
			}
			mu.Unlock()
			select {
			case <-ready:
				return raw, nil
			case <-call.Context.Done():
				return nil, call.Context.Err()
			}
		})
	}
	p := equivPool(t, nodes)
	stage := NewReferenceStage(ReferenceStageConfig{Pool: p, Recorder: observe.Nop, ResponseLimit: 123})
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	type completed struct {
		limit int64
		ref   *rpc.ReferenceEvidence
		err   error
	}
	finished := make(chan completed, 2)
	for _, limit := range []int64{64, int64(len(raw) + 512)} {
		go func() {
			// The reference override can be larger than the business ceiling.
			limits := read.ReceiveLimits{ResponseLimit: 32, IdentityResponseLimit: 512, ReferenceResponseLimit: limit}
			ref, err := stage.EstablishBounded(ctx, boundedReferenceInvocation(ctx, stage), rpc.ReferenceRequest{Kind: rpc.ReferenceLatest}, limits)
			finished <- completed{limit, ref, err}
		}()
	}
	for range 2 {
		result := <-finished
		if result.ref == nil || len(result.ref.Sources) != 3 || result.ref.Adjudication.Basis != 3 || result.ref.Adjudication.Required != 3 {
			t.Fatalf("lost reference facts: %+v", result)
		}
		if result.limit == 64 {
			assertReferenceBodyLimit(t, result.err, 64)
			if result.ref.Status != rpc.Unknown || result.ref.Adjudication.Reason != rpc.ReasonResourceLimit {
				t.Fatalf("local reference became another failure: %+v", result.ref)
			}
		} else if result.err != nil || result.ref.Status != rpc.Corroborated || result.ref.Hash != hash {
			t.Fatalf("large reference was contaminated by small call: %+v / %v", result.ref, result.err)
		}
	}
	if stage.strict.responseLimit != 123 || stage.strict.identityResponseLimit != 0 {
		t.Fatal("bounded reference mutated shared configuration")
	}
	// Older two-cap callers use the business ceiling for reference replies.
	fallback, fallbackErr := stage.EstablishBounded(ctx, boundedReferenceInvocation(ctx, stage), rpc.ReferenceRequest{Kind: rpc.ReferenceLatest}, read.ReceiveLimits{ResponseLimit: int64(len(raw) + 512), IdentityResponseLimit: 512})
	if fallbackErr != nil || fallback == nil || fallback.Hash != hash {
		t.Fatalf("reference zero override did not fall back to business cap: %+v / %v", fallback, fallbackErr)
	}
	// All-zero is the ordinary path and still uses the configured 123 cap.
	ref, err := stage.EstablishBounded(ctx, boundedReferenceInvocation(ctx, stage), rpc.ReferenceRequest{Kind: rpc.ReferenceLatest}, read.ReceiveLimits{})
	assertReferenceBodyLimit(t, err, 123)
	if ref == nil || ref.Adjudication.Reason != rpc.ReasonResourceLimit {
		t.Fatalf("ordinary fallback lost local failure: %+v", ref)
	}
	for _, node := range nodes {
		assertReferenceCallCount(t, node, "eth_getBlockByNumber", 4)
	}
}

func TestReferenceCallLimitsIdentityBeforeHead(t *testing.T) {
	nodes := equivFleet(t)
	members := make([]pool.Member, len(nodes))
	for i, node := range nodes {
		members[i] = pool.Member{Name: fmt.Sprintf("source-%d", i), URL: node.URL()}
	}
	p, err := pool.NewWithMembers(1, members, pool.WithDialer(nativehttp.NewDialer()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Close)
	stage := NewReferenceStage(ReferenceStageConfig{Pool: p, Recorder: observe.Nop})
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	ref, err := stage.EstablishBounded(ctx, boundedReferenceInvocation(ctx, stage), rpc.ReferenceRequest{Kind: rpc.ReferenceLatest}, read.ReceiveLimits{ResponseLimit: 4096, IdentityResponseLimit: 16, ReferenceResponseLimit: 8192})
	assertReferenceBodyLimit(t, err, 16)
	if ref == nil || ref.Status != rpc.Unknown || ref.Adjudication.Reason != rpc.ReasonResourceLimit || len(ref.Sources) != 3 {
		t.Fatalf("identity refusal lost frozen facts: %+v", ref)
	}
	for i, node := range nodes {
		assertReferenceCallCount(t, node, "eth_chainId", 1)
		assertReferenceCallCount(t, node, "eth_getBlockByNumber", 0)
		if h := p.VotingMembers()[i].Health(); h.Successes != 0 || h.Failures != 0 {
			t.Fatalf("identity refusal changed health: %+v", h)
		}
	}
}

func TestReferenceCallLimitsRangeKeepsLowerEndpoint(t *testing.T) {
	lower, hash := equivHeader(t, 100, "0x1")
	upper, _ := equivHeader(t, 101, hash)
	limit := int64(max(len(lower), len(upper)) + 512)
	large := largeReferenceReply(t, upper, limit)
	nodes := equivFleet(t)
	for i, node := range nodes {
		node.Handle("eth_getBlockByNumber", func(call rpctest.Call) (any, error) {
			if string(call.Params[0]) == `"0x64"` {
				return lower, nil
			}
			if string(call.Params[0]) == `"0x65"` {
				if i == 0 {
					return large, nil
				}
				return upper, nil
			}
			return nil, rpctest.RPCError(-32602, "unexpected endpoint")
		})
	}
	p := equivPool(t, nodes)
	stage := NewReferenceStage(ReferenceStageConfig{Pool: p, Recorder: observe.Nop})
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	limits := read.ReceiveLimits{ResponseLimit: 32, IdentityResponseLimit: 512, ReferenceResponseLimit: limit}
	ref, err := stage.EstablishBounded(ctx, boundedReferenceInvocation(ctx, stage), rpc.ReferenceRequest{Kind: rpc.ReferenceHeight, Height: 100, RangeEnd: &rpc.ReferenceRequest{Kind: rpc.ReferenceHeight, Height: 101}}, limits)
	assertReferenceBodyLimit(t, err, limit)
	if ref == nil || ref.Status != rpc.Corroborated || ref.Hash != hash || ref.RangeEnd == nil || ref.RangeEnd.Status != rpc.Unknown || ref.RangeEnd.Adjudication.Reason != rpc.ReasonResourceLimit || len(ref.RangeEnd.Support) != 2 {
		t.Fatalf("bounded range erased an established endpoint: %+v / %v", ref, err)
	}
	for i, node := range nodes {
		assertReferenceCallCount(t, node, "eth_getBlockByNumber", 2)
		h := p.VotingMembers()[i].Health()
		want := uint64(2)
		if i == 0 {
			want = 1
		}
		if h.Successes != want || h.Failures != 0 {
			t.Fatalf("range health: %+v", h)
		}
	}
}

func TestReferenceCallLimitsParentFailureAndStablePath(t *testing.T) {
	parent, parentHash := equivHeader(t, 100, "0x1")
	middle, middleHash := equivHeader(t, 101, parentHash)
	child, _ := equivHeader(t, 102, middleHash)
	other, otherHash := equivHeader(t, 100, "0x2")
	limit := int64(max(len(parent), len(child), len(other)) + 512)
	large := largeReferenceReply(t, middle, limit)
	for _, stable := range []bool{false, true} {
		t.Run(fmt.Sprintf("stable=%v", stable), func(t *testing.T) {
			// Different observed heights force an actual parent object request.
			// The fetched parent either proves a common path or remains unavailable.
			nodes := equivFleet(t, rpctest.Value(child), rpctest.Value(parent), rpctest.Value(other))
			ready := make(chan struct{})
			var entered atomic.Int32
			for i, node := range nodes {
				head := []json.RawMessage{child, parent, other}[i]
				node.Handle("eth_getBlockByNumber", func(call rpctest.Call) (any, error) {
					if entered.Add(1) == 3 {
						close(ready)
					}
					select {
					case <-ready:
						return head, nil
					case <-call.Context.Done():
						return nil, call.Context.Err()
					}
				})
				node.Handle("eth_getBlockByHash", func(call rpctest.Call) (any, error) {
					if len(call.Params) != 2 || string(call.Params[1]) != "false" {
						return nil, rpctest.RPCError(-32602, "invalid parent arguments")
					}
					if string(call.Params[0]) == `"`+middleHash+`"` {
						if stable && i == 1 {
							return middle, nil
						}
						return large, nil
					}
					// Other frontiers are genuine provider failures, not local votes.
					return nil, rpctest.RPCError(-32000, "unavailable ancestor "+otherHash)
				})
			}
			p := equivPool(t, nodes)
			gate := newProcessingGate(1)
			t.Cleanup(func() {
				if len(gate.slots) != 0 {
					t.Error("reference parent processing permit leaked")
				}
			})
			stage := NewReferenceStage(ReferenceStageConfig{Pool: p, Recorder: observe.Nop, ProcessingGate: gate})
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			rule := adjudication.Corroboration{Mode: rpc.CorroborationMajority, Floor: 2}
			inv := facadeInvocation(ctx, stage.memberRefs(), rule)
			ref, err := stage.EstablishBounded(ctx, inv, rpc.ReferenceRequest{Kind: rpc.ReferenceLatest}, read.ReceiveLimits{ResponseLimit: 32, IdentityResponseLimit: 512, ReferenceResponseLimit: limit})
			if stable {
				if err != nil || ref == nil || ref.Status != rpc.Corroborated || ref.Hash != parentHash || ref.Height != 100 {
					t.Fatalf("available path lost to local supplier refusal: %+v / %v", ref, err)
				}
			} else {
				assertReferenceBodyLimit(t, err, limit)
				if errors.Is(err, rpc.ErrConflict) || ref == nil || ref.Status != rpc.Unknown || ref.Adjudication.Reason != rpc.ReasonResourceLimit {
					t.Fatalf("missing parent became a tips conflict: %+v / %v", ref, err)
				}
				seen := make(map[string]bool)
				for _, fault := range ref.SourceFaults {
					if errors.Is(fault.Err, rpc.ErrMemoryBudget) {
						seen[fault.Source.ID] = true
					}
				}
				if len(seen) != 3 {
					t.Fatalf("parent supplier faults lost: %+v", ref.SourceFaults)
				}
			}
			for i, node := range nodes {
				assertReferenceCallCount(t, node, "eth_getBlockByNumber", 1)
				h := p.VotingMembers()[i].Health()
				if h.Failures != 0 || h.Successes > 1 || (!stable || i < 2) && h.Successes != 1 {
					t.Fatalf("dependency charged source %d health: %+v", i, h)
				}
			}
		})
	}
}

func TestReferenceParentRefusalClassification(t *testing.T) {
	local := &transport.BodyLimitError{Limit: 64, Source: transport.LocalMethodCap}
	for _, err := range []error{context.Canceled, context.DeadlineExceeded, rpc.ErrDecisionComplete, transport.ErrBoundedReadUnsupported, &transport.BodyLimitError{Limit: 64, Source: transport.WireLimit}, rpctest.RPCError(3, "provider rejection"), referenceHTTPFailure{local}, errors.Join(local, context.Canceled), errors.Join(local, transport.ErrBoundedReadUnsupported), errors.Join(local, rpc.ErrDecisionComplete)} {
		if referenceParentRefusal(err) != nil {
			t.Fatalf("provider or cancellation became local: %v", err)
		}
	}
	if referenceParentRefusal(local) == nil || referenceParentRefusal(errors.Join(local, rpc.ErrInvalidOutcome)) == nil {
		t.Fatal("actual local/internal refusal disappeared")
	}
}

func TestReferenceSuccessfulParentRefusalDoesNotCreateUnknownKnowledge(t *testing.T) {
	local := &transport.BodyLimitError{Limit: 64, Source: transport.LocalMethodCap}
	parent, _ := equivHeader(t, 100, "0x1")
	node, err := decodeReferenceNode(parent)
	if err != nil {
		t.Fatal(err)
	}
	round := commonHeadRound{objects: make(map[string]chainpath.PathNode)}
	round.recordParentLookup(node, []rpc.SourceFault{{Source: rpc.SourceRef{ID: "local-supplier"}, Err: local}}, nil)
	if round.parentResource != nil || len(round.parentFaults) != 1 || round.objects[node.Hash] != node {
		t.Fatalf("known parent retained a false resource-unknown vote: %+v", round)
	}
	// A later ordinary failure cannot turn those diagnostic-only supplier
	// omissions into a resource error for a fully known divergent path.
	round.recordParentLookup(chainpath.PathNode{}, nil, rpc.ErrConflict)
	if round.parentResource != nil {
		t.Fatal("supplier refusal poisoned later real conflict")
	}
}

type referenceHTTPFailure struct{ error }

func (referenceHTTPFailure) HTTPStatusCode() int { return 503 }
func (e referenceHTTPFailure) Unwrap() error     { return e.error }
