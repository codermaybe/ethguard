package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/observe"
	"github.com/codermaybe/ethguard/rpc"
	"github.com/codermaybe/ethguard/rpctest"
	"testing"
	"time"
)

func TestCommonReferenceCompletesAncestryWithoutWaitingForMinority(t *testing.T) {
	raw100, hash100 := equivHeader(t, 100, "0x1")
	raw101, hash101 := equivHeader(t, 101, hash100)
	raw102, hash102 := equivHeader(t, 102, hash101)
	raw103, _ := equivHeader(t, 103, hash102)
	blocked := make(chan struct{})
	defer close(blocked)
	nodes := equivFleet(t, rpctest.Value(raw103), rpctest.Value(raw101), func(rpctest.Call) (any, error) { <-blocked; return nil, errors.New("stopped") })
	nodes[0].Handle("eth_getBlockByHash", func(rpctest.Call) (any, error) { <-blocked; return nil, errors.New("stopped") })
	nodes[1].Handle("eth_getBlockByHash", func(call rpctest.Call) (any, error) {
		var hash string
		_ = json.Unmarshal(call.Params[0], &hash)
		switch hash {
		case hash102:
			return raw102, nil
		case hash101:
			return raw101, nil
		case hash100:
			return raw100, nil
		}
		return nil, errors.New("missing")
	})
	nodes[2].Handle("eth_getBlockByHash", func(rpctest.Call) (any, error) { <-blocked; return nil, errors.New("stopped") })
	p := equivPool(t, nodes)
	engine := NewStrictHeadEstablishment(p, observe.Nop, 0)
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	round, err := engine.establish(ctx, p.VotingMembers(), adjudication.Corroboration{Mode: rpc.CorroborationMajority, Floor: 2}, "latest", adjudication.ReferencePurposeBusiness)
	if err != nil || round.reference.Hash != hash101 || len(round.reference.Support) != 2 {
		t.Fatalf("reference %+v: %v", round.reference, err)
	}
	if len(round.reference.Paths) != 2 || len(round.reference.Paths[0].Hashes) != 3 {
		t.Fatalf("missing ancestry evidence: %+v", round.reference.Paths)
	}
}

func TestFixedHeightReferenceDoesNotFallBackToAncestor(t *testing.T) {
	raw, _ := equivHeader(t, 100, "0x1")
	nodes := equivFleet(t, rpctest.Value(raw), rpctest.Value(raw), rpctest.Value(raw))
	p := equivPool(t, nodes)
	round, err := NewStrictHeadEstablishment(p, observe.Nop, 0).establish(context.Background(), p.VotingMembers(), adjudication.Corroboration{Mode: rpc.CorroborationMajority, Floor: 2}, "0x65", adjudication.ReferencePurposeBusiness)
	if err == nil || round.reference.Hash != "" {
		t.Fatalf("wrong height accepted: %+v / %v", round.reference, err)
	}
}
