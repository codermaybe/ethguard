package read

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/internal/rpccall/sourcecapture"
	"github.com/codermaybe/ethguard/internal/sources/pool"
	"github.com/codermaybe/ethguard/internal/sources/transport"
	nativehttp "github.com/codermaybe/ethguard/internal/sources/transport/http"
	"github.com/codermaybe/ethguard/internal/verification/testkit/adjudicationfixture"
	"github.com/codermaybe/ethguard/rpc"
	"github.com/codermaybe/ethguard/rpctest"
)

type limitsReferenceStage struct {
	scriptedStage
	received []ReceiveLimits
}

func (s *limitsReferenceStage) Establish(ctx context.Context, in adjudication.Basis, req rpc.ReferenceRequest, limits ReceiveLimits) (*rpc.ReferenceEvidence, error) {
	s.received = append(s.received, limits)
	return s.scriptedStage.Establish(ctx, in, req, limits)
}

func TestDependencyLimitsEffectiveCeilingsAndInvalidPreflight(t *testing.T) {
	limits := ReceiveLimits{ResponseLimit: 1024, IdentityResponseLimit: 256}
	if limits.ReferenceCeiling() != 1024 || limits.DependencyCeiling() != 1024 {
		t.Fatal("legacy two-cap fallback changed")
	}
	limits.ReferenceResponseLimit, limits.DependencyResponseLimit = 2048, 512
	if limits.ReferenceCeiling() != 2048 || limits.DependencyCeiling() != 512 {
		t.Fatal("explicit ceilings ignored")
	}
	for _, bad := range []ReceiveLimits{
		{ResponseLimit: 1024, IdentityResponseLimit: 256, ReferenceResponseLimit: -1},
		{ResponseLimit: 1024, IdentityResponseLimit: 256, DependencyResponseLimit: math.MaxInt64},
		{ResponseLimit: 1024, IdentityResponseLimit: 256, MaxRetainedResponseBytes: -1},
	} {
		p, _, dialer := receiveLimitsPool(t, 1)
		plan := receiveQuantityPlan(t)
		_, err := New(p, adjudication.Corroboration{Floor: 1}).ExecutePlan(t.Context(), rpc.Request{Method: plan.Method}, plan, true, bad)
		if !errors.Is(err, rpc.ErrInvalidRequest) || dialer.dials.Load() != 0 {
			t.Fatalf("invalid ceiling reached network: %v", err)
		}
	}
}

func TestDependencyLimitsBoundedReferencePortAndResourceFacts(t *testing.T) {
	for _, failure := range []bool{false, true} {
		p, _, dialer := receiveLimitsPool(t, 1)
		limits := ReceiveLimits{ResponseLimit: 2048, IdentityResponseLimit: 128, ReferenceResponseLimit: 512, DependencyResponseLimit: 256, MaxRetainedResponseBytes: 1024}
		local := &transport.BodyLimitError{Limit: 512, Source: transport.LocalMethodCap}
		stage := &limitsReferenceStage{scriptedStage: scriptedStage{ref: rpc.ReferenceEvidence{Hash: "0xabc", Height: 3, Status: rpc.Corroborated}}}
		if failure {
			stage.err = local
			stage.failEvidence = &rpc.ReferenceEvidence{Tag: "latest", Adjudication: rpc.Adjudication{Reason: rpc.ReasonResourceLimit}}
		}
		snap := adjudication.Corroboration{Floor: 1}
		state := &invocationState{ctx: t.Context(), limits: limits, basis: testInvocation(snap, p.VotingMembers()), plan: &adjudication.ReadPlan{Reference: adjudication.ReferenceSpec{ImplicitTag: "latest"}}}
		a := New(p, snap, WithReferenceStage(stage))
		exit := a.establishPlannedReference(state, time.Now(), rpc.Request{Method: "m"}, rpc.ReferenceRequest{Kind: rpc.ReferenceLatest})
		if len(stage.received) != 1 || stage.received[0] != limits || dialer.dials.Load() != 0 {
			t.Fatal("reference port lost limits or sent business")
		}
		if failure {
			if exit == nil || !errors.Is(exit.err, local) || exit.decision.Adjudication.Reason != rpc.ReasonResourceLimit || exit.decision.Reference == nil || exit.decision.Prepared != nil {
				t.Fatalf("reference local failure lost facts: %+v", exit)
			}
		} else if exit != nil || state.reference == nil || state.reference.Hash != "0xabc" {
			t.Fatalf("reference capability failed: %+v", exit)
		}
	}
}

