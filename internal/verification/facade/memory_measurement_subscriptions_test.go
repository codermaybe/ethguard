package ethguard_test

import (
	"context"
	"crypto/sha256"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/codermaybe/ethguard"
	"github.com/codermaybe/ethguard/ethadapter"
	"github.com/codermaybe/ethguard/ethapi"
	"github.com/codermaybe/ethguard/rpc"
	ethereum "github.com/ethereum/go-ethereum"
	"github.com/ethereum/go-ethereum/common"
)

type measurementNativeStream struct {
	kind  string
	next  func(context.Context) (common.Hash, int, error)
	close func() error
}

// Setup completes each registration on every peer before creating the next
// stream, so the fixture's numbered IDs identify the same stream on all peers.
func measurementPushSubscription(t *testing.T, peer *adapterSubscriptionPeer, block *adapterSubscriptionBlock, ordinal int) {
	t.Helper()
	id := fmt.Sprintf("adapterSubscription-%d", ordinal)
	peer.mu.Lock()
	conn := peer.subs[id]
	peer.mu.Unlock()
	if conn == nil {
		t.Fatalf("measurement subscription %s is not registered", id)
	}
	raw := adapterSubscriptionJSON(t, map[string]any{"jsonrpc": "2.0", "method": "eth_subscription", "params": map[string]any{"subscription": id, "result": block.headerRaw}})
	peer.writeMu.Lock()
	err := conn.WriteText(raw)
	peer.writeMu.Unlock()
	if err != nil {
		t.Fatalf("measurement subscription %s push: %v", id, err)
	}
}

func measurementAssertNoRejections(t *testing.T, phase string, m ethguard.MemoryStatus) {
	t.Helper()
	if m.RejectedCapacity != 0 || m.RejectedEntries != 0 || m.RejectedQueue != 0 || m.RejectedWaitTimeout != 0 || m.RejectedResident != 0 || m.RejectedShape != 0 {
		t.Fatalf("%s encountered a resource rejection: %+v", phase, m)
	}
}

func measurementAdapterReceive(ctx context.Context, sink *adapterSubscriptionSink) (common.Hash, int, error) {
	switch sink.kind {
	case "heads":
		select {
		case row, open := <-sink.heads:
			if !open || row == nil {
				return common.Hash{}, 0, fmt.Errorf("head channel ended before delivery")
			}
			return row.Hash(), 1, nil
		case <-ctx.Done():
			return common.Hash{}, 0, ctx.Err()
		}
	case "logs":
		select {
		case row, open := <-sink.logs:
			if !open {
				return common.Hash{}, 0, fmt.Errorf("logs channel ended before delivery")
			}
			return row.BlockHash, 1, nil
		case <-ctx.Done():
			return common.Hash{}, 0, ctx.Err()
		}
	case "receipts":
		select {
		case rows, open := <-sink.receipts:
			if !open || len(rows) == 0 || rows[0] == nil {
				return common.Hash{}, 0, fmt.Errorf("receipt channel ended before delivery")
			}
			return rows[0].BlockHash, len(rows), nil
		case <-ctx.Done():
			return common.Hash{}, 0, ctx.Err()
		}
	default:
		panic("invalid measurement adapter stream")
	}
}

