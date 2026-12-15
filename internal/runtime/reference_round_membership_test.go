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

func referenceRoundFleet(t *testing.T) (*pool.Pool, []*rpctest.Node, []*pool.Source, adjudication.Corroboration) {
	t.Helper()
	const size = 3
	nodes := make([]*rpctest.Node, size)
	members := make([]pool.Member, 0, size)
	for i := range size {
		node := rpctest.NewNode(1)
		t.Cleanup(node.Close)
		nodes[i] = node
		members = append(members, pool.Member{Name: fmt.Sprintf("node-%d", i), URL: node.URL()})
	}
	p, err := pool.NewWithMembers(1, members,
		pool.WithDialer(nativehttp.NewDialer()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Close)
	sources := p.VotingMembers()

	shared, err := adjudication.NewCorroboration(rpc.CorroborationMajority, 2)
	if err != nil {
		t.Fatal(err)
	}
	return p, nodes, sources, shared
}

// Reference rounds preserve every member slot even when the majority allows
// them to cancel an already started minority request.
func TestReferenceRoundKeepsFrozenMembership(t *testing.T) {
	for _, tag := range []string{"latest", "safe", "finalized"} {
		t.Run(tag, func(t *testing.T) {
			p, nodes, sources, snap := referenceRoundFleet(t)
			head, hash := equivHeader(t, 100, "0x1")
			minorityEntered := make(chan struct{})
			for _, node := range nodes[:2] {
				node.Handle("eth_getBlockByNumber", func(call rpctest.Call) (any, error) {
					// Make the minority's admission precede both votes.
					select {
					case <-minorityEntered:
					case <-call.Context.Done():
						return nil, call.Context.Err()
					}
					return head, nil
				})
			}
			nodes[2].Handle("eth_getBlockByNumber", func(call rpctest.Call) (any, error) {
				close(minorityEntered)
				<-call.Context.Done()
				return nil, call.Context.Err()
			})
			engine := NewStrictHeadEstablishment(p, observe.Nop, 2*time.Second)
			round, err := engine.establish(context.Background(), sources, snap, tag, adjudication.ReferencePurposeStandaloneAnchor)
			if err != nil {
				t.Fatalf("establish %s: %v", tag, err)
			}
			ref := round.reference
			if ref.Status != rpc.Corroborated || ref.Hash != hash || ref.Adjudication.Basis != len(sources) || ref.Adjudication.Required != 2 || len(ref.Support) != 2 {
				t.Fatalf("%s round changed its majority evidence: %+v", tag, ref)
			}
			if len(ref.Participants) != len(sources) || len(ref.Sources) != len(sources) || len(round.emissions) != len(sources) {
				t.Fatalf("%s round changed its frozen membership: %+v", tag, ref)
			}
			for i, source := range sources {
				if ref.Participants[i] != source.Ref() || ref.Sources[i].Source != source.Ref() {
					t.Fatalf("%s round changed source %d's frozen evidence slot: %+v", tag, i, ref)
				}
			}
			minority := round.emissions[2]
			if !minority.Attempted || !errors.Is(minority.Response.Err(), rpc.ErrDecisionComplete) {
				t.Fatalf("%s round did not cancel the admitted minority after its majority: %+v", tag, minority)
			}
		})
	}
}