func TestDependencyLimitsSameSourceUsesBothCeilings(t *testing.T) {
	p, peer, _ := receiveLimitsPool(t, 1)
	state := &invocationState{ctx: t.Context(), limits: ReceiveLimits{ResponseLimit: 1024, IdentityResponseLimit: 128, DependencyResponseLimit: 256}, slots: []memberSlot{{Emission: pool.Emission{Src: p.VotingMembers()[0]}}}}
	raw, err := New(p, adjudication.Corroboration{Floor: 1}).sameSourceCaller(state, 0)(t.Context(), "dependency", nil)
	if err != nil || string(raw) != `"0x1"` || len(peer.businessCaps) != 1 || peer.businessCaps[0] != 256 || len(peer.identityCaps) != 1 || peer.identityCaps[0] != 128 || peer.legacyCalls.Load() != 0 || peer.legacyProbes.Load() != 0 {
		t.Fatalf("same-source caps lost: %s %v caps=%v/%v", raw, err, peer.businessCaps, peer.identityCaps)
	}
}

func TestDependencyLimitsCompositeHTTPRejectsBeforeNextAppend(t *testing.T) {
	node := rpctest.NewNode(1)
	t.Cleanup(node.Close)
	node.Handle("chunk", rpctest.Value(strings.Repeat("x", 70)))
	p := fixedPoolWith(t, 1, nil, pool.Member{Name: "s", URL: node.URL(), Dialer: nativehttp.NewDialer()})
	snap := adjudication.Corroboration{Floor: 1}
	var appended atomic.Int32
	plan := &adjudication.ReadPlan{Method: "m", Engine: adjudicationfixture.Strict(rpc.EncodeCanonicalJSON), Read: func(ctx context.Context, _ rpc.Request, _ *rpc.ReferenceEvidence, call rpc.AdmissionCaller) (json.RawMessage, rpc.Interpretation, error) {
		var chunks []json.RawMessage
		for range 3 {
			raw, err := call(ctx, "chunk", nil)
			if err != nil {
				return nil, rpc.Interpretation{}, err
			}
			chunks = append(chunks, raw)
			appended.Add(1)
		}
		raw, err := json.Marshal(chunks)
		return raw, rpc.Interpretation{}, err
	}}
	state := &invocationState{ctx: t.Context(), plan: plan, basis: testInvocation(snap, p.VotingMembers()), preparedMethod: "m", reference: &rpc.ReferenceEvidence{Hash: "0xabc"}, limits: ReceiveLimits{ResponseLimit: 1024, IdentityResponseLimit: 128, DependencyResponseLimit: 256, MaxRetainedResponseBytes: 200}}
	a := New(p, snap)
	a.observe(state, p.VotingMembers())
	if exit := a.resolvePhase(state, time.Now()); exit != nil {
		t.Fatal(exit.err)
	}
	d, err := state.resolveValue()
	var limit *transport.BodyLimitError
	if !errors.Is(err, rpc.ErrMemoryBudget) || !errors.As(err, &limit) || limit.Limit != 56 || appended.Load() != 2 || d.Adjudication.Reason != rpc.ReasonResourceLimit || d.Value != nil {
		t.Fatalf("composite retained past budget: %+v %v appended=%d", d, err, appended.Load())
	}
	business := 0
	for _, call := range node.Calls() {
		if call.Method == "chunk" {
			business++
		}
	}
	if business != 3 {
		t.Fatalf("local cap retried: %v", node.Calls())
	}
	if h := p.VotingMembers()[0].Health(); h.Successes != 0 || h.Failures != 0 {
		t.Fatalf("local composite charged health: %+v", h)
	}
}