func measurementNativeSubscribe(ctx context.Context, core *ethguard.Client, kind string) (measurementNativeStream, error) {
	switch kind {
	case "heads":
		stream, err := core.SubscribeNewHead(ctx)
		if err != nil {
			return measurementNativeStream{}, err
		}
		return measurementNativeStream{kind: kind, close: stream.Close, next: func(ctx context.Context) (common.Hash, int, error) {
			event, err := stream.Next(ctx)
			if err != nil || len(event.Path.Appended) != 1 || event.Path.Appended[0].Header == nil {
				return common.Hash{}, 0, fmt.Errorf("native head delta=%d: %w", len(event.Path.Appended), err)
			}
			return common.Hash(event.Path.Appended[0].Node.Hash), 1, nil
		}}, nil
	case "logs":
		stream, err := core.SubscribeFilterLogs(ctx, ethapi.FilterQuery{FilterByBlockRange: &ethapi.FilterQueryRange{}})
		if err != nil {
			return measurementNativeStream{}, err
		}
		return measurementNativeStream{kind: kind, close: stream.Close, next: func(ctx context.Context) (common.Hash, int, error) {
			event, err := stream.Next(ctx)
			if err != nil || len(event.Path.Appended) != 1 {
				return common.Hash{}, 0, fmt.Errorf("native logs delta=%d: %w", len(event.Path.Appended), err)
			}
			row := event.Path.Appended[0]
			if row.Proof != ethguard.LogsBlockCommitment {
				return common.Hash{}, 0, fmt.Errorf("logs did not use the block commitment: %v", row.Proof)
			}
			return common.Hash(row.Node.Hash), len(row.Logs), nil
		}}, nil
	case "receipts":
		stream, err := core.SubscribeTransactionReceipts(ctx, nil)
		if err != nil {
			return measurementNativeStream{}, err
		}
		return measurementNativeStream{kind: kind, close: stream.Close, next: func(ctx context.Context) (common.Hash, int, error) {
			event, err := stream.Next(ctx)
			if err != nil || len(event.Path.Appended) != 1 {
				return common.Hash{}, 0, fmt.Errorf("native receipt delta=%d: %w", len(event.Path.Appended), err)
			}
			row := event.Path.Appended[0]
			return common.Hash(row.Node.Hash), len(row.Receipts), nil
		}}, nil
	default:
		panic("invalid measurement native stream")
	}
}

