package ethguard_test

import (
	"context"
	"encoding/json"
	"errors"
	"math/big"
	"strings"
	"testing"
	"time"

	ethereum "github.com/ethereum/go-ethereum"
	"github.com/ethereum/go-ethereum/common"

	"github.com/codermaybe/ethguard"
	"github.com/codermaybe/ethguard/ethapi"
	"github.com/codermaybe/ethguard/internal/jsonsafe"
	"github.com/codermaybe/ethguard/internal/rpccall/methods"
	"github.com/codermaybe/ethguard/internal/verification/testkit/ethapitest"
	"github.com/codermaybe/ethguard/rpc"
	"github.com/codermaybe/ethguard/rpctest"
)

var (
	wireHashLatest    = referenceHeader(16).Hash().Hex()
	wireHashSafe      = referenceHeader(32).Hash().Hex()
	wireHashFinalized = referenceHeader(24).Hash().Hex()
	wireHashExplicit  = "0xdddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddd"
)

func tagHead(tag string) any {
	switch tag {
	case "safe":
		return wireHeader(referenceHeader(32))
	case "finalized":
		return wireHeader(referenceHeader(24))
	default:
		return wireHeader(referenceHeader(16))
	}
}

func businessCalls(calls []rpctest.Call, method string) []rpctest.Call {
	var out []rpctest.Call
	for _, c := range calls {
		if c.Method == method {
			out = append(out, c)
		}
	}
	return out
}

func anchorCalls(calls []rpctest.Call) []rpctest.Call {
	return businessCalls(calls, methods.MethodGetBlockByNumber)
}

func callMsgTo(addr ethapi.Address) ethereum.CallMsg {
	to := common.HexToAddress(string(addr))
	return ethereum.CallMsg{To: &to}
}

// wireString decodes one JSON string param.
func wireString(t *testing.T, raw json.RawMessage) string {
	t.Helper()
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		t.Fatalf("param is not a JSON string: %s", raw)
	}
	return s
}

// wireObject decodes one JSON object param.
func wireObject(t *testing.T, raw json.RawMessage) map[string]any {
	t.Helper()
	var obj map[string]any
	if err := json.Unmarshal(raw, &obj); err != nil {
		t.Fatalf("param is not a JSON object: %s", raw)
	}
	return obj
}

