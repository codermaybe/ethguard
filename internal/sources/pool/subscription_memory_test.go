package pool

import (
	"context"
	"errors"
	"math/big"
	"reflect"
	"sync"
	"testing"

	upstream "github.com/codermaybe/ethguard/internal/sources/transport"
	"github.com/codermaybe/ethguard/rpc"
	"github.com/codermaybe/ethguard/rpctest"
)

type subscriptionMemoryPeer struct {
	boundedReadPeer
	done      chan struct{}
	closeOnce sync.Once
	subscribe int
	limits    upstream.SubscriptionCallLimits
	response  *rpc.Response
}

func (p *subscriptionMemoryPeer) Close()                   { p.closeOnce.Do(func() { close(p.done) }) }
func (p *subscriptionMemoryPeer) Done() <-chan struct{}    { return p.done }
func (*subscriptionMemoryPeer) ConnectionReadLimit() int64 { return 4096 }
func (p *subscriptionMemoryPeer) CallBounded(ctx context.Context, limit int64, method string, args ...any) rpc.Response {
	p.capsMu.Lock()
	p.businessCaps = append(p.businessCaps, limit)
	p.capsMu.Unlock()
	if p.response != nil {
		return *p.response
	}
	return p.Call(ctx, method, args...)
}
func (p *subscriptionMemoryPeer) SubscribeWithLimits(_ context.Context, _ upstream.NotificationPolicy, limits upstream.SubscriptionCallLimits, _ string, _ ...any) (upstream.Subscription, error) {
	p.subscribe++
	p.limits = limits
	return &capabilitySubscription{events: make(chan upstream.Notification), err: make(chan error)}, nil
}

type subscriptionMemoryDialer struct{ contractDialer }

func (*subscriptionMemoryDialer) SupportsBoundedReads() bool         { return true }
func (*subscriptionMemoryDialer) SupportsBoundedSubscriptions() bool { return true }
func (*subscriptionMemoryDialer) ConnectionReadLimit() int64         { return 4096 }

func subscriptionMemoryPool(t *testing.T) (*Pool, *Source, *subscriptionMemoryPeer, *subscriptionMemoryDialer) {
	t.Helper()
	peer := &subscriptionMemoryPeer{done: make(chan struct{})}
	peer.chainID = big.NewInt(1)
	dialer := &subscriptionMemoryDialer{contractDialer: contractDialer{transport: peer}}
	p, err := NewWithMembers(1, []Member{{Name: "stream", URL: "ws://stream.invalid", Dialer: dialer}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Close)
	source := p.Sources()[0]
	if err := p.AttachConnectionOwners([]ConnectionOwner{{SourceID: source.ID(), Release: func() {}}}); err != nil {
		t.Fatal(err)
	}
	return p, source, peer, dialer
}

func TestSubscriptionMemorySourceKeepsSingleResponseAndLocalHealthNeutrality(t *testing.T) {
	_, source, peer, _ := subscriptionMemoryPool(t)
	protocol := rpctest.RPCError(-32000, "known protocol result")
	response := rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeCompleted}, Answer: rpc.ProtocolAnswer(protocol)}
	peer.response = &response
	got := source.CallWithLimits(t.Context(), 1024, 512, "eth_getBlockReceipts", "0x01")
	if !reflect.DeepEqual(got, response) || got.Answer.RPCError != response.Answer.RPCError {
		t.Fatalf("same-source seam lost protocol answer: %+v", got)
	}
	if len(peer.businessCaps) != 1 || peer.businessCaps[0] != 1024 || len(peer.identityCaps) != 1 || peer.identityCaps[0] != 512 {
		t.Fatalf("caps/retry count = %v / %v", peer.businessCaps, peer.identityCaps)
	}
	before := source.Health()
	peer.response = &rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeCompleted, Cause: &upstream.BodyLimitError{Source: upstream.LocalMethodCap, Limit: 1024}}}
	if got := source.CallWithLimits(t.Context(), 1024, 512, "eth_getBlockReceipts", "0x01"); !errors.Is(got.Err(), rpc.ErrMemoryBudget) {
		t.Fatalf("local response limit changed: %+v", got)
	}
	after := source.Health()
	if len(peer.businessCaps) != 2 || before.Successes != after.Successes || before.Failures != after.Failures {
		t.Fatalf("local failure retried or changed health: calls=%d before=%+v after=%+v", len(peer.businessCaps), before, after)
	}
}

func TestSubscriptionMemorySetupCapsAndIdentityPrecedeBusiness(t *testing.T) {
	p, source, peer, dialer := subscriptionMemoryPool(t)
	limits := upstream.SubscriptionCallLimits{SetupResponseLimit: 512, CleanupResponseLimit: 512, MaxIDBytes: 512, MaxRequestBytes: 4096}
	if err := p.CheckSubscriptionRead(4096, 512); err != nil {
		t.Fatal(err)
	}
	bad := limits
	bad.CleanupResponseLimit = 4097
	if _, err := source.SubscribeWithLimits(t.Context(), upstream.NotificationPolicy{}, bad, 512, "newHeads"); !errors.Is(err, upstream.ErrBoundedReadUnsupported) {
		t.Fatalf("unbounded cleanup reached dial: %v", err)
	}
	if dialer.dialCount() != 0 || peer.subscribe != 0 || len(peer.identityCaps) != 0 {
		t.Fatal("invalid setup performed work")
	}
	stream, err := source.SubscribeWithLimits(t.Context(), upstream.NotificationPolicy{}, limits, 256, "newHeads")
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Unsubscribe()
	if peer.subscribe != 1 || peer.limits != limits || len(peer.identityCaps) != 1 || peer.identityCaps[0] != 256 {
		t.Fatalf("setup lost complete caps: %+v identity=%v calls=%d", peer.limits, peer.identityCaps, peer.subscribe)
	}
}
