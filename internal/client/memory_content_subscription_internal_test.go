package client

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"strings"
	"testing"
	"time"

	"github.com/codermaybe/ethguard/ethapi"
	"github.com/codermaybe/ethguard/internal/rpccall/methods"
	"github.com/codermaybe/ethguard/internal/runtime"
	sub "github.com/codermaybe/ethguard/internal/subscription"
	"github.com/codermaybe/ethguard/rpc"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/trie"
)

func contentMemoryJSON(t *testing.T, value any) json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// One signed transaction and one committed log force both content RPCs and
// their proof paths; an empty block would bypass the receipts round entirely.
func contentMemoryBlock(t *testing.T) (json.RawMessage, func(string, []json.RawMessage) (json.RawMessage, error)) {
	t.Helper()
	key, err := crypto.HexToECDSA(strings.Repeat("01", 32))
	if err != nil {
		t.Fatal(err)
	}
	to := common.HexToAddress("0x1111111111111111111111111111111111111111")
	tx, err := types.SignNewTx(key, types.LatestSignerForChainID(big.NewInt(1)), &types.LegacyTx{To: &to, Gas: 21000, GasPrice: big.NewInt(2), Value: new(big.Int)})
	if err != nil {
		t.Fatal(err)
	}
	receipt := &types.Receipt{Status: 1, CumulativeGasUsed: 21000, Logs: []*types.Log{{Address: to, Topics: []common.Hash{common.HexToHash("0x1")}, Data: []byte{1, 2}}}}
	receipt.Bloom = types.CreateBloom(receipt)
	head := &types.Header{UncleHash: types.EmptyUncleHash, Number: big.NewInt(16), Difficulty: big.NewInt(1), Time: 192, GasLimit: 30000000, GasUsed: 21000, TxHash: types.DeriveSha(types.Transactions{tx}, trie.NewStackTrie(nil)), ReceiptHash: types.DeriveSha(types.Receipts{receipt}, trie.NewStackTrie(nil)), Bloom: receipt.Bloom}
	header := validClientHeader(t, contentMemoryJSON(t, head))
	var block, transaction map[string]any
	if err := json.Unmarshal(header, &block); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(contentMemoryJSON(t, tx), &transaction); err != nil {
		t.Fatal(err)
	}
	from := crypto.PubkeyToAddress(key.PublicKey).Hex()
	transaction["from"], transaction["blockHash"], transaction["blockNumber"], transaction["transactionIndex"], transaction["blockTimestamp"] = from, head.Hash().Hex(), "0x10", "0x0", "0xc0"
	block["transactions"], block["uncles"], block["size"] = []map[string]any{transaction}, []string{}, "0x321"
	full := contentMemoryJSON(t, block)
	rows := contentMemoryJSON(t, []map[string]any{{"type": "0x0", "status": "0x1", "cumulativeGasUsed": "0x5208", "gasUsed": "0x5208", "effectiveGasPrice": "0x2", "logsBloom": hexutil.Encode(receipt.Bloom.Bytes()), "transactionHash": tx.Hash().Hex(), "transactionIndex": "0x0", "blockHash": head.Hash().Hex(), "blockNumber": "0x10", "from": from, "to": to.Hex(), "contractAddress": nil, "logs": []map[string]any{{"address": to.Hex(), "topics": receipt.Logs[0].Topics, "data": "0x0102", "blockHash": head.Hash().Hex(), "blockNumber": "0x10", "transactionHash": tx.Hash().Hex(), "transactionIndex": "0x0", "logIndex": "0x0", "removed": false}}}})
	return header, func(method string, params []json.RawMessage) (json.RawMessage, error) {
		if len(params) == 0 || string(params[0]) != fmt.Sprintf("%q", head.Hash().Hex()) {
			return nil, fmt.Errorf("content call lost hash binding: %s %s", method, params)
		}
		switch method {
		case methods.MethodGetBlockByHash:
			if len(params) == 2 && string(params[1]) == "false" {
				return header, nil
			}
			return full, nil
		case methods.MethodGetBlockReceipts:
			return rows, nil
		}
		return nil, fmt.Errorf("unexpected content method %s", method)
	}
}

