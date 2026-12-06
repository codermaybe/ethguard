package ethguard_test

import (
	"context"
	"encoding/json"
	"errors"
	"math/big"
	"strconv"
	"testing"
	"time"

	"github.com/codermaybe/ethguard"
	"github.com/codermaybe/ethguard/internal/rpccall/methods"
	"github.com/codermaybe/ethguard/rpc"
	"github.com/codermaybe/ethguard/rpctest"
	"github.com/ethereum/go-ethereum/core/types"
)

// Reference fixtures are complete, self-consistent headers. Ancestor responses
// supply objects only; each source's tag response remains its sole support tip.
func commonHeads(t *testing.T, nodes []*rpctest.Node, heights []uint64) map[uint64]*types.Header {
	t.Helper()
	first, last := heights[0], heights[0]
	for _, height := range heights {
		if height < first {
			first = height
		}
		if height > last {
			last = height
		}
	}
	chain := make(map[uint64]*types.Header)
	byHash := make(map[string]*types.Header)
	for height := first; height <= last; height++ {
		head := &types.Header{Number: new(big.Int).SetUint64(height), Difficulty: new(big.Int), UncleHash: types.EmptyUncleHash, TxHash: types.EmptyTxsHash, ReceiptHash: types.EmptyReceiptsHash, GasLimit: 30_000_000, Time: height * 12}
		if parent := chain[height-1]; parent != nil {
			head.ParentHash = parent.Hash()
		}
		chain[height] = head
		byHash[head.Hash().Hex()] = head
	}
	for i, node := range nodes {
		node.Handle(methods.MethodGetBlockByNumber, func(call rpctest.Call) (any, error) {
			var tag string
			if len(call.Params) == 0 || json.Unmarshal(call.Params[0], &tag) != nil {
				return nil, rpctest.RPCError(-32602, "invalid block reference")
			}
			if tag == "latest" || tag == "safe" || tag == "finalized" {
				return wireHeader(chain[heights[i]]), nil
			}
			if len(tag) < 3 || tag[:2] != "0x" {
				return nil, rpctest.RPCError(-32602, "invalid quantity")
			}
			height, err := strconv.ParseUint(tag[2:], 16, 64)
			if err != nil {
				return nil, err
			}
			return wireHeader(chain[height]), nil
		})
		node.Handle(methods.MethodGetBlockByHash, func(call rpctest.Call) (any, error) {
			var hash string
			if len(call.Params) == 0 || json.Unmarshal(call.Params[0], &hash) != nil {
				return nil, rpctest.RPCError(-32602, "invalid block hash")
			}
			return wireHeader(byHash[hash]), nil
		})
		node.Return(methods.MethodGetBalance, "0x1")
	}
	return chain
}

func TestCommonReferenceKeepsEvidenceScoped(t *testing.T) {
	events := make(decisionEvents, 32)
	client, nodes := fleet(t, 1, 1, 3, ethguard.Config{Recorder: events})
	chain := commonHeads(t, nodes, []uint64{84, 100, 100})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	decision, err := callDecision(client.Call(ctx, methods.MethodGetBalance, t09Address, "latest"))
	if err != nil {
		t.Fatal(err)
	}
	ref := decision.Reference
	if ref == nil || ref.Height != 100 || ref.Hash != chain[100].Hash().Hex() || ref.Status != rpc.Corroborated || len(ref.Support) < 2 || len(ref.Participants) != 3 {
		t.Fatalf("unexpected reference: %+v", ref)
	}
	if decision.Status != rpc.Corroborated {
		t.Fatalf("unexpected answer: %+v", decision)
	}
	for _, node := range nodes {
		for _, call := range node.Calls() {
			if call.Method == methods.MethodGetBalance {
				var pin struct {
					BlockHash string `json:"blockHash"`
				}
				if json.Unmarshal(call.Params[1], &pin) != nil || pin.BlockHash != ref.Hash {
					t.Fatalf("business read escaped hash reference: %s", call.Params[1])
				}
			}
		}
	}
	anchors := 0
	for len(events) > 0 {
		event := <-events
		if event.Method == "anchor" {
			anchors++
			if event.Status != "corroborated" {
				t.Fatalf("anchor event: %+v", event)
			}
		}
	}
	if anchors != 1 {
		t.Fatalf("anchor events=%d", anchors)
	}
	observed := ref.ObservedAt
	ref.Support[0].Name = "caller mutation"
	again, err := callDecision(client.Call(ctx, methods.MethodGetBalance, t09Address, "latest"))
	if err != nil {
		t.Fatal(err)
	}
	if again.Reference.Support[0].Name == "caller mutation" || again.Reference.ObservedAt.Equal(observed) {
		t.Fatal("reference evidence was shared across calls")
	}
}

