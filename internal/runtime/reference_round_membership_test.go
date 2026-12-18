package runtime

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/internal/rpccall/read"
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

// A directly constructed basis owns its order and denominator; resolving its
// IDs must not substitute pool order, deduplicate, or depend on live transports.
func TestReferenceBasisSourcesPreservesDirectBasis(t *testing.T) {
	p, err := pool.NewWithMembers(1, []pool.Member{
		{Name: "a", URL: "http://a.invalid"},
		{Name: "b", URL: "http://b.invalid"},
		{Name: "c", URL: "http://c.invalid"},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Close)
	sources := p.VotingMembers()
	stage := &ReferenceStage{pool: p}
	for _, closed := range []bool{false, true} {
		t.Run(fmt.Sprintf("closed=%t", closed), func(t *testing.T) {
			if closed {
				p.Close()
			}
			refs := []rpc.SourceRef{sources[2].Ref(), sources[0].Ref(), sources[2].Ref()}
			refs[0].Name = "caller-owned display"
			refs[0].URL = "http://display.invalid"
			rule := adjudication.Corroboration{Mode: rpc.CorroborationMajority, Floor: 3}
			basis := adjudication.FreezeBasis(refs, rule)
			members, err := stage.basisSources(basis)
			if err != nil {
				t.Fatal(err)
			}
			if len(members) != 3 || members[0] != sources[2] || members[1] != sources[0] || members[2] != sources[2] {
				t.Fatalf("direct basis order or repeated ID changed: %v", members)
			}
			if basis.Size() != 3 || basis.Required() != 3 || basis.Corroboration != rule || basis.Member(0) != refs[0] {
				t.Fatalf("resolution changed the caller's identity/rule/denominator: %+v", basis)
			}
			members[0] = nil
			again, err := stage.basisSources(basis)
			if err != nil || len(again) != 3 || again[0] != sources[2] {
				t.Fatalf("resolution leaked member storage: %v, %v", again, err)
			}
			unknown := adjudication.FreezeBasis([]rpc.SourceRef{sources[0].Ref(), {ID: "unknown"}}, rule)
			if got, err := stage.basisSources(unknown); !errors.Is(err, rpc.ErrInvalidRequest) || got != nil {
				t.Fatalf("unknown member resolved partially: %v, %v", got, err)
			}
		})
	}
}

// Resolving an ID to a connection must not replace the frozen identity used by
// the purpose gate. In particular, a foreign display identity cannot acquire a
// valid Forwarded pin just because it names the same pool member ID.
func TestReferenceStageUsesFrozenBasisForPurpose(t *testing.T) {
	for _, foreign := range []bool{false, true} {
		t.Run(fmt.Sprintf("foreign=%t", foreign), func(t *testing.T) {
			raw, hash := equivHeader(t, 0, "0x1")
			nodes := equivFleet(t, rpctest.Value(raw))
			p := equivPool(t, nodes)
			recorder := &cutoffRecorder{}
			stage := NewReferenceStage(ReferenceStageConfig{Pool: p, Recorder: recorder})
			member := p.VotingMembers()[0].Ref()
			frozen := member
			if foreign {
				frozen.Name = "caller-owned display"
			}
			basis := adjudication.FreezeBasis([]rpc.SourceRef{frozen}, adjudication.Corroboration{Mode: rpc.CorroborationForwarded})
			ref, err := stage.Establish(t.Context(), basis, rpc.ReferenceRequest{Kind: rpc.ReferenceSafe}, testReceiveLimits())
			if ref == nil || ref.Status != rpc.Forwarded || ref.Tag != "safe" || ref.Adjudication.Basis != 1 || ref.Adjudication.Required != 1 || len(ref.Participants) != 1 || ref.Participants[0] != member || len(ref.Support) != 1 || ref.Support[0] != member || len(ref.Sources) != 1 {
				t.Fatalf("lost admitted singleton evidence: %+v / %v", ref, err)
			}
			wantEvent := "forwarded"
			if foreign {
				wantEvent = "failed"
				if !errors.Is(err, rpc.ErrGuaranteeNotMet) || ref.Hash != "" || len(ref.Paths) != 0 || ref.Adjudication.Reason != rpc.ReasonGuaranteeNotMet {
					t.Fatalf("foreign frozen identity acquired a pin: %+v / %v", ref, err)
				}
			} else if err != nil || ref.Hash != hash || ref.Height != 0 || ref.Adjudication.Reason != rpc.ReasonAccepted || len(ref.Paths) != 1 {
				t.Fatalf("valid genesis singleton lost its pin: %+v / %v", ref, err)
			}
			if len(recorder.events) != 1 || recorder.events[0].Status != wantEvent {
				t.Fatalf("purpose gate did not own the recorded outcome: %+v", recorder.events)
			}
			assertReferenceCallCount(t, nodes[0], "eth_getBlockByNumber", 1)
			assertReferenceCallCount(t, nodes[0], "eth_getBalance", 0)
		})
	}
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
			round, err := engine.establish(context.Background(), sources, read.FreezeBasis(sources, snap), tag, adjudication.ReferencePurposeStandaloneAnchor)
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