func contentMemoryPolicies(t *testing.T) (*runtime.CallMemoryPolicy, sub.LogsSubscriptionPolicy, sub.ReceiptsSubscriptionPolicy) {
	t.Helper()
	policy, head := clientHeadMemoryPolicies(t)
	// Make an ordinary call large enough to block filter setup even
	// before the new composite stream has claimed its resident capacity.
	policy.Heavy.FixedBytes = 15 << 20
	policy.Dynamic.FixedBytes = 15 << 20
	policy.MaxCalls, policy.MaxWaiters, policy.WaitTimeout = 4, 3, 3*time.Second
	specs, err := sub.ContentResourceSpecs(head.MaxMessageBytes, 4096, 1)
	if err != nil {
		t.Fatal(err)
	}
	amount := clientWorksetAmount(policy.Heavy, 1)
	var largest uint64
	for _, spec := range [...]sub.RoundSpec{specs.Head, specs.Fetch, specs.Header, specs.Resolve} {
		largest = max(largest, amount+spec.WorkingBytes)
	}
	content := uint64(4 << 20)
	policy.CapacityBytes = policy.BaselineBytes + policy.Duplex.ResidentBytes + head.MemoryBytes + content + largest
	logs := sub.LogsSubscriptionPolicy{Head: head, MemoryBytes: content, MaxResponseBytes: 4096, MaxConcurrentRequests: 1, RequestTimeout: 2 * time.Second}
	receipts := sub.ReceiptsSubscriptionPolicy{Head: head, MemoryBytes: content, MaxResponseBytes: 4096, MaxConcurrentRequests: 1, RequestTimeout: 2 * time.Second}
	return policy, logs, receipts
}

type memoryContentStream interface{ Close() error }

func openMemoryContentStream(t *testing.T, c *Client, ctx context.Context, kind string, logs sub.LogsSubscriptionPolicy, receipts sub.ReceiptsSubscriptionPolicy) (memoryContentStream, func(context.Context) error, error) {
	t.Helper()
	if kind == "logs" {
		s, err := c.SubscribeFilterLogs(ctx, ethapi.FilterQuery{FilterByBlockRange: &ethapi.FilterQueryRange{}}, logs)
		if err != nil {
			return nil, nil, err
		}
		return s, func(ctx context.Context) error {
			e, err := s.Next(ctx)
			if err != nil {
				return err
			}
			if len(e.Path.Appended) != 1 || len(e.Path.Appended[0].Logs) != 1 || e.Path.Appended[0].Proof != sub.LogsBlockCommitment {
				return fmt.Errorf("nonempty logs proof missing: %+v", e)
			}
			return nil
		}, nil
	}
	s, err := c.SubscribeTransactionReceipts(ctx, nil, receipts)
	if err != nil {
		return nil, nil, err
	}
	return s, func(ctx context.Context) error {
		e, err := s.Next(ctx)
		if err != nil {
			return err
		}
		if len(e.Path.Appended) != 1 || len(e.Path.Appended[0].Receipts) != 1 || e.Path.Appended[0].Proof != sub.ReceiptsBlockCommitment || e.Path.Appended[0].ReceiptSupport.Status != rpc.Forwarded {
			return fmt.Errorf("nonempty receipts proof missing: %+v", e)
		}
		return nil
	}, nil
}