// HTTP caps include the JSON-RPC envelope, while retention counts only result
// tokens. Keep those byte boundaries separate rather than using a cap recorder.
func TestDependencyLimitsHTTPExactBoundaries(t *testing.T) {
	const small = `"0x1"`
	const large = `"` + "xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx" + `"`
	bodyBytes := func(raw string) int64 {
		// These calls use single-digit IDs; rpctest marshals this envelope and
		// appends a newline. Field order does not change its byte count.
		return int64(len(`{"jsonrpc":"2.0","id":2,"result":` + raw + "}\n"))
	}
	for _, tc := range []struct {
		name                 string
		chunks               []string
		dependency, retained int64
		result               string
		wantLimit            int64
		accepted             int32
	}{
		{name: "single-exact", chunks: []string{large}, dependency: bodyBytes(large), retained: 4096, result: small, accepted: 1},
		{name: "single-plus-one", chunks: []string{large[:len(large)-1] + `x"`}, dependency: bodyBytes(large), retained: 4096, wantLimit: bodyBytes(large)},
		{name: "remaining-exact", chunks: []string{large}, dependency: 1024, retained: bodyBytes(large), result: small, accepted: 1},
		{name: "remaining-plus-one", chunks: []string{large[:len(large)-1] + `x"`}, dependency: 1024, retained: bodyBytes(large), wantLimit: bodyBytes(large)},
		{name: "cumulative-exact", chunks: []string{small, large}, dependency: 1024, retained: int64(len(small)) + bodyBytes(large), result: small, accepted: 2},
		{name: "cumulative-plus-one", chunks: []string{small, large[:len(large)-1] + `x"`}, dependency: 1024, retained: int64(len(small)) + bodyBytes(large), wantLimit: bodyBytes(large), accepted: 1},
		{name: "final-exact", chunks: []string{small}, dependency: 1024, retained: 64, result: `"` + strings.Repeat("y", 62) + `"`, accepted: 1},
		{name: "final-plus-one", chunks: []string{small}, dependency: 1024, retained: 64, result: `"` + strings.Repeat("y", 63) + `"`, wantLimit: 64, accepted: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			node := rpctest.NewNode(1)
			t.Cleanup(node.Close)
			for i, raw := range tc.chunks {
				node.Return("chunk"+string(rune('a'+i)), json.RawMessage(raw))
			}
			p := fixedPoolWith(t, 1, nil, pool.Member{Name: "s", URL: node.URL(), Dialer: nativehttp.NewDialer()})
			snap := adjudication.Corroboration{Floor: 1}
			var accepted atomic.Int32
			plan := &adjudication.ReadPlan{Method: "m", Engine: adjudicationfixture.Strict(rpc.EncodeCanonicalJSON), Read: func(ctx context.Context, _ rpc.Request, _ *rpc.ReferenceEvidence, call rpc.AdmissionCaller) (json.RawMessage, rpc.Interpretation, error) {
				for i := range tc.chunks {
					if _, err := call(ctx, "chunk"+string(rune('a'+i)), nil); err != nil {
						return nil, rpc.Interpretation{}, err
					}
					accepted.Add(1)
				}
				return json.RawMessage(tc.result), rpc.Interpretation{}, nil
			}}
			limits := declaredReadLimits()
			limits.DependencyResponseLimit, limits.MaxRetainedResponseBytes = tc.dependency, tc.retained
			state := &invocationState{ctx: t.Context(), plan: plan, basis: testInvocation(snap, p.VotingMembers()), preparedMethod: "m", reference: &rpc.ReferenceEvidence{}, limits: limits}
			a := New(p, snap)
			a.observe(state, p.VotingMembers())
			if exit := a.resolvePhase(state, time.Now()); exit != nil {
				t.Fatal(exit.err)
			}
			d, err := state.resolveValue()
			if tc.wantLimit > 0 {
				var limit *transport.BodyLimitError
				if !errors.Is(err, rpc.ErrMemoryBudget) || !errors.As(err, &limit) || limit.Limit != tc.wantLimit || d.Value != nil || d.Adjudication.Reason != rpc.ReasonResourceLimit {
					t.Fatalf("byte refusal: %+v %v", d, err)
				}
			} else if err != nil || string(d.Value) != tc.result {
				t.Fatalf("exact boundary: %+v %v", d, err)
			}
			if accepted.Load() != tc.accepted {
				t.Fatalf("consumed %d chunks, want %d", accepted.Load(), tc.accepted)
			}
			business := 0
			for _, c := range node.Calls() {
				if c.Method != "eth_chainId" {
					business++
				}
			}
			if business != len(tc.chunks) {
				t.Fatalf("HTTP boundary retried or omitted a chunk: %v", node.Calls())
			}
			if tc.wantLimit > 0 {
				if h := p.VotingMembers()[0].Health(); h.Successes != 0 || h.Failures != 0 {
					t.Fatalf("local limit blamed source: %+v", h)
				}
			}
		})
	}
}