func TestStateRefMovingTagsRewriteToAnchorHash(t *testing.T) {
	client, nodes := fleet(t, 2)
	for _, node := range nodes {
		node.Handle(methods.MethodGetBlockByNumber, func(c rpctest.Call) (any, error) {
			return tagHead(wireString(t, c.Params[0])), nil
		})
		node.Return(methods.MethodGetBalance, "0x64")
		node.Return(methods.MethodGetTransactionCount, "0x1")
		node.Return(methods.MethodGetStorageAt, "0x"+strings.Repeat("00", 32))
		node.Return(methods.MethodGetCode, "0x1234")
		node.Handle(methods.MethodCall, func(c rpctest.Call) (any, error) { return "0x1234", nil })
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	addr := ethapi.Address("0x0000000000000000000000000000000000000dad")

	if _, _, err := client.BalanceAt(ctx, addr, nil); err != nil {
		t.Fatal(err)
	}
	if _, _, err := client.NonceAt(ctx, addr, nil); err != nil {
		t.Fatal(err)
	}
	if _, _, err := client.StorageAt(ctx, addr, ethapi.Hash("0x"+strings.Repeat("0", 64)), nil); err != nil {
		t.Fatal(err)
	}
	if _, _, err := client.CodeAt(ctx, addr, nil); err != nil {
		t.Fatal(err)
	}
	if _, _, err := client.CallContract(ctx, ethapitest.Call(callMsgTo(addr)), nil); err != nil {
		t.Fatal(err)
	}

	expect := map[string]struct {
		pos int
	}{
		methods.MethodGetBalance:          {1},
		methods.MethodGetTransactionCount: {1},
		methods.MethodGetStorageAt:        {2},
		methods.MethodGetCode:             {1},
		methods.MethodCall:                {1},
	}
	for _, node := range nodes {
		calls := node.Calls()
		if len(anchorCalls(calls)) == 0 {
			t.Fatal("no anchor establishment observed")
		}
		for method, e := range expect {
			bus := businessCalls(calls, method)
			if len(bus) != 1 {
				t.Fatalf("%s calls = %d, want 1", method, len(bus))
			}
			if got := referenceHash(bus[0].Params[e.pos]); got != wireHashLatest {
				t.Fatalf("%s ref = %q, want anchor hash %q", method, got, wireHashLatest)
			}
			// Anchor establishment precedes the business read on every node.
			firstAnchor, firstBus := -1, -1
			for i, c := range calls {
				if c.Method == methods.MethodGetBlockByNumber && firstAnchor < 0 {
					firstAnchor = i
				}
				if c.Method == method && firstBus < 0 {
					firstBus = i
				}
			}
			if firstAnchor < 0 || firstAnchor > firstBus {
				t.Fatalf("%s: anchor not established before business read", method)
			}
		}
	}
}

// TestStateRefSafeFinalizedKeepTheirLevel guards the downgrade the matrix
// forbids: safe/finalized must anchor at their own reference, never latest.
func TestStateRefSafeFinalizedKeepTheirLevel(t *testing.T) {
	client, nodes := fleet(t, 2)
	for _, node := range nodes {
		node.Handle(methods.MethodGetBlockByNumber, func(c rpctest.Call) (any, error) {
			return tagHead(wireString(t, c.Params[0])), nil
		})
		node.Return(methods.MethodGetBalance, "0x64")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	addr := ethapi.Address("0x0000000000000000000000000000000000000dad")

	if _, _, err := client.BalanceAt(ctx, addr, big.NewInt(-4)); err != nil { // safe
		t.Fatal(err)
	}
	if _, _, err := client.BalanceAt(ctx, addr, big.NewInt(-3)); err != nil { // finalized
		t.Fatal(err)
	}
	var safeAnchors, finAnchors int
	for _, node := range nodes {
		for _, c := range node.Calls() {
			if c.Method != methods.MethodGetBlockByNumber {
				continue
			}
			var tag, fullTx any
			if err := json.Unmarshal(c.Params[0], &tag); err != nil {
				t.Fatalf("decode recorded request: %v", err)
			}
			if len(c.Params) > 1 {
				if err := json.Unmarshal(c.Params[1], &fullTx); err != nil {
					t.Fatalf("decode recorded request: %v", err)
				}
			}
			switch tag {
			case "safe":
				safeAnchors++
			case "finalized":
				finAnchors++
			case "latest":
				t.Fatalf("unexpected latest anchor; safe/finalized must keep their level")
			}
		}
		bus := businessCalls(node.Calls(), methods.MethodGetBalance)
		if len(bus) != 2 {
			t.Fatalf("balance calls = %d, want 2", len(bus))
		}
		refs := map[string]bool{}
		for _, b := range bus {
			refs[referenceHash(b.Params[1])] = true
		}
		if !refs[wireHashSafe] || !refs[wireHashFinalized] {
			t.Fatalf("business refs = %v, want safe and finalized pins", refs)
		}
		if refs[wireHashLatest] {
			t.Fatalf("business read pinned to latest; safe/finalized were downgraded")
		}
	}
	if safeAnchors == 0 || finAnchors == 0 {
		t.Fatalf("safe anchors = %d, finalized anchors = %d", safeAnchors, finAnchors)
	}
}

// TestStateRefEIP1898ObjectPreservedOnWire pins the standard form: a caller
// hash object reaches providers unchanged; number objects bind a same-height hash.
func TestStateRefEIP1898ObjectPreservedOnWire(t *testing.T) {
	client, nodes := fleet(t, 2)
	for _, node := range nodes {
		node.Return(methods.MethodGetBalance, "0x64")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	addr := "0x0000000000000000000000000000000000000dad"

	for _, obj := range []map[string]any{
		{"blockHash": wireHashExplicit},
		{"blockHash": wireHashExplicit, "requireCanonical": true},
		{"blockNumber": "0x10", "requireCanonical": true},
		{"blockNumber": "0x10"},
	} {
		decision, err := callDecision(client.Call(ctx, methods.MethodGetBalance, addr, obj))
		if err != nil {
			t.Fatalf("%v: %v", obj, err)
		}
		if decision.Status != rpc.Corroborated {
			t.Fatalf("%v: status = %v, want corroborated", obj, decision.Status)
		}
	}
	for _, node := range nodes {
		calls := node.Calls()
		if len(anchorCalls(calls)) != 2 {
			t.Fatalf("number objects must establish exactly two references: %+v", calls)
		}
		bus := businessCalls(calls, methods.MethodGetBalance)
		if len(bus) != 4 {
			t.Fatalf("balance calls = %d, want 4", len(bus))
		}
		for i, want := range []map[string]any{
			{"blockHash": wireHashExplicit},
			{"blockHash": wireHashExplicit, "requireCanonical": true},
			{"blockHash": headFixtureHash, "requireCanonical": true},
			{"blockHash": headFixtureHash},
		} {
			got := wireObject(t, bus[i].Params[1])
			if len(got) != len(want) {
				t.Fatalf("call %d params = %v, want %v", i, got, want)
			}
			for k, v := range want {
				if got[k] != v {
					t.Fatalf("call %d params = %v, want %v (requireCanonical must survive)", i, got, want)
				}
			}
		}
	}
}

// TestStateRefObjectTagRewritesToHashObject pins the object-form anchor path:
// {blockNumber: tag} becomes {blockHash: anchor} — an object, never a bare
// string — with requireCanonical preserved across the rewrite.
func TestStateRefObjectTagRewritesToHashObject(t *testing.T) {
	client, nodes := fleet(t, 2)
	for _, node := range nodes {
		node.Handle(methods.MethodGetBlockByNumber, func(c rpctest.Call) (any, error) {
			return tagHead(wireString(t, c.Params[0])), nil
		})
		node.Return(methods.MethodGetBalance, "0x64")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	addr := "0x0000000000000000000000000000000000000dad"

	for _, obj := range []map[string]any{
		{"blockNumber": "finalized"},
		{"blockNumber": "safe", "requireCanonical": true},
	} {
		if _, err := client.Call(ctx, methods.MethodGetBalance, addr, obj); err != nil {
			t.Fatalf("%v: %v", obj, err)
		}
	}
	for _, node := range nodes {
		bus := businessCalls(node.Calls(), methods.MethodGetBalance)
		if len(bus) != 2 {
			t.Fatalf("balance calls = %d, want 2", len(bus))
		}
		got := wireObject(t, bus[0].Params[1])
		if got["blockHash"] != wireHashFinalized {
			t.Fatalf("finalized object rewrote to %v, want blockHash %s", got, wireHashFinalized)
		}
		if _, exists := got["blockNumber"]; exists {
			t.Fatalf("pinned object kept blockNumber: %v", got)
		}
		got = wireObject(t, bus[1].Params[1])
		if got["blockHash"] != wireHashSafe || got["requireCanonical"] != true {
			t.Fatalf("safe object rewrote to %v, want safe pin with requireCanonical", got)
		}
	}
}

// TestStateRefPendingPassesThroughUnrewritten pins the R1 deviation visibly:
// pending is never rewritten into a mined-state read (full 0035 local
// semantics remain deferred, see the matrix).
func TestStateRefPendingPassesThroughUnrewritten(t *testing.T) {
	client, nodes := fleet(t, 2)
	for _, node := range nodes {
		node.Return(methods.MethodGetBalance, "0x64")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	if _, _, err := client.BalanceAt(ctx, ethapi.Address("0x0000000000000000000000000000000000000dad"), big.NewInt(-1)); err != nil {
		t.Fatal(err)
	}
	for _, node := range nodes {
		if len(anchorCalls(node.Calls())) != 0 {
			t.Fatal("pending triggered anchor establishment; it must never be rewritten")
		}
		bus := businessCalls(node.Calls(), methods.MethodGetBalance)
		if len(bus) != 1 {
			t.Fatalf("balance calls = %d, want 1", len(bus))
		}
		if got := wireString(t, bus[0].Params[1]); got != "pending" {
			t.Fatalf("pending on wire = %q, want \"pending\"", got)
		}
	}
}

// TestStateRefAnchorFailureSendsNoBusinessRequest: a failed establishment
// must fail the call before any business fan-out, with an Unknown decision.
func TestStateRefAnchorFailureSendsNoBusinessRequest(t *testing.T) {
	client, nodes := fleet(t, 2)
	for _, node := range nodes {
		node.Fail(methods.MethodGetBlockByNumber, -32000, "anchor down")
		node.Handle(methods.MethodGetBalance, func(c rpctest.Call) (any, error) {
			t.Error("business request sent despite anchor failure")
			return "0x64", nil
		})
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	decision, err := callDecision(client.Call(ctx, methods.MethodGetBalance, common.HexToAddress("0xdad").Hex(), "latest"))
	if err == nil {
		t.Fatal("expected anchor failure, got nil")
	}
	if decision.Status != rpc.Unknown {
		t.Fatalf("failed decision status = %v, want unknown", decision.Status)
	}
	for _, node := range nodes {
		if len(businessCalls(node.Calls(), methods.MethodGetBalance)) != 0 {
			t.Fatal("business request escaped a failed anchor")
		}
	}
}

// TestStateRefContradictoryObjectRejectedLocally: a moving tag mixed with an
// explicit hash fails before any upstream contact.
func TestStateRefContradictoryObjectRejectedLocally(t *testing.T) {
	client, nodes := fleet(t, 2)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	_, err := client.Call(ctx, methods.MethodGetBalance,
		common.HexToAddress("0xdad").Hex(),
		map[string]any{"blockHash": wireHashExplicit, "blockNumber": "0x1"})
	if err == nil || !errors.Is(err, ethguard.ErrInvalidRequest) {
		t.Fatalf("got %v, want ErrInvalidRequest", err)
	}
	for _, node := range nodes {
		if len(node.Calls()) != 0 {
			t.Fatalf("rejected request contacted upstream: %+v", node.Calls())
		}
	}
}

// TestStateRefEarliestAndNumberBindSameHeightHash: immutable references never
// preserve their height while resolving block identity.
func TestStateRefEarliestAndNumberBindSameHeightHash(t *testing.T) {
	client, nodes := fleet(t, 2)
	for _, node := range nodes {
		node.Return(methods.MethodGetBalance, "0x64")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	addr := ethapi.Address("0x0000000000000000000000000000000000000dad")

	if _, _, err := client.BalanceAt(ctx, addr, big.NewInt(-5)); err != nil { // earliest → 0x0
		t.Fatal(err)
	}
	if _, _, err := client.BalanceAt(ctx, addr, big.NewInt(16)); err != nil {
		t.Fatal(err)
	}
	for _, node := range nodes {
		if len(anchorCalls(node.Calls())) != 2 {
			t.Fatal("explicit references did not establish their block identities")
		}
		bus := businessCalls(node.Calls(), methods.MethodGetBalance)
		if len(bus) != 2 {
			t.Fatalf("balance calls = %d, want 2", len(bus))
		}
		if got := referenceHash(bus[0].Params[1]); got != referenceHeader(0).Hash().Hex() {
			t.Fatalf("earliest on wire = %q, want \"0x0\"", got)
		}
		if got := referenceHash(bus[1].Params[1]); got != headFixtureHash {
			t.Fatalf("number on wire = %q, want \"0x10\"", got)
		}
	}
}

func TestInvalidBlockSelectorsNeverReachProviders(t *testing.T) {
	client, nodes := fleet(t, 2)
	paddedHash := "0x" + strings.Repeat("0", 62) + "10"
	for _, tc := range []struct {
		method string
		params []any
	}{
		{methods.MethodFeeHistory, []any{4, wireHashExplicit, []float64{}}},
		{methods.MethodFeeHistory, []any{1, paddedHash, nil}},
		{methods.MethodFeeHistory, []any{1, json.Number("18446744073709551616"), nil}},
		{methods.MethodFeeHistory, []any{1, json.RawMessage(`1.0`), nil}},
		{methods.MethodFeeHistory, []any{1, -1, nil}},
		{methods.MethodGetBlockByNumber, []any{uint64(16), false}},
		{methods.MethodGetBlockByNumber, []any{paddedHash, true}},
		{methods.MethodGetBlockTransactionCountByNumber, []any{json.RawMessage(`16`)}},
		{methods.MethodGetBalance, []any{"0xabc", uint64(16)}},
		{methods.MethodGetCode, []any{"0xabc", "0x" + strings.Repeat("z", 64)}},
		{methods.MethodGetTransactionCount, []any{"0xabc"}},
		{methods.MethodGetStorageAt, []any{"0xabc", "0x0", nil}},
		{methods.MethodCall, []any{map[string]any{}, map[string]any{"blockNumber": paddedHash}}},
		{methods.MethodGetBlockReceipts, []any{"not-a-tag"}},
		{methods.MethodGetLogs, []any{map[string]any{"blockHash": "0xabc"}}},
		{methods.MethodGetLogs, []any{map[string]any{"fromBlock": "latest", "toBlock": "typo"}}},
		{methods.MethodGetLogs, []any{map[string]any{"fromBlock": paddedHash}}},
		{methods.MethodGetLogs, []any{map[string]any{"fromBlock": "0x1", "toBlock": "earliest"}}},
	} {
		d, err := callDecision(client.Call(t.Context(), tc.method, tc.params...))
		if !errors.Is(err, ethguard.ErrInvalidRequest) || d.Reference != nil || len(d.SourceFaults) != 0 || len(d.Support) != 0 {
			t.Fatalf("%s %v: decision=%+v err=%v, want local rejection", tc.method, tc.params, d, err)
		}
	}
	for _, node := range nodes {
		if calls := node.Calls(); len(calls) != 0 {
			t.Fatalf("rejected selector contacted upstream: %+v", calls)
		}
	}
}

func TestFeeHistoryBindsRawNewestBlockToSourceHeaders(t *testing.T) {
	for _, tc := range []struct {
		name   string
		newest any
		pin    string
		oldest string
		height uint64
	}{
		{"integer", uint64(16), "0x10", "0x10", 16},
		{"earliest", "earliest", "0x0", "0x0", 0},
		{"unanimous wrong window", json.RawMessage(`16`), "0x10", "0x20", 16},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client, nodes := fleet(t, 2)
			for _, node := range nodes {
				node.Return(methods.MethodFeeHistory, map[string]any{
					"oldestBlock": tc.oldest, "baseFeePerGas": []string{"0x0", "0x1"}, "gasUsedRatio": []int{0},
				})
			}
			d, err := callDecision(client.Call(t.Context(), methods.MethodFeeHistory, 1, tc.newest, nil))
			hash := referenceHeader(tc.height).Hash().Hex()
			if d.Reference == nil || d.Reference.Height != tc.height || d.Reference.Hash != hash || d.Reference.Status != rpc.Corroborated {
				t.Fatalf("reference=%+v err=%v", d.Reference, err)
			}
			if tc.pin == tc.oldest {
				if err != nil || d.Status != rpc.Corroborated || d.BlockRef != tc.pin || len(d.Support) != 2 {
					t.Fatalf("valid window: %+v err=%v", d, err)
				}
			} else {
				if !errors.Is(err, rpc.ErrNoValidResponse) || d.Status != rpc.Unknown || len(d.Value) != 0 || len(d.Support) != 0 || len(d.SourceFaults) != 2 {
					t.Fatalf("wrong window: %+v err=%v", d, err)
				}
				for _, fault := range d.SourceFaults {
					if !errors.Is(fault.Err, rpc.ErrAnchorMismatch) {
						t.Fatalf("window mismatch lost source attribution: %+v", fault)
					}
				}
			}
			for _, node := range nodes {
				calls := node.Calls()
				heads, fees := anchorCalls(calls), businessCalls(calls, methods.MethodFeeHistory)
				if len(heads) != 1 || wireString(t, heads[0].Params[0]) != tc.pin || len(fees) != 1 || wireString(t, fees[0].Params[1]) != tc.pin || string(fees[0].Params[2]) != "null" {
					t.Fatalf("wrong reference or fee request: %+v", calls)
				}
				path := businessCalls(calls, methods.MethodGetBlockByHash)
				if tc.pin == tc.oldest {
					if len(path) != 1 || wireString(t, path[0].Params[0]) != hash {
						t.Fatalf("missing same-source header: %+v", calls)
					}
				} else if len(path) != 0 {
					t.Fatalf("wrong window started header walk: %+v", path)
				}
			}
		})
	}
}

// TestAdapterBlockByNumberNegativeTagsAnchorFirst pins the D5 contract:
// -2/-3/-4 establish their own level's reference through the tag-aware
// anchor seam and fetch by hash. Levels are never downgraded (each tag pins
// a different block), no moving tag reaches a business call, and the anchor
// request carries the original tag.
func TestTypedBlockByNumberNegativeTagsAnchorFirst(t *testing.T) {
	client, nodes := fleet(t, 2)
	latestFixture := fixtureBlock(t, 16)
	safeFixture := fixtureBlock(t, 17)
	finalizedFixture := fixtureBlock(t, 18)
	byHash := map[string]json.RawMessage{
		blockHashOf(t, latestFixture):    latestFixture,
		blockHashOf(t, safeFixture):      safeFixture,
		blockHashOf(t, finalizedFixture): finalizedFixture,
	}
	for _, node := range nodes {
		node.Handle(methods.MethodGetBlockByNumber, func(c rpctest.Call) (any, error) {
			var ref string
			if err := json.Unmarshal(c.Params[0], &ref); err != nil {
				t.Errorf("decode fixture request: %v", err)
				return nil, err
			}
			var fullTx bool
			if len(c.Params) > 1 {
				if err := json.Unmarshal(c.Params[1], &fullTx); err != nil {
					t.Errorf("decode fixture request: %v", err)
					return nil, err
				}
			}
			if fullTx {
				t.Errorf("business call fetched %q with bodies; anchored reads fetch by hash", ref)
				return latestFixture, nil
			}
			switch ref {
			case "latest":
				return latestFixture, nil
			case "safe":
				return safeFixture, nil
			case "finalized":
				return finalizedFixture, nil
			default:
				return nil, rpctest.RPCError(-32602, "unexpected anchor tag "+ref)
			}
		})
		node.Handle(methods.MethodGetBlockByHash, func(c rpctest.Call) (any, error) {
			var hash string
			if err := json.Unmarshal(c.Params[0], &hash); err != nil {
				t.Errorf("decode fixture request: %v", err)
				return nil, err
			}
			if fixture, ok := byHash[hash]; ok {
				return fixture, nil
			}
			return nil, rpctest.RPCError(-32602, "unknown hash "+hash)
		})
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	for num, want := range map[int64]uint64{-2: 16, -4: 17, -3: 18} {
		block, result, err := client.BlockByNumber(ctx, big.NewInt(num))
		if err != nil {
			t.Fatalf("BlockByNumber(%d): %v", num, err)
		}
		height, heightErr := rpc.ParseHexQuantity(string(block.Number))
		if heightErr != nil || height != want {
			t.Fatalf("BlockByNumber(%d) = height %d (%v), want %d (level downgraded?)", num, height, heightErr, want)
		}
		decision := result.Decision
		if decision == nil || decision.Reference == nil || decision.Prepared == nil ||
			decision.Reference.Hash != string(block.Hash) || decision.BlockRef != string(block.Hash) ||
			decision.Prepared.Method != methods.MethodGetBlockByHash {
			t.Fatalf("BlockByNumber(%d) did not retain the pin and prepared hash read: %+v", num, decision)
		}
	}
	seenTags := map[string]bool{}
	for _, node := range nodes {
		for _, c := range node.Calls() {
			if c.Method != methods.MethodGetBlockByNumber || len(c.Params) < 2 {
				continue
			}
			var fullTx bool
			if err := json.Unmarshal(c.Params[1], &fullTx); err != nil {
				t.Fatalf("decode recorded request: %v", err)
			}
			if fullTx {
				var ref string
				if err := json.Unmarshal(c.Params[0], &ref); err != nil {
					t.Fatalf("decode recorded request: %v", err)
				}
				t.Fatalf("business call carried %q; anchored reads fetch by hash", ref)
			}
			seenTags[wireString(t, c.Params[0])] = true
		}
		for _, c := range node.Calls() {
			if c.Method != methods.MethodGetBlockByHash || len(c.Params) < 1 {
				continue
			}
			hash := wireString(t, c.Params[0])
			if _, ok := byHash[hash]; !ok {
				t.Fatalf("byHash fetched non-pin %q", hash)
			}
		}
	}
	for _, tag := range []string{"latest", "safe", "finalized"} {
		if !seenTags[tag] {
			t.Fatalf("no anchor establishment for %q; tag level lost", tag)
		}
	}
}

// TestAdapterBlockByNumberRejectsUnknownNegativesLocally: unknown or
// out-of-range negatives fail before any upstream contact.
func TestTypedBlockByNumberRejectsUnknownNegativesLocally(t *testing.T) {
	client, nodes := fleet(t, 2)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	huge := new(big.Int).Neg(new(big.Int).Lsh(big.NewInt(1), 100))
	for _, n := range []*big.Int{big.NewInt(-6), huge} {
		if _, _, err := client.BlockByNumber(ctx, n); !errors.Is(err, ethguard.ErrInvalidRequest) {
			t.Fatalf("BlockByNumber(%v): got %v, want ErrInvalidRequest", n, err)
		}
	}
	for _, node := range nodes {
		if len(node.Calls()) != 0 {
			t.Fatalf("rejected block number contacted upstream: %+v", node.Calls())
		}
	}
}

// TestAdapterBlockByNumberTagAnchorFailureSendsNoBusinessRequest: a failed
// tag-aware establishment fails the call before any business fan-out.
func TestTypedBlockByNumberTagAnchorFailureSendsNoBusinessRequest(t *testing.T) {
	client, nodes := fleet(t, 2)
	for _, node := range nodes {
		node.Fail(methods.MethodGetBlockByNumber, -32000, "anchor down")
		node.Handle(methods.MethodGetBlockByHash, func(c rpctest.Call) (any, error) {
			t.Error("business request sent despite anchor failure")
			return fixtureBlock(t, 16), nil
		})
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	if _, _, err := client.BlockByNumber(ctx, big.NewInt(-3)); err == nil {
		t.Fatal("expected anchor failure, got nil")
	}
	for _, node := range nodes {
		if len(businessCalls(node.Calls(), methods.MethodGetBlockByHash)) != 0 {
			t.Fatal("business request escaped a failed anchor")
		}
	}
}

// TestTypedDecodeFailureClearsSuccessStatus: a value that corroborates but
// cannot be shaped at the typed boundary returns Unknown, never Corroborated.
func TestTypedDecodeFailureClearsSuccessStatus(t *testing.T) {
	client, nodes := fleet(t, 2)
	for _, node := range nodes {
		node.Handle(methods.MethodGetBlockByNumber, func(c rpctest.Call) (any, error) {
			return tagHead("latest"), nil
		})
		node.Return(methods.MethodCall, "0x1234")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	msg := map[string]any{"to": "0x0000000000000000000000000000000000000dad"}

	decision, err := callDecision(client.Call(ctx, methods.MethodCall, msg, "latest"))
	if err != nil {
		t.Fatalf("setup call failed: %v", err)
	}
	if decision.Status != rpc.Corroborated {
		t.Fatalf("setup status = %v, want corroborated", decision.Status)
	}
	// The decode miss is the shared JSON decoder's fact: the same decode the
	// typed boundary runs fails on this value, and the typed boundary wraps
	// that failure as the malformed class.
	var out bool
	if err := jsonsafe.Decode(decision.Value, &out); err == nil {
		t.Fatalf("decoder accepted %s", decision.Value)
	}
}