func subscriptionMeasurementScenario(t *testing.T, name string) (measurementScenario, bool) {
	if name != "subscriptions-n3-observe" && name != "subscriptions-n3-enforce" {
		return measurementScenario{}, false
	}
	const rows = 16
	first := adapterSubscriptionFixture(t, common.Hash{}, 17, 1, rows, rows)
	second := adapterSubscriptionFixture(t, first.header.Hash(), 18, 2, rows, rows)
	blocks := []*adapterSubscriptionBlock{first, second}
	parts := make([][]byte, 0, 6)
	hashes := make([]string, 0, 6)
	for _, block := range blocks {
		for _, raw := range [][]byte{block.headerRaw, block.blockRaw, block.receiptsRaw} {
			parts = append(parts, raw)
			hashes = append(hashes, fmt.Sprintf("%x", sha256.Sum256(raw)))
		}
	}
	peers := make([]*adapterSubscriptionPeer, 3)
	endpoints := make([]string, 3)
	for i := range peers {
		peers[i] = newAdapterSubscriptionPeer(t, blocks...)
		endpoints[i] = peers[i].url
	}
	capacity := uint64(0)
	if name == "subscriptions-n3-enforce" {
		capacity = measurementPositiveLimit
	}
	core, err := ethguard.Open(ethguard.Config{ChainID: 1, Endpoints: endpoints, MaxMemoryBytes: capacity})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(core.Close)
	client := ethadapter.New(core)
	var natives []measurementNativeStream
	var adapters []ethereum.Subscription
	var sinks []*adapterSubscriptionSink
	var finishOnce sync.Once
	finish := func() {
		finishOnce.Do(func() {
			for _, stream := range adapters {
				stream.Unsubscribe()
				adapterSubscriptionWaitDone(t, stream, nil)
			}
			for _, stream := range natives {
				if err := stream.close(); err != nil {
					t.Errorf("native %s close: %v", stream.kind, err)
				}
			}
			core.Close()
			for _, peer := range peers {
				peer.stop() // joins real peer handlers after connection closure.
			}
		})
	}
	t.Cleanup(finish)
	return measurementScenario{
		Core: core, FixtureSHA256: measurementFixtureHash(append(parts, []byte(`"0x1"`), []byte(`true`))...),
		Parameters: map[string]any{
			"n": 3, "native_streams": 3, "adapter_streams": 3, "rounds": 2, "transactions_per_block": rows, "logs_per_block": rows,
			"enforcing": capacity != 0, "capacity_bytes": capacity, "load": "six-live-streams-with-consumer-pause", "consumer_pause_ms": 100,
			"push_schedule":  "serial-by-stream-three-sources",
			"fixture_sha256": hashes, "fixture_order": "first(header,block,receipts),second(header,block,receipts),chainId,unsubscribe-result",
			"recorded_operations": "1 Sample + 6 Subscribe + 6 native Next + 36 adapter channel receives", "total_operations": 49,
			"expected_outcomes": map[string]int{"success": 49},
		},
		Run: func(rec *measurementRecorder) {
			ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
			defer cancel()
			started := time.Now()
			observations, err := core.Sample(ctx, "eth_chainId")
			rec.Record(time.Since(started), err)
			if err != nil || len(observations) != 3 {
				t.Fatalf("connection sample=%d: %v", len(observations), err)
			}
			for _, observation := range observations {
				if observation.Response.Exchange.Progress != rpc.ExchangeCompleted || observation.Response.Answer.Kind != rpc.AnswerResult {
					t.Fatalf("connection sample did not complete: %+v", observation)
				}
			}
			connection := core.Status().Memory
			if connection.ResidentOwners != 3 || connection.ResidentBytes == 0 {
				t.Fatalf("three connection owners: %+v", connection)
			}
			rec.Checkpoint("connected")
			// This case measures six live slow consumers. Register one stream
			// on all sources and retire its control rounds before starting the
			// next, so setup does not accidentally become an entry-limit burst.
			awaitRegistration := func(established int) {
				for _, peer := range peers {
					peer.wait(t, func(requests []adapterSubscriptionRequest, subscriptions int) bool {
						count := 0
						for _, request := range requests {
							if request.Method == "eth_subscribe" {
								count++
							}
						}
						return subscriptions == established && count == established
					})
				}
				adapterSubscriptionEventually(t, func() bool {
					u := core.Status().Memory
					return u.Entries == 0 && u.ActiveBytes == 0 && u.ActiveWorkItems == 0
				})
				measurementAssertNoRejections(t, fmt.Sprintf("stream %d registration", established), core.Status().Memory)
			}
			for _, kind := range []string{"heads", "logs", "receipts"} {
				started := time.Now()
				stream, err := measurementNativeSubscribe(ctx, core, kind)
				rec.Record(time.Since(started), err)
				if err != nil {
					t.Fatalf("native %s setup: %v", kind, err)
				}
				natives = append(natives, stream)
				awaitRegistration(len(natives) + len(adapters))
				sink := newAdapterSubscriptionSink(kind, 0)
				started = time.Now()
				adapted, err := sink.subscribe(ctx, client)
				rec.Record(time.Since(started), err)
				if err != nil {
					t.Fatalf("adapter %s setup: %v", kind, err)
				}
				adapters, sinks = append(adapters, adapted), append(sinks, sink)
				awaitRegistration(len(natives) + len(adapters))
			}
			wholeNative := 2 * (3*ethguard.DefaultHeadSubscriptionPolicy().MemoryBytes + ethguard.DefaultLogsSubscriptionPolicy().MemoryBytes + ethguard.DefaultReceiptsSubscriptionPolicy().MemoryBytes)
			wantR := connection.ResidentBytes + wholeNative + 3*(256<<20)
			if u := core.Status().Memory; u.ResidentOwners != 12 || u.ResidentBytes != wantR {
				t.Fatalf("native/bridge/connection ownership: %+v want R=%d", u, wantR)
			}
			rec.Checkpoint("subscribed")
			methods := []string{"eth_subscribe:newHeads", "eth_subscribe:newHeads", "eth_subscribe:logs", "eth_subscribe:logs", "eth_subscribe:transactionReceipts", "eth_subscribe:transactionReceipts"}
			for round, block := range blocks {
				// Stage one stream's three-source input at a time. All six streams
				// retain pending data together before any consumer is released;
				// simultaneous event-burst admission is a separate workload.
				for index, method := range methods {
					for _, peer := range peers {
						measurementPushSubscription(t, peer, block, index+1)
					}
					phase := fmt.Sprintf("round %d stream %d pending", round+1, index+1)
					measurementWait(t, phase, 10*time.Second, func() bool {
						status := core.Status()
						measurementAssertNoRejections(t, phase, status.Memory)
						pending := false
						for _, stream := range status.Subscriptions {
							if stream.Method == method && stream.Adapter == (index%2 == 1) {
								pending = (!stream.Adapter && stream.PendingNative > 0) || (stream.Adapter && stream.PendingDelivery > 0)
							}
						}
						return pending && status.Memory.Entries == 0 && status.Memory.ActiveBytes == 0 && status.Memory.ActiveWorkItems == 0
					})
				}
				// This is a real pending-delivery handshake. The subsequent pause
				// deliberately prolongs slow consumption for sampling; it is not
				// used to infer completion or retirement.
				adapterSubscriptionEventually(t, func() bool {
					measurementAssertNoRejections(t, "all six slow consumers", core.Status().Memory)
					nativePending, adapterPending := 0, 0
					for _, status := range core.Status().Subscriptions {
						if status.Adapter && status.PendingDelivery > 0 {
							adapterPending++
						} else if !status.Adapter && status.PendingNative > 0 {
							nativePending++
						}
					}
					return nativePending == 3 && adapterPending == 3
				})
				if u := core.Status().Memory; u.ResidentOwners != 12 || u.ResidentBytes != wantR {
					t.Fatalf("slow consumers lost resident ownership: %+v", u)
				}
				rec.Checkpoint(fmt.Sprintf("slow-consumer-%d", round+1))
				pause := time.NewTimer(100 * time.Millisecond)
				select {
				case <-pause.C:
				case <-ctx.Done():
					pause.Stop()
					t.Fatal(ctx.Err())
				}
				for _, stream := range natives {
					started := time.Now()
					hash, count, err := stream.next(ctx)
					rec.Record(time.Since(started), err)
					want := rows
					if stream.kind == "heads" {
						want = 1
					}
					if err != nil || hash != block.header.Hash() || count != want {
						t.Fatalf("native %s hash=%s rows=%d want=%d: %v", stream.kind, hash, count, want, err)
					}
				}
				for _, sink := range sinks {
					count := 1
					if sink.kind == "logs" {
						count = rows
					}
					for range count {
						started := time.Now()
						hash, delivered, err := measurementAdapterReceive(ctx, sink)
						rec.Record(time.Since(started), err)
						want := 1
						if sink.kind == "receipts" {
							want = rows
						}
						if err != nil || hash != block.header.Hash() || delivered != want {
							t.Fatalf("adapter %s hash=%s want=%s rows=%d want=%d: %v", sink.kind, hash, block.header.Hash(), delivered, want, err)
						}
					}
				}
				measurementWait(t, fmt.Sprintf("round %d drained", round+1), 10*time.Second, func() bool {
					status := core.Status()
					measurementAssertNoRejections(t, "consumer drain", status.Memory)
					for _, stream := range status.Subscriptions {
						if stream.PendingNative != 0 || stream.PendingDelivery != 0 {
							return false
						}
					}
					return status.Memory.Entries == 0 && status.Memory.ActiveBytes == 0 && status.Memory.ActiveWorkItems == 0
				})
			}
			rec.Checkpoint("drained")
		},
		Finish: finish,
	}, true
}
