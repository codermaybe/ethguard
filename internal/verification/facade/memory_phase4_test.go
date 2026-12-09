package ethguard_test

import (
	"context"
	"encoding/json"
	"math/big"
	"sync"
	"testing"
	"time"

	"github.com/codermaybe/ethguard/ethadapter"
	"github.com/ethereum/go-ethereum/core/types"
)

func TestMemoryPhase4OneGiBBlockSmallAndSubscription(t *testing.T) {
	fixture := makeMeasurementBlock(t, 5<<20, 0)
	var header types.Header
	if err := json.Unmarshal(fixture.core, &header); err != nil {
		t.Fatal(err)
	}
	first := &adapterSubscriptionBlock{
		header: &header, blockRaw: fixture.raw,
		headerRaw: adapterSubscriptionJSON(t, adapterSubscriptionHeaderFields(t, &header)),
	}
	second := adapterSubscriptionFixture(t, header.Hash(), header.Number.Uint64()+1, 1, 1, 1)
	peers := make([]*adapterSubscriptionPeer, 3)
	endpoints := make([]string, len(peers))
	for i := range peers {
		peers[i] = newAdapterSubscriptionPeer(t, first, second)
		endpoints[i] = peers[i].url
	}
	core := measurementOpen(t, endpoints, 1<<30)
	client := ethadapter.New(core)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	sink := newAdapterSubscriptionSink("heads", 2)
	stream, err := sink.subscribe(ctx, client)
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Unsubscribe()
	for _, peer := range peers {
		peer.push(t, first)
	}
	if hash, count, err := measurementAdapterReceive(ctx, sink); err != nil || hash != header.Hash() || count != 1 {
		t.Fatalf("initial subscribed head: hash=%s count=%d err=%v", hash, count, err)
	}

	// The live subscription retains its native/bridge/connection owners while
	// a full Heavy call overlaps fast queries on the same one-GiB client.
	start := make(chan struct{})
	var work sync.WaitGroup
	work.Go(func() {
		<-start
		block, err := client.BlockByNumber(ctx, new(big.Int).Set(header.Number))
		if err != nil || block == nil || block.Hash() != header.Hash() || len(block.Transactions()) != 64 {
			t.Errorf("one-GiB full block: %v / %v", block, err)
		}
	})
	for range 2 {
		work.Go(func() {
			<-start
			for range 2 {
				chain, err := client.ChainID(ctx)
				if err != nil || chain == nil || chain.Uint64() != 1 {
					t.Errorf("concurrent Small query: %v / %v", chain, err)
				}
			}
		})
	}
	close(start)
	work.Wait()
	for _, peer := range peers {
		peer.push(t, second)
	}
	if hash, count, err := measurementAdapterReceive(ctx, sink); err != nil || hash != second.header.Hash() || count != 1 {
		t.Fatalf("subscription after Heavy call: hash=%s count=%d err=%v", hash, count, err)
	}
	memory := core.Status().Memory
	measurementAssertNoRejections(t, "one-GiB mixed workload", memory)
	if memory.PeakEntries < 2 || memory.PeakTotalBytes > 1<<30 || memory.EverOverflow || memory.CurrentOverflow {
		t.Fatalf("mixed workload did not overlap within its capacity: %+v", memory)
	}
	t.Logf("one-GiB mixed workload: nominal peak=%d entries peak=%d", memory.PeakTotalBytes, memory.PeakEntries)
	stream.Unsubscribe()
	adapterSubscriptionWaitDone(t, stream, nil)
	core.Close()
	measurementWait(t, "mixed workload retirement", 10*time.Second, func() bool {
		return measurementRetired(core.Status().Memory)
	})
}