func TestCommonReferenceCannotShrinkQuorum(t *testing.T) {
	client, nodes := fleet(t, 1, 1, 5)
	commonHeads(t, nodes, []uint64{100, 100, 100, 100, 100})
	for _, node := range nodes[2:] {
		node.Fail(methods.MethodGetBlockByNumber, -32603, "unavailable")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	decision, err := callDecision(client.Call(ctx, methods.MethodGetBalance, t09Address, "latest"))
	if err == nil || decision.Reference == nil || len(decision.Reference.Participants) != 5 || decision.Reference.Status == rpc.Corroborated {
		t.Fatalf("two of five succeeded or lost fixed basis: %+v %v", decision, err)
	}
	for _, node := range nodes {
		for _, call := range node.Calls() {
			if call.Method == methods.MethodGetBalance {
				t.Fatal("business read issued without a majority reference")
			}
		}
	}
}

func TestCommonReferenceSelectsHighestSupportedPath(t *testing.T) {
	for _, tc := range []struct {
		name    string
		heights []uint64
		want    uint64
	}{
		{"staggered", []uint64{103, 102, 101}, 102},
		{"single high reporter", []uint64{120, 100, 100}, 100},
		{"undercovered higher tip", []uint64{10000, 10000, 9999, 9999, 9999}, 9999},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client, nodes := fleet(t, 1, 1, len(tc.heights))
			commonHeads(t, nodes, tc.heights)
			// In the staggered case A and B establish the newest common target;
			// a slow minority must not be required for progress.
			if tc.name == "staggered" {
				nodes[2].Hang(methods.MethodGetBlockByNumber, time.Second)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			decision, err := callDecision(client.Call(ctx, methods.MethodGetBalance, t09Address, "latest"))
			if err != nil || decision.Reference == nil || decision.Reference.Height != tc.want {
				t.Fatalf("reference=%+v err=%v, want height=%d", decision.Reference, err, tc.want)
			}
		})
	}
}

func TestCommonReferenceRejectsWrongAncestorObject(t *testing.T) {
	client, nodes := fleet(t, 1, 1, 2)
	chain := commonHeads(t, nodes, []uint64{100, 102})
	for _, node := range nodes {
		node.Return(methods.MethodGetBlockByHash, wireHeader(chain[102]))
	}
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	decision, err := callDecision(client.Call(ctx, methods.MethodGetBalance, t09Address, "latest"))
	if err == nil {
		t.Fatalf("wrong ancestor was accepted: %+v", decision)
	}
	for _, node := range nodes {
		for _, call := range node.Calls() {
			if call.Method == methods.MethodGetBalance {
				t.Fatal("business read issued without verified ancestry")
			}
		}
	}
}

func TestBuiltInAnchorsHonorCallerDeadline(t *testing.T) {
	for _, tag := range []string{"latest", "finalized"} {
		t.Run(tag, func(t *testing.T) {
			client, nodes := fleet(t, 1, 1, 2)
			for _, node := range nodes {
				node.Hang(methods.MethodGetBlockByNumber, 2*time.Second)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
			defer cancel()
			start := time.Now()
			_, err := client.Call(ctx, methods.MethodGetBalance, t09Address, tag)
			if !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("expected caller deadline, got %v", err)
			}
			if time.Since(start) > time.Second {
				t.Fatal("anchor ignored caller deadline")
			}
		})
	}
}

func TestFailedAnchorRetainsParticipants(t *testing.T) {
	client, nodes := fleet(t, 1, 1, 2)
	for _, node := range nodes {
		node.Hang(methods.MethodGetBlockByNumber, time.Second)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	decision, err := callDecision(client.Call(ctx, methods.MethodGetBalance, t09Address, "latest"))
	if err == nil || decision.Reference == nil || len(decision.Reference.Participants) != 2 {
		t.Fatalf("failed anchor lost membership: %+v %v", decision.Reference, err)
	}
}

// Once a request has a majority reference, a newer head arriving during the
// business phase cannot redirect part of that invocation to another state.
func TestCommonReferenceStaysFixedWhileHeadsAdvance(t *testing.T) {
	client, nodes := fleet(t, 1, 1, 3)
	chain := commonHeads(t, nodes, []uint64{100, 101, 101})
	// Make every initial observation 100, while retaining the 101 object.
	for _, node := range nodes {
		node.Return(methods.MethodGetBlockByNumber, wireHeader(chain[100]))
	}
	for _, node := range nodes {
		node.Handle(methods.MethodGetBalance, func(call rpctest.Call) (any, error) {
			for _, peer := range nodes {
				peer.Return(methods.MethodGetBlockByNumber, wireHeader(chain[101]))
			}
			if objectBlockHash(call) != chain[100].Hash().Hex() {
				return nil, rpctest.RPCError(-32602, "reference changed during invocation")
			}
			return "0x64", nil
		})
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	decision, err := callDecision(client.Call(ctx, methods.MethodGetBalance, t09Address, "latest"))
	if err != nil || decision.Reference == nil || decision.Reference.Height != 100 || decision.Status != rpc.Corroborated {
		t.Fatalf("reference=%+v err=%v", decision.Reference, err)
	}
}

// Equal numeric heights still need hash identity. A request for an explicit
// height may not slide backwards to an easier common ancestor.
func TestExplicitHeightCannotVoteAcrossForksOrRetreat(t *testing.T) {
	client, nodes := fleet(t, 1, 1, 3)
	for i, node := range nodes {
		node.Return(methods.MethodGetBlockByNumber, wireHeader(referenceHeader(100, byte(i))))
		node.Return(methods.MethodGetBlockByHash, wireHeader(referenceHeader(99, 0)))
		node.Return(methods.MethodGetBalance, "0x1")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	decision, err := callDecision(client.Call(ctx, methods.MethodGetBalance, t09Address, "0x64"))
	if err == nil || decision.Status == rpc.Corroborated {
		t.Fatalf("different hashes corroborated: %+v", decision)
	}
	for _, node := range nodes {
		for _, call := range node.Calls() {
			if call.Method == methods.MethodGetBalance {
				t.Fatal("unresolved explicit height reached business phase")
			}
		}
	}
}
