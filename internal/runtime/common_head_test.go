package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	objectheader "github.com/codermaybe/ethguard/internal/ethobject/header"
	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/internal/rpccall/read"
	"github.com/codermaybe/ethguard/observe"
	"github.com/codermaybe/ethguard/rpc"
	"github.com/codermaybe/ethguard/rpctest"
)

func TestDecodeReferenceNodeRejectsInvalidHeaders(t *testing.T) {
	raw, _ := equivHeader(t, 100, "0x1")
	_, otherHash := equivHeader(t, 100, "0x2")
	wide, err := objectheader.Decode(raw)
	if err != nil {
		t.Fatal(err)
	}
	wide.Number.SetBit(wide.Number, 64, 1)
	for _, test := range []struct {
		name   string
		fields map[string]string
		cause  string
	}{
		{name: "forged hash", fields: map[string]string{"hash": otherHash}},
		{name: "short parent hash", fields: map[string]string{"parentHash": "0x1"}},
		{name: "height overflow", fields: map[string]string{"number": "0x" + wide.Number.Text(16), "hash": wide.Hash().Hex()}, cause: "height exceeds uint64"},
	} {
		t.Run(test.name, func(t *testing.T) {
			var fields map[string]string
			if err := json.Unmarshal(raw, &fields); err != nil {
				t.Fatal(err)
			}
			for key, value := range test.fields {
				fields[key] = value
			}
			invalid, err := json.Marshal(fields)
			if err != nil {
				t.Fatal(err)
			}
			if node, err := decodeReferenceNode(invalid); !errors.Is(err, rpc.ErrMalformedResponse) || !strings.Contains(err.Error(), test.cause) || node.Hash != "" {
				t.Fatalf("invalid reference node = %+v, %v", node, err)
			}
		})
	}
}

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
	round, err := engine.establish(ctx, p.VotingMembers(), read.FreezeBasis(p.VotingMembers(), adjudication.Corroboration{Mode: rpc.CorroborationMajority, Floor: 2}), "latest", adjudication.ReferencePurposeBusiness)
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
	round, err := NewStrictHeadEstablishment(p, observe.Nop, 0).establish(context.Background(), p.VotingMembers(), read.FreezeBasis(p.VotingMembers(), adjudication.Corroboration{Mode: rpc.CorroborationMajority, Floor: 2}), "0x65", adjudication.ReferencePurposeBusiness)
	if err == nil || round.reference.Hash != "" {
		t.Fatalf("wrong height accepted: %+v / %v", round.reference, err)
	}
}
