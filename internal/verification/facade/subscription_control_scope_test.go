package ethguard_test

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/codermaybe/ethguard"
	"github.com/codermaybe/ethguard/ethadapter"
	"github.com/codermaybe/ethguard/rpctest"
	"github.com/ethereum/go-ethereum/common"
)

func TestSubscriptionControlScopeDefaultMultiSourceDelivery(t *testing.T) {
	for _, topology := range []struct {
		name string
		http int
		wss  int
	}{
		{name: "five-wss", wss: 5},
		{name: "two-http-three-wss", http: 2, wss: 3},
	} {
		t.Run(topology.name, func(t *testing.T) {
			block := adapterSubscriptionFixture(t, common.Hash{}, 17, 1, 1, 1)
			endpoints := make([]string, 0, topology.http+topology.wss)
			for range topology.http {
				node := rpctest.NewNode(1)
				t.Cleanup(node.Close)
				node.Handle("eth_getBlockByHash", func(call rpctest.Call) (any, error) {
					if len(call.Params) != 2 {
						return nil, fmt.Errorf("expected block hash and full-transaction flag")
					}
					var hash common.Hash
					if err := json.Unmarshal(call.Params[0], &hash); err != nil {
						return nil, err
					}
					if hash != block.header.Hash() {
						return nil, nil
					}
					if string(call.Params[1]) == "true" {
						return block.blockRaw, nil
					}
					return block.headerRaw, nil
				})
				node.Return("eth_getBlockReceipts", block.receiptsRaw)
				endpoints = append(endpoints, node.URL())
			}
			peers := make([]*adapterSubscriptionPeer, topology.wss)
			for i := range peers {
				peers[i] = newAdapterSubscriptionPeer(t, block)
				endpoints = append(endpoints, peers[i].url)
			}
			// This is nominal admission capacity, not a 64 GiB allocation. Keep
			// Heavy admission out of the default Head control-scope regression.
			core, err := ethguard.Open(ethguard.Config{ChainID: 1, Endpoints: endpoints, MaxMemoryBytes: adapterTestCapacity})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(core.Close)
			var connectionBytes uint64
			retired := func(t *testing.T) {
				t.Helper()
				for _, peer := range peers {
					peer.wait(t, func(_ []adapterSubscriptionRequest, n int) bool { return n == 0 })
				}
				adapterSubscriptionEventually(t, func() bool {
					status := core.Status()
					m := status.Memory
					if m.ResidentOwners != uint64(len(peers)) || m.Entries != 0 || m.Waiters != 0 || m.ActiveBytes != 0 || m.ActiveWorkItems != 0 || m.EvidenceActiveBytes != 0 {
						return false
					}
					for _, stream := range status.Subscriptions {
						if stream.EndedAt.IsZero() || stream.PendingNative != 0 || stream.PendingDelivery != 0 {
							return false
						}
					}
					return true
				})
				m := core.Status().Memory
				if connectionBytes == 0 {
					connectionBytes = m.ResidentBytes
				}
				if m.ResidentBytes != connectionBytes || m.TotalBytes != m.BaselineBytes+m.EvidenceDeclaredBytes+connectionBytes {
					t.Fatalf("retired stream retained a dynamic charge: %+v", m)
				}
			}
			gateSetup := func(t *testing.T) (await, release func()) {
				t.Helper()
				gate := make(chan struct{})
				offsets := make([]int, len(peers))
				for i, peer := range peers {
					peer.mu.Lock()
					offsets[i] = len(peer.requests)
					peer.gate = gate
					peer.mu.Unlock()
				}
				release = sync.OnceFunc(func() {
					close(gate)
					for _, peer := range peers {
						peer.mu.Lock()
						peer.gate = nil
						peer.mu.Unlock()
					}
				})
				t.Cleanup(release)
				return func() {
					// Keep every source's control round live until all sources
					// have reached registration, independent of scheduling.
					for i, peer := range peers {
						peer.wait(t, func(requests []adapterSubscriptionRequest, _ int) bool {
							for _, request := range requests[offsets[i]:] {
								if request.Method == "eth_subscribe" {
									return true
								}
							}
							return false
						})
					}
					release()
				}, release
			}
			push := func(t *testing.T) {
				t.Helper()
				for _, peer := range peers {
					peer.push(t, block)
				}
			}
			assertBasis := func(t *testing.T) {
				t.Helper()
				for _, stream := range core.Status().Subscriptions {
					if stream.EndedAt.IsZero() && (stream.Basis != len(peers) || stream.Required != len(peers)/2+1 || stream.Support < stream.Required) {
						t.Fatalf("delivery changed the fixed subscription majority: %+v", stream)
					}
				}
			}
			// Register, consume, and retire one stream at a time: this tests
			// default policies, not a burst of unrelated setup admissions.
			for _, kind := range []string{"heads", "logs", "receipts"} {
				t.Run("native-"+kind, func(t *testing.T) {
					awaitSetup, releaseSetup := gateSetup(t)
					defer releaseSetup()
					stream, err := measurementNativeSubscribe(t.Context(), core, kind)
					if err != nil {
						t.Fatalf("default %s setup: %v", kind, err)
					}
					t.Cleanup(func() { _ = stream.close() })
					awaitSetup()
					push(t)
					ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
					defer cancel()
					hash, count, err := stream.next(ctx)
					if err != nil || hash != block.header.Hash() || count != 1 {
						t.Fatalf("default %s delivery hash=%s rows=%d: %v", kind, hash, count, err)
					}
					assertBasis(t)
					if err := stream.close(); err != nil {
						t.Fatalf("native %s Close: %v", kind, err)
					}
					retired(t)
				})
			}
			t.Run("adapter-receipts", func(t *testing.T) {
				awaitSetup, releaseSetup := gateSetup(t)
				defer releaseSetup()
				sink := newAdapterSubscriptionSink("receipts", 0)
				sub, err := sink.subscribe(t.Context(), ethadapter.New(core))
				if err != nil {
					t.Fatalf("default adapter receipts setup: %v", err)
				}
				t.Cleanup(sub.Unsubscribe)
				awaitSetup()
				push(t)
				receipts := adapterSubscriptionAwait(t, sink.receipts)
				if len(receipts) != 1 || receipts[0].BlockHash != block.header.Hash() || receipts[0].TxHash != block.receipts[0].TxHash || receipts[0].Status != 1 || len(receipts[0].Logs) != 1 || receipts[0].Logs[0].TxHash != block.logs[0].TxHash {
					t.Fatalf("adapter delivered invalid fixture receipts: %+v", receipts)
				}
				assertBasis(t)
				sub.Unsubscribe()
				adapterSubscriptionWaitDone(t, sub, nil)
				sink.assertOpenAndEmpty(t)
				retired(t)
			})
			core.Close()
			for _, peer := range peers {
				peer.wait(t, func(_ []adapterSubscriptionRequest, n int) bool {
					return n == 0 && len(peer.connections) == 0
				})
			}
			adapterAwaitConnectionRetirement(t, core)
			adapterIdle(t, core)
		})
	}
}
