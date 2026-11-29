package ethadapter_test

import (
	"context"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/codermaybe/ethguard"
	"github.com/codermaybe/ethguard/ethadapter"
	ethereum "github.com/ethereum/go-ethereum"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
)

type bridgeCloseLogger struct{ close func() }

func (h bridgeCloseLogger) Enabled(context.Context, slog.Level) bool { return true }
func (h bridgeCloseLogger) Handle(_ context.Context, record slog.Record) error {
	active := false
	record.Attrs(func(a slog.Attr) bool {
		if a.Key == "phase" && a.Value.String() == "active" {
			active = true
		}
		return true
	})
	if active {
		h.close()
	}
	return nil
}
func (h bridgeCloseLogger) WithAttrs([]slog.Attr) slog.Handler { return h }
func (h bridgeCloseLogger) WithGroup(string) slog.Handler      { return h }

func TestIndependentSubscriptionLoggerMayCloseAdapter(t *testing.T) {
	block := bridgeFixture(t, common.Hash{}, 17, 1, 1, 1)
	peer := newBridgePeer(t, block)
	closed := make(chan struct{})
	var client *ethadapter.Client
	var once sync.Once
	logger := slog.New(bridgeCloseLogger{close: func() { client.Close(); once.Do(func() { close(closed) }) }})
	var err error
	client, err = ethadapter.Open(ethguard.Config{Endpoints: []string{peer.url}, Logger: logger})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(client.Close)
	sink := newBridgeSink("heads", 0)
	sub, err := sink.subscribe(t.Context(), client)
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Unsubscribe()
	peer.push(t, block)
	select {
	case <-closed:
	case <-time.After(5 * time.Second):
		t.Fatal("subscription logger deadlocked closing the adapter")
	}
	if !client.Status().Closed {
		t.Fatal("logger did not close shared owner")
	}
}

func awaitBridgeStatus(t *testing.T, c *ethadapter.Client, predicate func(ethguard.SubscriptionStatus) bool) ethguard.SubscriptionStatus {
	t.Helper()
	deadline := time.NewTimer(5 * time.Second)
	defer deadline.Stop()
	ticker := time.NewTicker(time.Millisecond)
	defer ticker.Stop()
	var last ethguard.SubscriptionStatus
	for {
		states := c.Status().Subscriptions
		if len(states) == 1 {
			last = states[0]
			if predicate(last) {
				return last
			}
		}
		select {
		case <-ticker.C:
		case <-deadline.C:
			t.Fatalf("status did not converge: %+v", last)
		}
	}
}
func TestIndependentStatusSeparatesPathFromBlockedChannel(t *testing.T) {
	for _, kind := range []string{"heads", "logs", "receipts"} {
		t.Run(kind, func(t *testing.T) {
			block := bridgeFixture(t, common.Hash{}, 17, 1, 1, 1)
			peer := newBridgePeer(t, block)
			client := bridgeClient(t, peer)
			sink := newBridgeSink(kind, 0)
			sub, err := sink.subscribe(t.Context(), client)
			if err != nil {
				t.Fatal(err)
			}
			defer sub.Unsubscribe()
			starting := awaitBridgeStatus(t, client, func(s ethguard.SubscriptionStatus) bool { return s.Adapter })
			if starting.Phase != "starting" || starting.Basis != 1 || starting.Required != 1 {
				t.Fatalf("starting=%+v", starting)
			}
			peer.push(t, block)
			pending := awaitBridgeStatus(t, client, func(s ethguard.SubscriptionStatus) bool { return s.PendingDelivery > 0 })
			if pending.Phase != "active" || pending.LastPathAt.IsZero() || pending.LastSourceAt.IsZero() || pending.LastNativeDeliveredAt.IsZero() || !pending.LastDeliveredAt.IsZero() || pending.LastBlockNumber != 17 {
				t.Fatalf("blocked delivery=%+v", pending)
			}
			if kind != "heads" && pending.LastContentAt.IsZero() {
				t.Fatal("content progress missing")
			}
			if sink.next(t) != block.header.Hash() {
				t.Fatal("wrong delivery")
			}
			awaitBridgeStatus(t, client, func(s ethguard.SubscriptionStatus) bool { return s.PendingDelivery == 0 && !s.LastDeliveredAt.IsZero() })
			sub.Unsubscribe()
			stopped := awaitBridgeStatus(t, client, func(s ethguard.SubscriptionStatus) bool { return s.Phase == "stopped" })
			if stopped.CoreErr.Code != "" || stopped.AdapterErr.Code != "" || stopped.EndedAt.IsZero() {
				t.Fatalf("stopped=%+v", stopped)
			}
		})
	}
}
func TestIndependentStatusTracksZeroMatchLogsAndAdapterReorg(t *testing.T) {
	base := bridgeFixture(t, common.Hash{}, 16, 1, 1, 1)
	first := bridgeFixture(t, base.header.Hash(), 17, 2, 1, 1)
	fork := bridgeFixture(t, base.header.Hash(), 17, 3, 1, 1)
	peer := newBridgePeer(t, base, first, fork)
	client := bridgeClient(t, peer)
	sink := newBridgeSink("logs", 0)
	sink.query = ethereum.FilterQuery{Addresses: []common.Address{common.HexToAddress("0x1234")}, Topics: [][]common.Hash{{crypto.Keccak256Hash([]byte("Other(uint256)"))}}}
	sub, err := sink.subscribe(t.Context(), client)
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Unsubscribe()
	for _, block := range []*bridgeBlock{base, first} {
		peer.push(t, block)
		state := awaitBridgeStatus(t, client, func(s ethguard.SubscriptionStatus) bool {
			return s.LastBlockNumber == block.header.Number.Uint64() && s.ContentVersion == s.PathVersion && !s.LastNativeDeliveredAt.IsZero()
		})
		if state.LastContentAt.IsZero() || state.PendingDelivery != 0 || !state.LastDeliveredAt.IsZero() {
			t.Fatalf("zero-match progress=%+v", state)
		}
	}
	sink.assertOpenAndEmpty(t)
	peer.push(t, fork)
	bridgeTerminal(t, sub, ethguard.ErrReorgDetected)
	state := awaitBridgeStatus(t, client, func(s ethguard.SubscriptionStatus) bool { return s.Phase == "failed" })
	if state.AdapterErr.Code != "reorg" || state.CoreErr.Code != "" {
		t.Fatalf("reorg cause=%+v", state)
	}
}