type dependencyTestGate func(context.Context) (func(), error)

func (f dependencyTestGate) Acquire(ctx context.Context) (func(), error) { return f(ctx) }

func TestDependencyLimitsReacquirePreservesCallFacts(t *testing.T) {
	for _, callFails := range []bool{false, true} {
		name := "success"
		if callFails {
			name = "call-error"
		}
		t.Run(name, func(t *testing.T) {
			node := rpctest.NewNode(1)
			t.Cleanup(node.Close)
			node.Handle("dependency", func(rpctest.Call) (any, error) {
				if callFails {
					return nil, rpctest.RPCError(-32001, "dependency failed")
				}
				return "0x1", nil
			})
			p := fixedPoolWith(t, 1, nil, pool.Member{Name: "s", URL: node.URL(), Dialer: nativehttp.NewDialer()})
			capture := sourcecapture.New(sourcecapture.Config{BudgetBytes: 1 << 20})
			ctx, cancel := context.WithCancelCause(t.Context())
			defer cancel(nil)
			cause := errors.New("D reacquisition canceled")
			state := &invocationState{ctx: ctx, limits: declaredReadLimits(), sourceCapture: capture}
			state.initializeMemberSlots(p.VotingMembers())
			acquired, released := 0, 0
			permit := &decodePermit{gate: dependencyTestGate(func(ctx context.Context) (func(), error) {
				acquired++
				if acquired == 1 {
					return func() { released++ }, nil
				}
				items := capture.Snapshot().Raw
				if released != 1 || len(items) != 1 || items[0].Stage != "dependency" || items[0].Method != "dependency" || items[0].Source != p.VotingMembers()[0].Ref() {
					t.Fatalf("reacquired before recording network fact: %+v releases=%d", items, released)
				}
				if callFails {
					if !strings.Contains(items[0].Error, "dependency failed") || len(items[0].Value) != 0 {
						t.Fatalf("lost call failure: %+v", items[0])
					}
				} else if items[0].Error != "" || string(items[0].Value) != `"0x1"` {
					t.Fatalf("lost successful call: %+v", items[0])
				}
				cancel(cause)
				return nil, pool.ContextError(ctx)
			})}
			if err := permit.acquire(ctx); err != nil {
				t.Fatal(err)
			}
			raw, err := New(p, adjudication.Corroboration{Floor: 1}).sameSourceCaller(state, 0, permit)(ctx, "dependency", nil)
			permit.releaseIfHeld()
			if len(raw) != 0 || acquired != 2 || released != 1 || permit.release != nil {
				t.Fatalf("raw consumed or D leaked: raw=%s acquired=%d released=%d err=%v", raw, acquired, released, err)
			}
			if callFails {
				var protocol interface{ ErrorCode() int }
				if !errors.As(err, &protocol) || protocol.ErrorCode() != -32001 || errors.Is(err, cause) {
					t.Fatalf("reacquire replaced original call error: %v", err)
				}
			} else if !errors.Is(err, context.Canceled) || !errors.Is(err, cause) {
				t.Fatalf("successful raw escaped failed reacquire: %v", err)
			}
			if state.slots[0].dependencyUsage.calls != 1 || len(node.Calls()) != 2 {
				t.Fatalf("logical call duplicated: %v", node.Calls())
			}
		})
	}
}

