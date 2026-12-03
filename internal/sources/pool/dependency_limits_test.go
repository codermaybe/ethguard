package pool

import (
	"context"
	"errors"
	"strings"
	"testing"

	upstream "github.com/codermaybe/ethguard/internal/sources/transport"
	nativehttp "github.com/codermaybe/ethguard/internal/sources/transport/http"
	"github.com/codermaybe/ethguard/rpc"
	"github.com/codermaybe/ethguard/rpctest"
)

func TestDependencyLimitsHTTPIdentityAndLocalCap(t *testing.T) {
	for _, identityLarge := range []bool{false, true} {
		node := rpctest.NewNode(1)
		t.Cleanup(node.Close)
		if identityLarge {
			node.Handle("eth_chainId", rpctest.Value("0x"+strings.Repeat("1", 600)))
		}
		node.Handle("dependency", rpctest.Value(strings.Repeat("x", 600)))
		p, err := NewWithMembers(1, []Member{{Name: "s", URL: node.URL(), Dialer: nativehttp.NewDialer()}})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(p.Close)
		_, err = p.CallSourceWithLimits(t.Context(), p.VotingMembers()[0], "dependency", nil, 256, 128)
		var limit *upstream.BodyLimitError
		if !errors.Is(err, rpc.ErrMemoryBudget) || !errors.Is(err, upstream.ErrBodyTooLarge) || !errors.As(err, &limit) || limit.Source != upstream.LocalMethodCap {
			t.Fatalf("dependency cap cause: %v", err)
		}
		want := 1
		if !identityLarge {
			want = 2
		}
		if len(node.Calls()) != want {
			t.Fatalf("local cap retried or sent business after failed identity: %v", node.Calls())
		}
		if h := p.VotingMembers()[0].Health(); h.Successes != 0 || h.Failures != 0 {
			t.Fatalf("dependency changed health: %+v", h)
		}
	}
}

func TestDependencyLimitsChecksCapabilityBeforeDialAndProbe(t *testing.T) {
	for _, instanceMissing := range []bool{false, true} {
		peer := newBoundedReadPeer()
		dialer := newDeclaredReadDialer(peer, false)
		if instanceMissing {
			dialer = newDeclaredReadDialer(&peer.boundedBusinessPeer, true)
		}
		p, err := NewWithMembers(1, []Member{{Name: "s", URL: "http://dependency.test", Dialer: dialer}})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(p.Close)
		_, err = p.CallSourceWithLimits(context.Background(), p.VotingMembers()[0], "dependency", nil, 256, 128)
		if !errors.Is(err, upstream.ErrBoundedReadUnsupported) || errors.Is(err, rpc.ErrMemoryBudget) {
			t.Fatalf("capability class: %v", err)
		}
		want := 0
		if instanceMissing {
			want = 1
		}
		calls, probes, _ := peer.counts()
		if dialer.dialCount() != want || probes != 0 || calls != 0 {
			t.Fatalf("unsupported dependency did work: dials=%d probes=%d calls=%d", dialer.dialCount(), probes, calls)
		}
	}
}