func TestMemoryContentRealStreamsShareOrdinaryCallsAndCloseCombinedOwner(t *testing.T) {
	for _, transport := range []string{"wss", "ipc"} {
		for _, kind := range []string{"logs", "receipts"} {
			t.Run(transport+"/"+kind, func(t *testing.T) {
				header, lookup := contentMemoryBlock(t)
				endpoint, peer := clientHeadMemoryPeer(t, transport, header, lookup)
				policy, logs, receipts := contentMemoryPolicies(t)
				c, err := openWithCallMemory(Config{ChainID: 1, Endpoints: []string{endpoint}}, policy)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(c.Close)
				ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
				defer cancel()
				ordinary, stopOrdinary := context.WithCancel(ctx)
				defer stopOrdinary()
				ordinaryResult := make(chan error, 1)
				go func() {
					_, _, err := c.PendingCodeAt(ordinary, ethapi.Address("0x"+strings.Repeat("0", 40)))
					ordinaryResult <- err
				}()
				select {
				case <-peer.codeEntered:
				case <-ctx.Done():
					t.Fatal("ordinary call did not start")
				}
				type opened struct {
					stream memoryContentStream
					next   func(context.Context) error
					err    error
				}
				created := make(chan opened, 1)
				go func() {
					s, next, err := openMemoryContentStream(t, c, ctx, kind, logs, receipts)
					created <- opened{s, next, err}
				}()
				waitMemoryState(t, c, func(u runtime.CallMemoryUsage) bool { return u.Waiters == 1 && u.Entries == 2 })
				if usage := c.runtime.CallMemoryUsage(); usage.Residents != 1 || peer.subscribes.Load() != 0 || peer.blocks.Load() != 0 || peer.receipts.Load() != 0 {
					t.Fatalf("waiting setup crossed R/network cut: %+v", usage)
				}
				stopOrdinary()
				if err := <-ordinaryResult; !errors.Is(err, context.Canceled) {
					t.Fatalf("ordinary cancellation: %v", err)
				}
				peer.unblockCode()
				var result opened
				select {
				case result = <-created:
				case <-ctx.Done():
					t.Fatal("content setup stayed blocked")
				}
				if result.err != nil {
					t.Fatal(result.err)
				}
				t.Cleanup(func() { _ = result.stream.Close() })
				if err := result.next(ctx); err != nil {
					t.Fatal(err)
				}
				waitMemoryState(t, c, func(u runtime.CallMemoryUsage) bool { return u.Entries == 0 && u.ReservedBytes == 0 })
				if usage := c.runtime.CallMemoryUsage(); usage.Residents != 2 || usage.ResidentReservedBytes != policy.Duplex.ResidentBytes+logs.Head.MemoryBytes+logs.MemoryBytes || peer.connections.Load() != 1 || peer.subscribes.Load() != 1 || peer.blocks.Load() != 1 || peer.receipts.Load() != 1 {
					t.Fatalf("content ownership/calls: %+v connections=%d subscribe=%d blocks=%d receipts=%d", usage, peer.connections.Load(), peer.subscribes.Load(), peer.blocks.Load(), peer.receipts.Load())
				}
				if err := result.stream.Close(); err != nil {
					t.Fatal(err)
				}
				waitMemoryState(t, c, func(u runtime.CallMemoryUsage) bool { return u.Residents == 1 })
				if peer.unsubscribes.Load() != 1 {
					t.Fatal("composite close skipped real unsubscribe")
				}
				c.Close()
				waitMemoryState(t, c, func(u runtime.CallMemoryUsage) bool { return u.Residents == 0 && u.Entries == 0 })
				if usage := c.runtime.CallMemoryUsage(); usage.TotalReservedBytes != policy.BaselineBytes {
					t.Fatalf("combined owner survived actual close: %+v", usage)
				}
			})
		}
	}
}

func TestMemoryContentSingleEntryStartsAllRounds(t *testing.T) {
	for _, kind := range []string{"logs", "receipts"} {
		t.Run(kind, func(t *testing.T) {
			header, lookup := contentMemoryBlock(t)
			endpoint, _ := clientHeadMemoryPeer(t, "wss", header, lookup)
			policy, logs, receipts := contentMemoryPolicies(t)
			policy.MaxCalls, policy.MaxWaiters, policy.WaitTimeout = 1, 0, 0
			c, err := openWithCallMemory(Config{ChainID: 1, Endpoints: []string{endpoint}}, policy)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(c.Close)
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			stream, next, err := openMemoryContentStream(t, c, ctx, kind, logs, receipts)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = stream.Close() })
			if err := next(ctx); err != nil {
				t.Fatalf("MaxCalls=1 composite self-blocked: %v", err)
			}
		})
	}
}