func TestDependencyLimitsPreflightKeepsDecodePermit(t *testing.T) {
	for _, canceled := range []bool{false, true} {
		node := rpctest.NewNode(1)
		p := fixedPoolWith(t, 1, nil, pool.Member{Name: "s", URL: node.URL(), Dialer: nativehttp.NewDialer()})
		ctx, cancel := context.WithCancelCause(t.Context())
		cause := errors.New("caller stopped")
		limits := declaredReadLimits()
		limits.Request.MaxDependencies = 0
		if canceled {
			cancel(cause)
		}
		state := &invocationState{ctx: ctx, limits: limits, sourceCapture: sourcecapture.New(sourcecapture.Config{BudgetBytes: 4096})}
		state.initializeMemberSlots(p.VotingMembers())
		released := 0
		permit := &decodePermit{release: func() { released++ }, gate: dependencyTestGate(func(context.Context) (func(), error) { t.Fatal("preflight rejection reacquired D"); return nil, nil })}
		_, err := New(p, adjudication.Corroboration{Floor: 1}).sameSourceCaller(state, 0, permit)(ctx, "forbidden", nil)
		if canceled {
			if !errors.Is(err, context.Canceled) || !errors.Is(err, cause) || errors.Is(err, rpc.ErrMemoryBudget) {
				t.Fatalf("cancellation lost to quota: %v", err)
			}
		} else if !errors.Is(err, rpc.ErrMemoryBudget) {
			t.Fatalf("zero count: %v", err)
		}
		if released != 0 || permit.release == nil || len(node.Calls()) != 0 || state.slots[0].dependencyUsage.calls != 0 || len(state.sourceCapture.Snapshot().Raw) != 0 {
			t.Fatal("preflight performed network work or yielded D")
		}
		permit.releaseIfHeld()
		cancel(nil)
		node.Close()
	}
}

func TestDependencyLimitsCompositeCanceledBeforeClaim(t *testing.T) {
	node := rpctest.NewNode(1)
	t.Cleanup(node.Close)
	p := fixedPoolWith(t, 1, nil, pool.Member{Name: "s", URL: node.URL(), Dialer: nativehttp.NewDialer()})
	cause := errors.New("composite dependency canceled")
	capture := sourcecapture.New(sourcecapture.Config{BudgetBytes: 4096})
	plan := &adjudication.ReadPlan{Method: "m", Engine: adjudicationfixture.Strict(rpc.EncodeCanonicalJSON), Read: func(ctx context.Context, _ rpc.Request, _ *rpc.ReferenceEvidence, call rpc.AdmissionCaller) (json.RawMessage, rpc.Interpretation, error) {
		ctx, cancel := context.WithCancelCause(ctx)
		cancel(cause)
		raw, err := call(ctx, "forbidden", nil)
		return raw, rpc.Interpretation{}, err
	}}
	limits := declaredReadLimits()
	limits.Request.MaxDependencies = 0
	snap := adjudication.Corroboration{Floor: 1}
	state := &invocationState{ctx: t.Context(), sourceCapture: capture, plan: plan, basis: testInvocation(snap, p.VotingMembers()), preparedMethod: "m", reference: &rpc.ReferenceEvidence{}, limits: limits}
	New(p, snap).observe(state, p.VotingMembers())
	err := adjudication.SourceCause(state.slots[0].sourceFacts(), false)
	if !errors.Is(err, context.Canceled) || !errors.Is(err, cause) || errors.Is(err, rpc.ErrMemoryBudget) || state.slots[0].dependencyUsage.calls != 0 || len(node.Calls()) != 0 {
		t.Fatalf("canceled composite claimed or sent dependency: %v calls=%v", err, node.Calls())
	}
	for _, item := range capture.Snapshot().Raw {
		if item.Stage == "dependency" {
			t.Fatalf("preflight fabricated network evidence: %+v", item)
		}
	}
}

