package ethguard_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/codermaybe/ethguard"
	"github.com/codermaybe/ethguard/internal/rpccall/methods"
	"github.com/codermaybe/ethguard/rpc"
)

func TestTypedScalarsValidateOriginalStandardSpelling(t *testing.T) {
	client, nodes := fleet(t, 3)
	ctx := context.Background()
	for _, node := range nodes {
		node.ReturnRaw(methods.MethodNetVersion, json.RawMessage(`"\u0031"`))
		node.ReturnRaw(methods.MethodPeerCount, json.RawMessage(`"\u0030xa"`))
	}
	network, _, err := client.NetworkID(ctx)
	if err != nil || network.String() != "1" {
		t.Fatalf("legal network JSON escape: %v %v", network, err)
	}
	peers, _, err := client.PeerCount(ctx)
	if err != nil || peers != 10 {
		t.Fatalf("legal peer JSON escape: %v %v", peers, err)
	}
	for _, raw := range []string{"+0001", "-1", "-0"} {
		t.Run("network/"+raw, func(t *testing.T) {
			client, nodes := fleet(t, 3)
			for _, node := range nodes {
				node.Return(methods.MethodNetVersion, raw)
			}
			value, result, err := client.NetworkID(ctx)
			if value != nil || !errors.Is(err, ethguard.ErrMalformedResponse) {
				t.Fatalf("nonofficial network response %q: value=%v result=%+v err=%v", raw, value, result, err)
			}
			requireRejectedScalarEvidence(t, result)
		})
	}
	for _, raw := range []string{"0x000a", "0xA", "0XA"} {
		t.Run("peers/"+raw, func(t *testing.T) {
			client, nodes := fleet(t, 3)
			for _, node := range nodes {
				node.Return(methods.MethodPeerCount, raw)
			}
			value, result, err := client.PeerCount(ctx)
			if value != 0 || !errors.Is(err, ethguard.ErrMalformedResponse) {
				t.Fatalf("nonofficial peer response %q: value=%v result=%+v err=%v", raw, value, result, err)
			}
			requireRejectedScalarEvidence(t, result)
		})
	}
}

func requireRejectedScalarEvidence(t *testing.T, result ethguard.CallResult) {
	t.Helper()
	d := result.Decision
	if d == nil || d.Status != rpc.Unknown || len(d.Value) != 0 || len(d.Support) != 0 || d.Extensions != nil || d.Adjudication.Basis != 3 || len(d.Participants) != 3 || len(d.Sources) != 3 {
		t.Fatalf("rejected scalar lost its source basis or returned value evidence: %+v", d)
	}
	for _, source := range d.Sources {
		if source.Source.ID == "" || source.Relation == rpc.VerdictSupported {
			t.Fatalf("rejected scalar source facts: %+v", source)
		}
	}
}
