package runtime

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"

	"github.com/codermaybe/ethguard/internal/sources/pool"
	nativehttp "github.com/codermaybe/ethguard/internal/sources/transport/http"
	"github.com/codermaybe/ethguard/observe"
	"github.com/codermaybe/ethguard/rpc"
	"github.com/codermaybe/ethguard/rpctest"
)

// tipScopedFleet builds three established sources whose sampled latest tips
// are 100/100/10. The third source is far behind, so it is the observation
// that distinguishes a latest-scoped round from a safe/finalized round.
func tipScopedFleet(t *testing.T) (*pool.Pool, []*rpctest.Node, []*pool.Source, adjudication.Corroboration) {
	t.Helper()
	heights := []string{"0x64", "0x64", "0xa"}
	nodes := make([]*rpctest.Node, len(heights))
	members := make([]pool.Member, 0, len(heights))
	for i, height := range heights {
		node := rpctest.NewNode(1)
		t.Cleanup(node.Close)
		node.Handle("eth_blockNumber", rpctest.Value(height))
		nodes[i] = node
		members = append(members, pool.Member{Name: fmt.Sprintf("node-%d", i), URL: node.URL()})
	}
	p, err := pool.NewWithMembers(1, members,
		pool.WithDialer(nativehttp.NewDialer()),
		pool.WithTipTracking(time.Hour, 16))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Close)
	sources := p.VotingMembers()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := p.Collect(ctx, "eth_blockNumber", nil, pool.CollectOptions{}); err != nil {
		t.Fatalf("warm sources: %v", err)
	}
	p.RefreshTips(ctx)
	for i, source := range sources {
		want := uint64(100)
		if i == 2 {
			want = 10
		}
		health := source.Health()
		if health.TipObservedAt.IsZero() || health.TipHeight != want {
			t.Fatalf("source %d tip = %d observed %v, want %d", i, health.TipHeight, health.TipObservedAt, want)
		}
	}

	shared, err := adjudication.NewCorroboration(rpc.CorroborationMajority, 2)
	if err != nil {
		t.Fatal(err)
	}
	return p, nodes, sources, shared
}

func blockCallCounts(nodes []*rpctest.Node) []int {
	counts := make([]int, len(nodes))
	for i, node := range nodes {
		for _, call := range node.Calls() {
			if call.Method == "eth_getBlockByNumber" {
				counts[i]++
			}
		}
	}
	return counts
}

// TestReferenceRoundTipScopeFollowsTag proves the establishment round does not
// apply a latest-tip gate to safe/finalized reads: latest pauses the lagging
// source, while safe and finalized admit it before the majority can finish.
// The admitted minority stalls until decision cancellation, so the round must
// still finish without its answer and retain its frozen basis and thresholds.
func TestReferenceRoundTipScopeFollowsTag(t *testing.T) {
	for _, tc := range []struct {
		tag       string
		wantCalls int
	}{
		{"latest", 0},
		{"safe", 1},
		{"finalized", 1},
	} {
		t.Run(tc.tag, func(t *testing.T) {
			p, nodes, sources, snap := tipScopedFleet(t)
			head, hash := equivHeader(t, 100, "0x1")
			laggingEntered := make(chan struct{})
			for _, node := range nodes[:2] {
				node.Handle("eth_getBlockByNumber", func(call rpctest.Call) (any, error) {
					if tc.wantCalls != 0 {
						// Eligibility alone does not guarantee HTTP admission before
						// early completion. Make that admission precede both votes.
						select {
						case <-laggingEntered:
						case <-call.Context.Done():
							return nil, call.Context.Err()
						}
					}
					return head, nil
				})
			}
			nodes[2].Handle("eth_getBlockByNumber", func(call rpctest.Call) (any, error) {
				close(laggingEntered)
				<-call.Context.Done()
				return nil, call.Context.Err()
			})
			engine := NewStrictHeadEstablishment(p, observe.Nop, 2*time.Second)
			before := blockCallCounts(nodes)
			round, err := engine.establish(context.Background(), sources, snap, tc.tag, adjudication.ReferencePurposeStandaloneAnchor)
			if err != nil {
				t.Fatalf("establish %s: %v", tc.tag, err)
			}
			after := blockCallCounts(nodes)
			got := after[2] - before[2]
			if got != tc.wantCalls {
				t.Fatalf("%s round contacted the lagging source %d times, want %d", tc.tag, got, tc.wantCalls)
			}
			ref := round.reference
			if ref.Status != rpc.Corroborated || ref.Hash != hash || ref.Adjudication.Basis != len(sources) || ref.Adjudication.Required != 2 || len(ref.Support) != 2 {
				t.Fatalf("%s round changed its majority evidence: %+v", tc.tag, ref)
			}
			if len(ref.Participants) != len(sources) || len(ref.Sources) != len(sources) || len(round.emissions) != len(sources) {
				t.Fatalf("%s round changed its frozen membership: %+v", tc.tag, ref)
			}
			for i, source := range sources {
				if ref.Participants[i] != source.Ref() || ref.Sources[i].Source != source.Ref() {
					t.Fatalf("%s round changed source %d's frozen evidence slot: %+v", tc.tag, i, ref)
				}
			}
			lagging := round.emissions[2]
			if tc.wantCalls == 0 {
				var gate *pool.SourceGateError
				if lagging.Attempted || !errors.As(lagging.Response.Err(), &gate) || gate.Reason != pool.GateReasonTipLag {
					t.Fatalf("latest round did not freshness-gate the lagging source: %+v", lagging)
				}
			} else if !lagging.Attempted || !errors.Is(lagging.Response.Err(), rpc.ErrDecisionComplete) {
				t.Fatalf("%s round did not cancel the admitted minority after its majority: %+v", tc.tag, lagging)
			}
		})
	}
}