func TestDependencyLimitsHTTPTimeoutJoinsDependency(t *testing.T) {
	for _, composite := range []bool{false, true} {
		name := "processing"
		if composite {
			name = "composite"
		}
		t.Run(name, func(t *testing.T) {
			node := rpctest.NewNode(1)
			defer node.Close()
			exited := make(chan struct{})
			node.Handle("dependency", func(c rpctest.Call) (any, error) {
				defer close(exited)
				<-c.Context.Done()
				return nil, c.Context.Err()
			})
			p := fixedPoolWith(t, 1, nil, pool.Member{Name: "s", URL: node.URL(), Dialer: nativehttp.NewDialer()})
			capture := sourcecapture.New(sourcecapture.Config{BudgetBytes: 1 << 20})
			ctx, cancel := context.WithTimeout(t.Context(), time.Second)
			defer cancel()
			snap := adjudication.Corroboration{Floor: 1}
			state := &invocationState{ctx: ctx, limits: declaredReadLimits(), sourceCapture: capture, preparedMethod: "m", basis: testInvocation(snap, p.VotingMembers()), reference: &rpc.ReferenceEvidence{}}
			a := New(p, snap)
			var err error
			if composite {
				state.plan = &adjudication.ReadPlan{Method: "m", Engine: adjudicationfixture.Strict(rpc.EncodeCanonicalJSON), Read: func(ctx context.Context, _ rpc.Request, _ *rpc.ReferenceEvidence, call rpc.AdmissionCaller) (json.RawMessage, rpc.Interpretation, error) {
					raw, err := call(ctx, "dependency", nil)
					return raw, rpc.Interpretation{}, err
				}}
				a.observe(state, p.VotingMembers())
				err = state.collectErr
			} else {
				state.initializeMemberSlots(p.VotingMembers())
				_, err = a.sameSourceCaller(state, 0)(ctx, "dependency", nil)
			}
			if !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("dependency timeout: %v", err)
			}
			node.Close() // Join the real HTTP handler as well as the client call.
			select {
			case <-exited:
			default:
				t.Fatal("HTTP dependency outlived cancellation")
			}
			count := 0
			for _, item := range capture.Snapshot().Raw {
				if item.Stage == "dependency" {
					count++
					if item.Method != "dependency" || item.Source != p.VotingMembers()[0].Ref() || !strings.Contains(item.Error, context.DeadlineExceeded.Error()) || len(item.Value) != 0 {
						t.Fatalf("timeout fact: %+v", item)
					}
				}
			}
			if count != 1 || state.slots[0].dependencyUsage.calls != 1 || len(node.Calls()) != 2 {
				t.Fatalf("timeout retried or double-recorded: evidence=%d calls=%v", count, node.Calls())
			}
		})
	}
}

func TestDependencyLimitsCompositeZeroRemainingStopsBeforeCall(t *testing.T) {
	p, peer, _ := receiveLimitsPool(t, 1)
	snap := adjudication.Corroboration{Floor: 1}
	plan := &adjudication.ReadPlan{Method: "m", Engine: adjudicationfixture.Strict(rpc.EncodeCanonicalJSON), Read: func(ctx context.Context, _ rpc.Request, _ *rpc.ReferenceEvidence, call rpc.AdmissionCaller) (json.RawMessage, rpc.Interpretation, error) {
		if _, err := call(ctx, "first", nil); err != nil {
			return nil, rpc.Interpretation{}, err
		}
		raw, err := call(ctx, "must-not-send", nil)
		return raw, rpc.Interpretation{}, err
	}}
	state := &invocationState{ctx: t.Context(), plan: plan, basis: testInvocation(snap, p.VotingMembers()), preparedMethod: "m", reference: &rpc.ReferenceEvidence{}, limits: ReceiveLimits{ResponseLimit: 1024, IdentityResponseLimit: 128, MaxRetainedResponseBytes: 5}}
	New(p, snap).observe(state, p.VotingMembers())
	if len(peer.businessCaps) != 1 || !errors.Is(adjudication.SourceCause(state.slots[0].sourceFacts(), false), rpc.ErrMemoryBudget) {
		t.Fatalf("exhausted composite sent another dependency: caps=%v err=%v", peer.businessCaps, state.collectErr)
	}
}