func TestMemoryContentRejectsCombinedCapacityAndOriginalQueryBeforeNetwork(t *testing.T) {
	for _, kind := range []string{"logs", "receipts"} {
		for _, failure := range []string{"resident", "maximum round", "input", "raw extra", "topics"} {
			if kind != "logs" && (failure == "raw extra" || failure == "topics") {
				continue
			}
			t.Run(kind+"/"+failure, func(t *testing.T) {
				header, lookup := contentMemoryBlock(t)
				endpoint, peer := clientHeadMemoryPeer(t, "wss", header, lookup)
				policy, logs, receipts := contentMemoryPolicies(t)
				if failure == "maximum round" {
					policy.CapacityBytes--
				}
				if failure == "resident" {
					logs.MemoryBytes = policy.CapacityBytes
					receipts.MemoryBytes = policy.CapacityBytes
				}
				if failure == "input" || failure == "raw extra" || failure == "topics" {
					policy.Heavy.Limits.Request.MaxBytes = 4096
				}
				c, err := openWithCallMemory(Config{ChainID: 1, Endpoints: []string{endpoint}}, policy)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(c.Close)
				if failure == "raw extra" {
					query := ethapi.FilterQuery{FilterByBlockRange: &ethapi.FilterQueryRange{AdditionalProperties: map[string]json.RawMessage{"extra": json.RawMessage(`"` + strings.Repeat("x", 5000) + `"`)}}}
					_, err = c.SubscribeFilterLogs(t.Context(), query, logs)
				} else if failure == "topics" {
					hashes := make([]ethapi.Hash, 256)
					for i := range hashes {
						hashes[i] = ethapi.Hash("0x" + strings.Repeat("1", 64))
					}
					topics := []ethapi.FilterTopic{{MultipleTopicMatch: &hashes}}
					topicPointer := &topics
					_, err = c.SubscribeFilterLogs(t.Context(), ethapi.FilterQuery{FilterByBlockRange: &ethapi.FilterQueryRange{Topics: &topicPointer}}, logs)
				} else if failure == "input" {
					if kind == "logs" {
						addresses := make([]ethapi.Address, 256)
						for i := range addresses {
							addresses[i] = ethapi.Address("0x" + strings.Repeat("1", 40))
						}
						_, err = c.SubscribeFilterLogs(t.Context(), ethapi.FilterQuery{FilterByBlockRange: &ethapi.FilterQueryRange{Address: &ethapi.FilterAddress{Addresses: &addresses}}}, logs)
					} else {
						hashes := make([]ethapi.Hash, 256)
						for i := range hashes {
							hashes[i] = ethapi.Hash("0x" + strings.Repeat("1", 64))
						}
						_, err = c.SubscribeTransactionReceipts(t.Context(), &ethapi.TransactionReceiptsQuery{TransactionHashes: &hashes}, receipts)
					}
				} else {
					var stream memoryContentStream
					stream, _, err = openMemoryContentStream(t, c, t.Context(), kind, logs, receipts)
					if stream != nil {
						t.Cleanup(func() { _ = stream.Close() })
					}
				}
				if !errors.Is(err, rpc.ErrMemoryBudget) && !errors.Is(err, sub.ErrMemoryBudget) {
					t.Fatalf("%s rejection: %v", failure, err)
				}
				if usage := c.runtime.CallMemoryUsage(); usage.Entries != 0 || usage.ReservedBytes != 0 || usage.Residents != 1 || peer.connections.Load() != 0 || peer.subscribes.Load() != 0 || peer.blocks.Load() != 0 || peer.receipts.Load() != 0 {
					t.Fatalf("failed setup leaked or sent: %+v", usage)
				}
			})
		}
	}
}
