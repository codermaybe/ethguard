package ethguard_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math/big"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/crypto"
	promclient "github.com/prometheus/client_golang/prometheus"

	"github.com/codermaybe/ethguard"
	"github.com/codermaybe/ethguard/config"
	"github.com/codermaybe/ethguard/ethapi"
	"github.com/codermaybe/ethguard/internal/jsonsafe"
	"github.com/codermaybe/ethguard/internal/rpccall/methods"
	"github.com/codermaybe/ethguard/observe"
	dprom "github.com/codermaybe/ethguard/observe/prometheus"
	"github.com/codermaybe/ethguard/rpc"
	"github.com/codermaybe/ethguard/rpctest"
)

// chainIDOf decodes the corroborated chain identity out of a chainId
// decision's canonical value.
func chainIDOf(t *testing.T, client *ethguard.Client, decision rpc.Decision) *big.Int {
	t.Helper()
	canonical, err := client.Normalize(methods.MethodChainID, decision.Value)
	if err != nil {
		t.Fatalf("normalize chain id: %v", err)
	}
	value, ok := new(big.Int).SetString(canonical, 10)
	if !ok {
		t.Fatalf("chain id canonical form %q is not a quantity", canonical)
	}
	return value
}

// typedReceiptProbe runs the typed receipt read and the generic decision view
// of the same request. The clean-value typed boundary owns classification
// (NotFound, malformed, sentinel); the Call decision shows what the
// aggregation layer concluded for the identical wire request.
func typedReceiptProbe(ctx context.Context, client *ethguard.Client, hash ethapi.Hash) (*ethapi.Receipt, rpc.Decision, error) {
	receipt, _, err := client.TransactionReceipt(ctx, hash)
	decision, callErr := callDecision(client.Call(ctx, methods.MethodGetTransactionReceipt, string(hash)))
	if callErr != nil {
		err = errors.Join(err, callErr)
	}
	return receipt, decision, err
}

// fleet spins up count fake nodes answering eth_chainId with nodeChainID by
// default, wires them into one client through the public configuration path,
// and configures the pool to enforce poolChainID (zero disables the check).
// Optional runtime settings configure observation without changing the fixture membership.
func fleet(t *testing.T, nodeChainID, poolChainID uint64, count int, settings ...ethguard.Config) (*ethguard.Client, []*rpctest.Node) {
	t.Helper()
	nodes := make([]*rpctest.Node, 0, count)
	cfg := ethguard.Config{ChainID: poolChainID}
	for i := range count {
		node := rpctest.NewNode(nodeChainID)
		node.Handle(methods.MethodGetBlockByNumber, defaultReference)
		node.Handle(methods.MethodGetBlockByHash, defaultReferenceHash)
		t.Cleanup(node.Close)
		nodes = append(nodes, node)
		cfg.Upstreams = append(cfg.Upstreams, config.Upstream{
			ID:       fmt.Sprintf("node-%c", 'a'+i),
			Endpoint: node.URL(),
		})
	}
	for _, setting := range settings {
		if setting.Logger != nil {
			cfg.Logger = setting.Logger
		}
		if setting.Recorder != nil {
			cfg.Recorder = setting.Recorder
		}
	}
	client, err := ethguard.Open(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(client.Close)
	return client, nodes
}

// balancePinnedAt scripts every node to answer balances that agree only at
// the given hash and diverge for any other reference (including moving tags).
func balancePinnedAt(nodes []*rpctest.Node, hash string) {
	for i, node := range nodes {
		node.Handle("eth_getBalance", func(c rpctest.Call) (any, error) {
			if objectBlockHash(c) == hash {
				return "0x64", nil // agreed balance at the anchored block
			}
			return fmt.Sprintf("0x%x", 100+i), nil // divergent answers elsewhere
		})
	}
}

// referenceHeader constructs a complete header with a deterministic commitment.
func referenceHeader(number uint64, branch byte) *types.Header {
	return &types.Header{Number: new(big.Int).SetUint64(number), Difficulty: new(big.Int), UncleHash: types.EmptyUncleHash, TxHash: types.EmptyTxsHash, ReceiptHash: types.EmptyReceiptsHash, GasLimit: 30_000_000, Time: number * 12, Extra: []byte{branch}}
}

func defaultReference(call rpctest.Call) (any, error) {
	var tag string
	if len(call.Params) == 0 || json.Unmarshal(call.Params[0], &tag) != nil {
		return nil, rpctest.RPCError(-32602, "missing block reference")
	}
	n := uint64(16)
	if tag == "earliest" {
		n = 0
	} else if strings.HasPrefix(tag, "0x") {
		var err error
		n, err = strconv.ParseUint(tag[2:], 16, 64)
		if err != nil {
			return nil, err
		}
	}
	return referenceHeader(n, 0), nil
}

var agreedHeadHash = referenceHeader(16, 0).Hash().Hex()

func agreeOnHead(nodes []*rpctest.Node) {
	head := referenceHeader(16, 0)
	for _, node := range nodes {
		node.Return(methods.MethodGetBlockByNumber, head)
	}
	balancePinnedAt(nodes, head.Hash().Hex())
}

func scriptFinalizedHeads(t testing.TB, nodes []*rpctest.Node, latest, finalized func(int) *types.Header) {
	t.Helper()
	for i, node := range nodes {
		node.Handle(methods.MethodGetBlockByNumber, func(c rpctest.Call) (any, error) {
			var tag string
			if len(c.Params) == 0 || json.Unmarshal(c.Params[0], &tag) != nil {
				return nil, rpctest.RPCError(-32602, "invalid tag")
			}
			if tag == "finalized" {
				return finalized(i), nil
			}
			return latest(i), nil
		})
	}
}

func TestClientCorroboratesChainIDAcrossSources(t *testing.T) {
	client, _ := fleet(t, 1, 1, 3)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	value, _, err := client.ChainID(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if value.Int64() != 1 {
		t.Fatalf("expected chain id 1, got %v", value)
	}
	decision, _ := callDecision(client.Call(ctx, methods.MethodChainID))
	if decision.Status != rpc.Corroborated || len(decision.Support) != t09ObservedCount(t, decision, 3) {
		t.Fatalf("expected corroborated decision with three supporters, got %+v", decision)
	}
}

func TestResultCaptureMaterialIsInvocationScopedAndDefensive(t *testing.T) {
	client, nodes := fleet(t, 1, 1, 3)
	// Median consumes a complete round. This checks a complete capture trail;
	// ChainID's separate early-stop test checks a deliberately shorter trail.
	for _, node := range nodes {
		node.Return(methods.MethodGasPrice, "0x2a")
	}
	caller, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	base, err := ethguard.WithSourceEvidence(caller, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	ctx, capture := ethguard.WithResult(base)
	value, direct, err := client.SuggestGasPrice(ctx)
	if err != nil || value == nil || value.Int64() != 42 || direct.Decision == nil || direct.Decision.Status != rpc.Selected {
		t.Fatalf("complete median round = %v / %+v / %v", value, direct, err)
	}
	result, published, err := capture.Result()
	if !published || err != nil {
		t.Fatalf("delivery = %v, %v", published, err)
	}
	if result.SourceEvidence == nil || len(result.SourceEvidence.Raw) != 3 || result.SourceEvidence.Truncated || result.SourceEvidence.Dropped != 0 {
		t.Fatalf("unexpected complete material snapshot: %+v", result.SourceEvidence)
	}
	seen := make(map[string]bool)
	for _, raw := range result.SourceEvidence.Raw {
		if raw.Stage != "response" || raw.Method != methods.MethodGasPrice || string(raw.Value) != `"0x2a"` || raw.Error != "" || raw.Truncated || seen[raw.Source.ID] {
			t.Fatalf("complete round lost or duplicated source material: %+v", raw)
		}
		seen[raw.Source.ID] = true
	}
	for _, source := range result.Decision.Sources {
		if !seen[source.Source.ID] {
			t.Fatalf("observed source absent from complete capture: %+v", source)
		}
	}
	result.SourceEvidence.Raw[0].Value[0] = 'X'
	direct.SourceEvidence.Raw[1].Value[0] = 'Y'
	second, _, _ := capture.Result()
	if len(second.SourceEvidence.Raw) != 3 || string(second.SourceEvidence.Raw[0].Value) != `"0x2a"` || string(second.SourceEvidence.Raw[1].Value) != `"0x2a"` {
		t.Fatalf("capture exposed mutable response storage: %+v", second.SourceEvidence)
	}
}

// assertTwoSourceMajority returns whether the minority answer was assessed.
func assertTwoSourceMajority(t *testing.T, decision rpc.Decision, minority *rpctest.Node) bool {
	t.Helper()
	if decision.Status != rpc.Corroborated || len(decision.Support) != 2 || len(decision.Faults) != 0 || t09ObservedCount(t, decision, 3) != 2+len(decision.Reject) {
		t.Fatalf("expected a two-source majority over three participants, got %+v", decision)
	}
	for _, source := range decision.Sources {
		if source.Source.URL != minority.URL() {
			continue
		}
		if cancelledAfterDecision(source) && len(decision.Reject) == 0 {
			return false
		}
		if len(decision.Reject) == 1 && decision.Reject[0] == source.Source && source.Relation == rpc.VerdictDissented {
			return true
		}
		break
	}
	t.Fatalf("unexpected minority evidence for %s: %+v", minority.URL(), decision)
	return false
}

func TestClientMajorityToleratesMinorityDissentOnChainID(t *testing.T) {
	// Chain validation is disabled (pool side zero) so a disagreeing provider
	// reaches the aggregation layer instead of being rejected up front. The
	// default fixed-membership majority (decisions 0028 and 0029) needs
	// Q = max(2, floor(3/2)+1) = 2. An assessed dissenter appears in Reject.
	client, nodes := fleet(t, 1, 0, 3)
	nodes[2].Return("eth_chainId", "0x2")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	value, _, err := client.ChainID(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if value.Int64() != 1 {
		t.Fatalf("expected chain id 1, got %v", value)
	}
	decision, err := callDecision(client.Call(ctx, methods.MethodChainID))
	if err != nil {
		t.Fatal(err)
	}
	assertTwoSourceMajority(t, decision, nodes[2])
	// Core dissent is already represented by candidates and source relations.
	// The default path does not retain a second field-by-field Core audit tree.
	if decision.Diagnostics != nil && (len(decision.Diagnostics.Residuals) != 0 || len(decision.Diagnostics.Conflicts) != 0) {
		t.Fatalf("unexpected default Core diagnostics: %+v", decision.Diagnostics)
	}
	if string(decision.Value) != `"0x1"` {
		t.Fatalf("expected majority value in evidence, got %s", decision.Value)
	}
}

func TestClientSurvivesHungSourceWithNeutralCancellation(t *testing.T) {
	client, nodes := fleet(t, 1, 0, 3)
	nodes[1].Hang("eth_chainId", 3*time.Second)
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()

	// One fan-out completes with the two healthy members. The hung source
	// keeps its fixed slot with neutral cancellation and no health penalty.
	decision, err := callDecision(client.Call(ctx, methods.MethodChainID))
	if err != nil {
		t.Fatal(err)
	}
	value := chainIDOf(t, client, decision)
	if value.Int64() != 1 {
		t.Fatalf("expected corroborated id 1 from two healthy sources, got %v", value)
	}
	if decision.Status != rpc.Corroborated || len(decision.Support) != 2 {
		t.Fatalf("expected corroborated id 1 from two healthy sources, got %v %+v", value, decision)
	}
	if len(decision.Faults) != 0 || len(decision.Participants) != 3 || !errors.Is(decision.Sources[1].Exchange.Cause, rpc.ErrDecisionComplete) {
		t.Fatalf("cancelled minority became fault or disappeared: %+v", decision)
	}
}

func TestClientQuarantinesPoisonedChainIdentity(t *testing.T) {
	// The healthy node alone cannot finish the read before identity validation.
	client, nodes := fleet(t, 1, 1, 2)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	for _, chainID := range []string{"0x5", "0x1"} {
		// Correcting the reply does not restore a quarantined source.
		nodes[1].Return(methods.MethodChainID, chainID)
		decision, err := callDecision(client.Call(ctx, methods.MethodChainID))
		if !errors.Is(err, rpc.ErrInsufficientSupport) || decision.Status != rpc.Unknown || len(decision.Support) != 1 || decision.Support[0].URL != nodes[0].URL() || len(decision.Participants) != 2 {
			t.Fatalf("poisoned provider changed the voting basis or vote: decision=%+v err=%v", decision, err)
		}
		if len(decision.SourceFaults) != 1 || decision.SourceFaults[0].Source.URL != nodes[1].URL() || !errors.Is(decision.SourceFaults[0].Err, ethguard.ErrChainIDMismatch) {
			t.Fatalf("expected a source-attributed chain mismatch, got %+v", decision.SourceFaults)
		}
	}
}

func TestClientAnchorsBalanceReadsAcrossDivergentHeads(t *testing.T) {
	client, nodes := fleet(t, 1, 1, 3)
	// All providers agree on one head for anchoring purposes, but report
	// different balances for a moving tag — noise without the anchor.
	agreeOnHead(nodes)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	decision, err := callDecision(client.Call(ctx, methods.MethodGetBalance, "0xaddr", "latest"))
	if err != nil {
		t.Fatal(err)
	}
	if decision.Status != rpc.Corroborated || len(decision.Support) != t09ObservedCount(t, decision, 3) {
		t.Fatalf("expected anchored read to corroborate across three sources, got %+v", decision)
	}

	// Every balance call that reached a node must carry the pinned hash.
	for i, node := range nodes {
		var sawAnchor bool
		for _, call := range node.Calls() {
			if call.Method != methods.MethodGetBalance {
				continue
			}
			if tag := objectBlockHash(call); tag != agreedHeadHash {
				t.Fatalf("node %d balance reference = %q, want %q (params %s)", i, tag, agreedHeadHash, call.Params)
			}
			sawAnchor = true
		}
		if !sawAnchor && !sourceCancelledAfterDecision(decision.Sources, node.URL()) {
			t.Fatalf("node %d has neither an anchored call nor decision-complete cancellation", i)
		}
	}
}

func TestClientFailsWhenHeadsDivergeForAnchoring(t *testing.T) {
	client, nodes := fleet(t, 1, 1, 3)
	// Three mutually divergent heads: no cluster reaches the majority bound
	// Q=2 of the 3-member basis, so anchor establishment fails closed.
	nodes[0].Return("eth_getBlockByNumber", referenceHeader(16, 0))
	nodes[1].Return("eth_getBlockByNumber", referenceHeader(16, 1))
	nodes[2].Return("eth_getBlockByNumber", referenceHeader(16, 2))
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	_, err := client.Call(ctx, methods.MethodGetBalance, "0xaddr", "latest")
	if !errors.Is(err, rpc.ErrConflict) {
		t.Fatalf("expected anchor failure on divergent heads, got %v", err)
	}
	if got := strings.Count(err.Error(), "anchor:"); got != 1 {
		t.Fatalf("expected exactly one anchor prefix, got %d in %q", got, err)
	}
}

// TestClientMajorityAnchorPinsTwoOfThreeHeads pins the default mode's reach
// (decisions 0028/0029): a 2-of-3 head majority corroborates the anchor, and
// the divergent third head is Reject evidence rather than a conflict.
func TestClientMajorityAnchorPinsTwoOfThreeHeads(t *testing.T) {
	client, nodes := fleet(t, 1, 1, 3)
	nodes[0].Return("eth_getBlockByNumber", referenceHeader(16, 0))
	nodes[1].Return("eth_getBlockByNumber", referenceHeader(16, 0))
	nodes[2].Return("eth_getBlockByNumber", referenceHeader(16, 2))
	balancePinnedAt(nodes, agreedHeadHash)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	decision, err := callDecision(client.Call(ctx, methods.MethodGetBalance, "0xaddr", "latest"))
	if err != nil {
		t.Fatal(err)
	}
	if decision.Status != rpc.Corroborated || len(decision.Support) != t09ObservedCount(t, decision, 3) {
		t.Fatalf("expected corroborated read over the majority anchor, got %+v", decision)
	}
}

func TestClientNormalizesBlockResponsesAcrossSources(t *testing.T) {
	// Providers spell hexadecimal differently; the method policy must treat
	// both answers as one canonical value.
	client, nodes := fleet(t, 1, 1, 2)
	raw := json.RawMessage(fixtureBlock(t, 1))
	var object map[string]json.RawMessage
	_ = json.Unmarshal(raw, &object)
	var hash string
	_ = json.Unmarshal(object["hash"], &hash)
	nodes[0].ReturnRaw(methods.MethodGetBlockByHash, t09UpperHex(t, raw))
	nodes[1].ReturnRaw(methods.MethodGetBlockByHash, raw)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	decision, err := callDecision(client.Call(ctx, methods.MethodGetBlockByHash, hash, false))
	if err != nil {
		t.Fatal(err)
	}
	if decision.Status != rpc.Corroborated || len(decision.Support) != 2 {
		t.Fatalf("expected cross-spelling agreement to corroborate, got %+v", decision)
	}
}

func TestClientRejectsBlockThatDoesNotMatchRequestedHash(t *testing.T) {
	client, nodes := fleet(t, 1, 1, 3)
	pinned := fixtureBlock(t, 16)
	for _, node := range nodes {
		node.Return(methods.MethodGetBlockByHash, json.RawMessage(pinned))
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	requested := ethapi.Hash(common.HexToHash("0x" + strings.Repeat("42", 32)).Hex())
	if _, _, err := client.BlockByHash(ctx, requested); !errors.Is(err, ethguard.ErrMalformedResponse) {
		t.Fatalf("expected ErrMalformedResponse for wrong requested block, got %v", err)
	}
}

func TestMalformedFullBlockCannotJoinTheWinningCluster(t *testing.T) {
	client, nodes := fleet(t, 1, 1, 3)
	valid := fixtureBlock(t, 16)
	var malformed map[string]json.RawMessage
	if err := json.Unmarshal([]byte(valid), &malformed); err != nil {
		t.Fatal(err)
	}
	malformed["transactions"] = json.RawMessage(`[null]`)
	bad, err := json.Marshal(malformed)
	if err != nil {
		t.Fatal(err)
	}
	for i, node := range nodes {
		if i == 2 {
			node.Return(methods.MethodGetBlockByHash, bad)
		} else {
			node.Return(methods.MethodGetBlockByHash, json.RawMessage(valid))
		}
	}
	var object map[string]json.RawMessage
	if err := json.Unmarshal([]byte(valid), &object); err != nil {
		t.Fatal(err)
	}
	var requested string
	if err := json.Unmarshal(object["hash"], &requested); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	block, _, err := client.BlockByHash(ctx, ethapi.Hash(requested))
	if err != nil {
		t.Fatalf("valid majority should survive one malformed body: %v", err)
	}
	decision, _ := callDecision(client.Call(ctx, methods.MethodGetBlockByHash, requested, true))
	if block == nil || len(decision.Support) != 2 {
		t.Fatalf("expected two valid supporters, got block=%v decision=%+v", block, decision)
	}
}

func TestClientClassifiesFailuresThroughPublicSentinels(t *testing.T) {
	t.Run("closed client is pool closed", func(t *testing.T) {
		client, _ := fleet(t, 1, 1, 1)
		client.Close()

		_, err := client.Call(context.Background(), methods.MethodChainID)
		if !errors.Is(err, ethguard.ErrPoolClosed) {
			t.Fatalf("expected ErrPoolClosed, got %v", err)
		}
	})

	t.Run("dead fleet is all sources down", func(t *testing.T) {
		client, err := ethguard.Open(ethguard.Config{
			Upstreams: []config.Upstream{
				{ID: "dead-a", Endpoint: "http://127.0.0.1:1"},
				{ID: "dead-b", Endpoint: "http://127.0.0.1:2"},
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(client.Close)
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		_, err = client.Call(ctx, methods.MethodChainID)
		if !errors.Is(err, ethguard.ErrAllSourcesDown) {
			t.Fatalf("expected ErrAllSourcesDown, got %v", err)
		}
	})

	t.Run("all poisoned fleet is chain ID mismatch", func(t *testing.T) {
		client, _ := fleet(t, 5, 1, 3)
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		_, err := client.Call(ctx, methods.MethodChainID)
		if !errors.Is(err, ethguard.ErrChainIDMismatch) {
			t.Fatalf("expected ErrChainIDMismatch, got %v", err)
		}
	})

	t.Run("JSON-RPC errors remain no valid response", func(t *testing.T) {
		client, nodes := fleet(t, 1, 1, 3)
		for _, node := range nodes {
			node.Fail(methods.MethodGetBlockByHash, -32601, "method unavailable")
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		_, err := client.Call(ctx, methods.MethodGetBlockByHash, common.Hash{}.Hex(), false)
		if !errors.Is(err, ethguard.ErrNoValidResponse) {
			t.Fatalf("expected ErrNoValidResponse, got %v", err)
		}
	})

	t.Run("fleet of malformed blocks is malformed response", func(t *testing.T) {
		client, nodes := fleet(t, 1, 1, 3)
		for _, node := range nodes {
			node.Return("eth_getBlockByHash", "not-a-block")
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		decision, err := callDecision(client.Call(ctx, methods.MethodGetBlockByNumber, "0x10", false))
		if !errors.Is(err, ethguard.ErrMalformedResponse) {
			t.Fatalf("expected ErrMalformedResponse, got %v", err)
		}
		if len(decision.Faults) == 0 {
			t.Fatal("expected per-source normalize faults on decision")
		}
	})

	t.Run("typed decode miss is malformed response", func(t *testing.T) {
		// The pure JSON decoder owns this classification: the same decode the
		// typed boundary runs misses on a non-object canonical value.
		canonical := json.RawMessage(`"0x1"`)
		var out struct{ X int }
		if err := jsonsafe.Decode(canonical, &out); err == nil {
			t.Fatal("expected the decoder to miss on a non-object value")
		}
	})

	t.Run("poisoned identity rides on faults", func(t *testing.T) {
		client, nodes := fleet(t, 1, 1, 3)
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		// Hold the healthy business responses until this read's poisoned
		// handshake has completed, without delaying their identity checks.
		release := make(chan struct{})
		resume := sync.OnceFunc(func() { close(release) })
		defer resume()
		for _, node := range []*rpctest.Node{nodes[0], nodes[2]} {
			var identity sync.Once
			node.Handle(methods.MethodChainID, func(call rpctest.Call) (any, error) {
				checking := false
				identity.Do(func() { checking = true })
				if !checking {
					select {
					case <-release:
					case <-call.Context.Done():
						return nil, call.Context.Err()
					}
				}
				return "0x1", nil
			})
			node.Return(methods.MethodBlockNumber, "0x10")
		}
		checking := make(chan struct{})
		nodes[1].Handle(methods.MethodChainID, func(rpctest.Call) (any, error) {
			close(checking)
			return "0x5", nil
		})
		type readResult struct {
			decision rpc.Decision
			err      error
		}
		finished := make(chan readResult, 1)
		go func() {
			decision, err := callDecision(client.Call(ctx, methods.MethodChainID))
			finished <- readResult{decision: decision, err: err}
		}()
		select {
		case <-checking:
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
		// A concurrent sample joins an in-flight identity check or excludes
		// the already-quarantined source. Neither path can finish before
		// the poisoned identity is known; the healthy sample is not blocked.
		if _, err := client.Sample(ctx, methods.MethodBlockNumber); err != nil {
			t.Fatal(err)
		}
		resume()
		var completed readResult
		select {
		case completed = <-finished:
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
		decision, err := completed.decision, completed.err
		if err != nil {
			t.Fatal(err)
		}
		if decision.Status != rpc.Corroborated || decision.Adjudication.Basis != 3 || decision.Adjudication.Required != 2 || len(decision.Support) != 2 {
			t.Fatalf("expected a two-source majority on the fixed three-member basis, got %+v", decision)
		}
		if len(decision.SourceFaults) != 1 || decision.SourceFaults[0].Source.URL != nodes[1].URL() || !errors.Is(decision.SourceFaults[0].Err, ethguard.ErrChainIDMismatch) {
			t.Fatalf("expected a source-attributed chain mismatch, got %+v", decision.SourceFaults)
		}
		poisoned := false
		for _, fault := range decision.Faults {
			if errors.Is(fault, ethguard.ErrChainIDMismatch) {
				poisoned = true
			}
		}
		if !poisoned {
			t.Fatalf("expected chain-ID mismatch on faults, got %+v", decision.Faults)
		}
	})
}

func TestClientEmitsOneDecisionEventToLogger(t *testing.T) {
	var buf bytes.Buffer
	client, _ := fleet(t, 1, 1, 3, ethguard.Config{Logger: slog.New(
		slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	_, result, err := client.ChainID(ctx)
	if err != nil {
		t.Fatal(err)
	}
	attempts := 0
	for _, source := range result.Decision.Sources {
		if source.Attempted {
			attempts++
		}
	}
	if attempts < 2 || attempts > 3 {
		t.Fatalf("majority attempt count = %d", attempts)
	}
	out := buf.String()
	if got := strings.Count(out, "msg=\"ethguard decision\""); got != 1 {
		t.Fatalf("expected exactly one decision event, got %d in:\n%s", got, out)
	}
	for _, want := range []string{"method=eth_chainId", "status=corroborated", "conflict=false", fmt.Sprintf("sources=%d", attempts)} {
		if !strings.Contains(out, want) {
			t.Fatalf("expected %q in event:\n%s", want, out)
		}
	}
}

// Both configured observers receive the same invocation independently.
func TestRecorderAndLoggerBothReceiveEvents(t *testing.T) {
	pm := dprom.New()
	var buf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
	client, _ := fleet(t, 1, 1, 3,
		ethguard.Config{Logger: logger}, ethguard.Config{Recorder: pm})
	reg := promclient.NewRegistry()
	if err := reg.Register(pm); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	if _, _, err := client.ChainID(ctx); err != nil {
		t.Fatal(err)
	}
	if out := buf.String(); !strings.Contains(out, "ethguard decision") {
		t.Fatalf("logger was suppressed by the recorder: %s", out)
	}
	if got := sampleValue(t, reg, "ethguard_decisions_total",
		map[string]string{"method": "eth_chainId", "status": "corroborated"}); got != 1 {
		t.Fatalf("recorder should have received the event, decisions_total = %v", got)
	}
}

// sampleValue returns the value of the sample named name carrying exactly the
// given labels, gathered from reg.
func sampleValue(t *testing.T, reg *promclient.Registry, name string, want map[string]string) float64 {
	t.Helper()
	families, err := reg.Gather()
	if err != nil {
		t.Fatal(err)
	}
	for _, family := range families {
		if family.GetName() != name {
			continue
		}
		for _, metric := range family.GetMetric() {
			labels := map[string]string{}
			for _, pair := range metric.GetLabel() {
				labels[pair.GetName()] = pair.GetValue()
			}
			if len(labels) != len(want) {
				continue
			}
			match := true
			for key, value := range want {
				if labels[key] != value {
					match = false
					break
				}
			}
			if !match {
				continue
			}
			return metric.GetCounter().GetValue()
		}
	}
	t.Fatalf("no sample %v{%s}", want, name)
	return 0
}

func TestClientExposesDecisionsThroughPrometheus(t *testing.T) {
	pm := dprom.New()
	// Identity check off so dissent reaches aggregation.
	client, nodes := fleet(t, 1, 0, 3, ethguard.Config{Recorder: pm})

	reg := promclient.NewRegistry()
	if err := reg.Register(pm); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, _, err := client.ChainID(ctx); err != nil {
		t.Fatal(err)
	}
	if got := sampleValue(t, reg, "ethguard_decisions_total",
		map[string]string{"method": "eth_chainId", "status": "corroborated"}); got != 1 {
		t.Fatalf("decisions_total{corroborated} = %v, want 1", got)
	}

	nodes[1].Return("eth_chainId", "0x2")
	nodes[2].Return("eth_chainId", "0x3")
	ctx2, cancel2 := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel2()
	// A 3-way split leaves every cluster below Q=2: the invocation conflicts.
	if _, _, err := client.ChainID(ctx2); !errors.Is(err, rpc.ErrConflict) {
		t.Fatalf("expected conflict on second call, got %v", err)
	}
	if got := sampleValue(t, reg, "ethguard_conflicts_total",
		map[string]string{"method": "eth_chainId"}); got != 1 {
		t.Fatalf("conflicts_total = %v, want 1", got)
	}
	if got := sampleValue(t, reg, "ethguard_decisions_total",
		map[string]string{"method": "eth_chainId", "status": "failed"}); got != 1 {
		t.Fatalf("decisions_total{failed} = %v, want 1", got)
	}

	// Per-source RTT must be observable per configured source name.
	families, err := reg.Gather()
	if err != nil {
		t.Fatal(err)
	}
	var rttSeries int
	for _, family := range families {
		if family.GetName() != "ethguard_source_rtt_seconds" {
			continue
		}
		rttSeries += len(family.GetMetric())
	}
	if rttSeries != 3 {
		t.Fatalf("expected one rtt series per source, got %d", rttSeries)
	}
}

// TestAnchorEventsReportUnderBoundedLabel pins decision 0008: anchor
// establishment is observable under the fixed "anchor" literal, never under
// the wire method it fans out with.
func TestAnchorEventsReportUnderBoundedLabel(t *testing.T) {
	pm := dprom.New()
	client, nodes := fleet(t, 1, 1, 3, ethguard.Config{Recorder: pm})
	agreeOnHead(nodes)
	reg := promclient.NewRegistry()
	if err := reg.Register(pm); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := client.Call(ctx, methods.MethodGetBalance, "0xaddr", "latest"); err != nil {
		t.Fatal(err)
	}
	if got := sampleValue(t, reg, "ethguard_decisions_total",
		map[string]string{"method": "anchor", "status": "corroborated"}); got != 1 {
		t.Fatalf("decisions_total{anchor,corroborated} = %v, want 1", got)
	}

	nodes[1].Return("eth_getBlockByNumber", referenceHeader(16, 1))
	nodes[2].Return("eth_getBlockByNumber", referenceHeader(16, 2))
	ctx2, cancel2 := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel2()
	// Three mutually divergent heads leave no majority: anchoring conflicts.
	if _, err := client.Call(ctx2, methods.MethodGetBalance, "0xaddr", "latest"); !errors.Is(err, rpc.ErrConflict) {
		t.Fatalf("expected anchor conflict on divergent heads, got %v", err)
	}
	if got := sampleValue(t, reg, "ethguard_decisions_total",
		map[string]string{"method": "anchor", "status": "failed"}); got != 1 {
		t.Fatalf("decisions_total{anchor,failed} = %v, want 1", got)
	}
	if got := sampleValue(t, reg, "ethguard_conflicts_total",
		map[string]string{"method": "anchor"}); got != 1 {
		t.Fatalf("conflicts_total{anchor} = %v, want 1", got)
	}

	families, err := reg.Gather()
	if err != nil {
		t.Fatal(err)
	}
	for _, family := range families {
		for _, metric := range family.GetMetric() {
			for _, pair := range metric.GetLabel() {
				if pair.GetName() == "method" && pair.GetValue() == methods.MethodGetBlockByNumber {
					t.Fatalf("anchoring leaked onto wire-method label in %s", family.GetName())
				}
			}
		}
	}
}

// Finality tags are request semantics. Latest is never consulted for an
// explicitly finalized query, and a minority cannot veto its fixed majority.
func TestFinalizedAnchoringKeepsRequestedSemantics(t *testing.T) {
	client, nodes := fleet(t, 1, 1, 3)
	finalized := referenceHeader(100, 0)
	scriptFinalizedHeads(t, nodes, func(i int) *types.Header { return referenceHeader(110, byte(i+1)) }, func(int) *types.Header { return finalized })
	balancePinnedAt(nodes, finalized.Hash().Hex())
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	decision, err := callDecision(client.Call(ctx, methods.MethodGetBalance, t09Address, "finalized"))
	if err != nil || decision.Reference == nil || decision.Reference.Height != 100 || decision.Reference.Tag != "finalized" {
		t.Fatalf("reference=%+v err=%v", decision.Reference, err)
	}
	for _, node := range nodes {
		for _, call := range node.Calls() {
			if call.Method == methods.MethodGetBlockByNumber && string(call.Params[0]) != `"finalized"` {
				t.Fatalf("finalized query used another tag: %s", call.Params[0])
			}
			if call.Method == methods.MethodGetBalance && objectBlockHash(call) != finalized.Hash().Hex() {
				t.Fatalf("balance escaped finalized hash: %s", call.Params)
			}
		}
	}
}

func TestFinalizedAnchoringDoesNotBlameLaggingReporter(t *testing.T) {
	client, nodes := fleet(t, 1, 1, 3)
	chain := commonHeads(t, nodes, []uint64{102, 102, 2})
	balancePinnedAt(nodes, chain[102].Hash().Hex())
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	decision, err := callDecision(client.Call(ctx, methods.MethodGetBalance, t09Address, "finalized"))
	if err != nil || decision.Reference == nil || decision.Reference.Height != 102 {
		t.Fatalf("reference=%+v err=%v", decision.Reference, err)
	}
	for _, fault := range decision.Reference.SourceFaults {
		if strings.Contains(fault.Err.Error(), "stale") {
			t.Fatalf("valid lagging source blamed: %+v", fault)
		}
	}
}

func TestFinalizedAnchoringAcceptsFixedMajorityDespiteMinorityFork(t *testing.T) {
	client, nodes := fleet(t, 1, 1, 3)
	head := referenceHeader(100, 0)
	scriptFinalizedHeads(t, nodes, func(int) *types.Header { return referenceHeader(110, 0) }, func(i int) *types.Header {
		if i == 2 {
			return referenceHeader(100, 1)
		}
		return head
	})
	balancePinnedAt(nodes, head.Hash().Hex())
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	decision, err := callDecision(client.Call(ctx, methods.MethodGetBalance, t09Address, "finalized"))
	if err != nil || decision.Reference == nil || decision.Reference.Hash != head.Hash().Hex() || len(decision.Reference.Support) != 2 {
		t.Fatalf("reference=%+v err=%v", decision.Reference, err)
	}
}

// Ordinary reads and Status must not start an idle background tip sampler.
func TestOrdinaryUseDoesNotStartIdleTipPolling(t *testing.T) {
	client, nodes := fleet(t, 1, 1, 3)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, _, err := client.ChainID(ctx); err != nil {
		t.Fatal(err)
	}
	for range 10 {
		_ = client.Status()
	}
	select {
	case <-time.After(50 * time.Millisecond):
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	for _, node := range nodes {
		for _, call := range node.Calls() {
			if call.Method != methods.MethodChainID {
				t.Fatalf("ordinary use started background request: %+v", call)
			}
		}
	}
}

// anchorEstablishments counts block-head queries across the whole fleet:
// the wire footprint of anchor establishment.
func anchorEstablishments(nodes []*rpctest.Node) int {
	total := 0
	for _, node := range nodes {
		for _, call := range node.Calls() {
			if call.Method == methods.MethodGetBlockByNumber {
				total++
			}
		}
	}
	return total
}

// TestGasPriceIsSelectedWithOutlierEvidence pins the Variable-group
// contract end to end: the fleet's lower median wins, unanimous fleets still
// stay Selected (never Corroborated), and outliers ride as evidence.
func TestGasPriceIsSelectedWithOutlierEvidence(t *testing.T) {
	client, nodes := fleet(t, 1, 1, 3)
	nodes[0].Return("eth_gasPrice", "0x3b9aca00") // 1 gwei
	nodes[1].Return("eth_gasPrice", "0x3b9aca00")
	nodes[2].Return("eth_gasPrice", "0x77359400") // 2 gwei outlier
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	value, _, err := client.SuggestGasPrice(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if value.Int64() != 1_000_000_000 {
		t.Fatalf("expected median 1 gwei, got %v", value)
	}
	decision, _ := callDecision(client.Call(ctx, methods.MethodGasPrice))
	if decision.Status != rpc.Selected || len(decision.Support) != 2 || len(decision.Reject) != 1 {
		t.Fatalf("expected selected median with outlier evidence, got %+v", decision)
	}
}

// TestGasPriceUnanimousStaysSelected proves the honesty ceiling through the
// The moving gas-price method stays Selected even when all sources agree;
// source agreement does not turn a local estimate into a corroborated fact.
func TestGasPriceAgreementStaysSelected(t *testing.T) {
	client, nodes := fleet(t, 1, 1, 3)
	for _, node := range nodes {
		node.Return("eth_gasPrice", "0x3b9aca00")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	value, _, err := client.SuggestGasPrice(ctx)
	if err != nil {
		t.Fatal(err)
	}
	decision, _ := callDecision(client.Call(ctx, methods.MethodGasPrice))
	if decision.Status != rpc.Selected {
		t.Fatalf("unanimous variable result must stay selected, got %v", decision.Status)
	}
	if len(decision.Support) != t09ObservedCount(t, decision, 3) || decision.Reject != nil {
		t.Fatalf("expected the whole fleet in support, got %+v", decision)
	}
	if value.Int64() <= 0 {
		t.Fatalf("expected a decoded positive gas price, got %v", value)
	}
}

// TestPeerCountIsUpstreamLocalSelected pins the Local-group contract: each
// answer describes one provider's own state, so the first healthy source's
// value stands as Selected — differing answers are not dissent.
func TestPeerCountIsUpstreamLocalSelected(t *testing.T) {
	client, nodes := fleet(t, 1, 0, 3)
	for i, node := range nodes {
		node.Return("net_peerCount", fmt.Sprintf("0x%x", 5+i))
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	count, _, err := client.PeerCount(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if count != 5 {
		t.Fatalf("expected the first source's local count, got %d", count)
	}
	decision, _ := callDecision(client.Call(ctx, methods.MethodPeerCount))
	if decision.Status != rpc.Selected || len(decision.Support) != 1 || len(decision.Reject) != 0 {
		t.Fatalf("expected a selected local read naming its one source, got %+v", decision)
	}
}

// TestSyncingReportsConsultedSourceState covers both wire shapes of
// eth_syncing through the typed wrapper.
func TestSyncingReportsConsultedSourceState(t *testing.T) {
	client, nodes := fleet(t, 1, 1, 3)
	for _, node := range nodes {
		node.Return("eth_syncing", false)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	progress, _, err := client.SyncProgress(ctx)
	if err != nil || progress != nil {
		t.Fatalf("expected synced-fleet nil progress, got %v %v", progress, err)
	}
	decision, _ := callDecision(client.Call(ctx, methods.MethodSyncing))
	if decision.Status != rpc.Selected {
		t.Fatalf("expected selected local read, got %v", decision.Status)
	}

	nodes[0].Return("eth_syncing", map[string]any{
		"startingBlock": "0x0", "currentBlock": "0x64", "highestBlock": "0xc8",
	})
	progress, _, err = client.SyncProgress(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if progress == nil || progress.CurrentBlock == nil || *progress.CurrentBlock != "0x64" || progress.HighestBlock == nil || *progress.HighestBlock != "0xc8" {
		t.Fatalf("expected decoded sync progress, got %+v", progress)
	}
}

// TestClientHandlesConcurrentCallsUnderSharedRecorder exercises the
// Recorder contract (safe for concurrent use) and the client's fan-out under
// -race, mixing plain and anchored reads through one sink.
func TestClientHandlesConcurrentCallsUnderSharedRecorder(t *testing.T) {
	pm := dprom.New()
	client, nodes := fleet(t, 1, 1, 3, ethguard.Config{Recorder: pm})
	agreeOnHead(nodes)

	const workers = 6
	var wg sync.WaitGroup
	failed := make(chan error, 1)
	for i := range workers {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			for range 5 {
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				var err error
				if i%2 == 0 {
					_, _, err = client.ChainID(ctx)
				} else {
					_, err = client.Call(ctx, methods.MethodGetBalance, "0xaddr", "latest")
				}
				cancel()
				if err != nil {
					select {
					case failed <- err:
					default:
					}
					return
				}
			}
		}(i)
	}
	wg.Wait()
	select {
	case err := <-failed:
		t.Fatal(err)
	default:
	}
}

// receiptFixture builds a schema-valid receipt as real providers emit it:
// hexadecimal quantities as strings, from/to present, contractAddress null
// for a non-creation transaction, and a zero bloom because the logs are
// empty (the derivation rule DecodeReceipt checks holds by construction).
func receiptFixture(txHash string) map[string]any {
	return map[string]any{
		"transactionHash":   txHash,
		"transactionIndex":  "0x1",
		"blockHash":         agreedHeadHash,
		"blockNumber":       "0x10",
		"from":              "0x" + strings.Repeat("aa", 20),
		"to":                "0x" + strings.Repeat("bb", 20),
		"cumulativeGasUsed": "0x5208",
		"gasUsed":           "0x5208",
		"contractAddress":   nil,
		"logs":              []any{},
		"logsBloom":         "0x" + strings.Repeat("00", 256),
		"type":              "0x0",
		"status":            "0x1",
		"effectiveGasPrice": "0x4a817c800",
	}
}

func TestClientCorroboratesReceiptAcrossSources(t *testing.T) {
	client, nodes := fleet(t, 1, 1, 3)
	txHash := "0x" + strings.Repeat("42", 32)
	for _, node := range nodes {
		node.Return(methods.MethodGetTransactionReceipt, receiptFixture(txHash))
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	receipt, _, err := client.TransactionReceipt(ctx, ethapi.Hash(txHash))
	if err != nil {
		t.Fatal(err)
	}
	decision, _ := callDecision(client.Call(ctx, methods.MethodGetTransactionReceipt, txHash))
	if string(receipt.TransactionHash) != txHash || decision.Status != rpc.Corroborated || len(decision.Support) != t09ObservedCount(t, decision, 3) {
		t.Fatalf("expected corroborated receipt across three sources, got %+v %+v", receipt, decision)
	}

	// The wire must carry the exact requested hash to every source.
	for i, node := range nodes {
		var saw bool
		for _, call := range node.Calls() {
			if call.Method != methods.MethodGetTransactionReceipt {
				continue
			}
			var got string
			if err := json.Unmarshal(call.Params[0], &got); err != nil || got != txHash {
				t.Fatalf("node %d was asked for %s, want %s", i, call.Params[0], txHash)
			}
			saw = true
		}
		if !saw {
			t.Fatalf("node %d was never asked for the receipt", i)
		}
	}
}

func TestClientAttachesReceiptExtensionsToDecision(t *testing.T) {
	client, nodes := fleet(t, 1, 1, 3)
	txHash := "0x" + strings.Repeat("43", 32)
	object := receiptFixture(txHash)
	object["l1Fee"] = "0x10"
	for _, node := range nodes {
		node.Return(methods.MethodGetTransactionReceipt, object)
	}
	decision, err := callDecision(client.Call(context.Background(), methods.MethodGetTransactionReceipt, txHash))
	if err != nil {
		t.Fatal(err)
	}
	if decision.Extensions == nil || len(decision.Extensions.Fields) != 1 {
		t.Fatalf("extensions = %#v, want one extension", decision.Extensions)
	}
	extension := decision.Extensions.Fields[0]
	if extension.Kind != rpc.AcceptedExtension || extension.Path != "/l1Fee" || len(extension.Sources) != len(decision.Support) {
		t.Fatalf("extension = %#v", extension)
	}
	if extension.CoreObjectFingerprint == "" {
		t.Fatal("extension has no core object fingerprint")
	}
}

func TestClientWithholdsBelowThresholdReceiptExtension(t *testing.T) {
	// Both core votes are required, including the one carrying the extension.
	client, nodes := fleet(t, 1, 1, 2)
	txHash := "0x" + strings.Repeat("44", 32)
	object := receiptFixture(txHash)
	object["l1Fee"] = "0x10"
	nodes[0].Return(methods.MethodGetTransactionReceipt, object)
	nodes[1].Return(methods.MethodGetTransactionReceipt, receiptFixture(txHash))
	decision, err := callDecision(client.Call(context.Background(), methods.MethodGetTransactionReceipt, txHash))
	if err != nil {
		t.Fatal(err)
	}
	if decision.Extensions == nil || len(decision.Extensions.Fields) != 0 {
		t.Fatalf("below-threshold extension was accepted: %#v", decision.Extensions)
	}
	if decision.Diagnostics == nil || !hasDiagnosticPath(decision.Diagnostics.Residuals, "/l1Fee") {
		t.Fatalf("below-threshold extension was not retained in diagnostics: %#v", decision.Diagnostics)
	}
}

func hasDiagnosticPath(fields []rpc.FieldObservation, path string) bool {
	for _, field := range fields {
		if field.Path == path {
			return true
		}
	}
	return false
}

func TestClientRejectsReceiptThatDoesNotMatchRequestedTransaction(t *testing.T) {
	client, nodes := fleet(t, 1, 1, 3)
	returnedHash := "0x" + strings.Repeat("42", 32)
	for _, node := range nodes {
		node.Return(methods.MethodGetTransactionReceipt, receiptFixture(returnedHash))
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	requested := ethapi.Hash(common.HexToHash("0x" + strings.Repeat("43", 32)).Hex())
	if _, _, err := client.TransactionReceipt(ctx, requested); !errors.Is(err, ethguard.ErrMalformedResponse) {
		t.Fatalf("expected ErrMalformedResponse for wrong requested receipt, got %v", err)
	}
}

func TestClientCorroboratesReceiptAbsenceAsNotFound(t *testing.T) {
	client, nodes := fleet(t, 1, 1, 3)
	for _, node := range nodes {
		node.Return(methods.MethodGetTransactionReceipt, nil)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	_, decision, err := typedReceiptProbe(ctx, client, ethapi.Hash(common.HexToHash("0x"+strings.Repeat("42", 32)).Hex()))
	if !errors.Is(err, ethguard.ErrNotFound) {
		t.Fatalf("expected ethguard.ErrNotFound, got %v", err)
	}
	// Unanimous null is corroborated agreement at aggregation; the typed
	// boundary maps that absence to ethguard.ErrNotFound while the decision view
	// retains the 3-source agreement on Status/Support/Value.
	if decision.Status != rpc.Corroborated || len(decision.Support) != t09ObservedCount(t, decision, 3) {
		t.Fatalf("expected corroborated null agreement behind the NotFound mapping, got %+v", decision)
	}
}

// TestClientResolvesReceiptPresenceSplitByMajority pins decision 0022's
// interaction with the new default mode: null is a comparable answer, so a
// presence split adjudicates like ordinary dissent — the fixed-membership
// majority (0028) corroborates the 2-source object cluster and records an
// assessed null answer in Reject.
func TestClientResolvesReceiptPresenceSplitByMajority(t *testing.T) {
	client, nodes := fleet(t, 1, 1, 3)
	receipt := receiptFixture("0x" + strings.Repeat("42", 32))
	for _, node := range nodes[:2] {
		node.Return(methods.MethodGetTransactionReceipt, receipt)
	}
	nodes[2].Return(methods.MethodGetTransactionReceipt, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	_, decision, err := typedReceiptProbe(ctx, client, ethapi.Hash(common.HexToHash("0x"+strings.Repeat("42", 32)).Hex()))
	if err != nil {
		t.Fatal(err)
	}
	assertTwoSourceMajority(t, decision, nodes[2])
}

// TestClientKeepsPresenceSplitOnTheDynamicMajorityPath preserves the object
// cluster while retaining any assessed null answer as reject evidence.
func TestClientKeepsPresenceSplitOnTheDynamicMajorityPath(t *testing.T) {
	client, nodes := fleet(t, 1, 1, 3)
	receipt := receiptFixture("0x" + strings.Repeat("42", 32))
	for _, node := range nodes[:2] {
		node.Return(methods.MethodGetTransactionReceipt, receipt)
	}
	nodes[2].Return(methods.MethodGetTransactionReceipt, nil)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	_, decision, err := typedReceiptProbe(ctx, client, ethapi.Hash(common.HexToHash("0x"+strings.Repeat("42", 32)).Hex()))
	if err != nil {
		t.Fatalf("expected dynamic majority to accept the object cluster, got %v", err)
	}
	assertTwoSourceMajority(t, decision, nodes[2])
}

func TestClientRejectsUnanimousReceiptMissingRequiredFields(t *testing.T) {
	client, nodes := fleet(t, 1, 1, 3)
	broken := receiptFixture("0x" + strings.Repeat("42", 32))
	delete(broken, "logsBloom")
	for _, node := range nodes {
		node.Return(methods.MethodGetTransactionReceipt, broken)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// Admission binds the required-field set before clustering, so a fleet
	// that unanimously reports a schema-invalid payload is rejected at
	// admission: no cluster forms, the decision is Unknown, and the typed
	// boundary never runs. Scheme B: an error return must not carry
	// Corroborated even when every source agrees on the bytes.
	_, decision, err := typedReceiptProbe(ctx, client, ethapi.Hash(common.HexToHash("0x"+strings.Repeat("42", 32)).Hex()))
	if !errors.Is(err, ethguard.ErrMalformedResponse) {
		t.Fatalf("expected ErrMalformedResponse for schema-invalid unanimous payload, got %v", err)
	}
	if decision.Status != rpc.Unknown {
		t.Fatalf("expected Unknown on admission rejection, got %+v", decision)
	}
}

// signedTxFixture marshals a signed legacy transaction the way a node
// reports it: the envelope fields plus the context fields (hash, from, and
// blockNumber when mined) that ride alongside them on the wire.
func signedTxFixture(t *testing.T, mined bool) json.RawMessage {
	t.Helper()
	key, err := crypto.HexToECDSA("deadbeefdeadbeefdeadbeefdeadbeefdeadbeefdeadbeefdeadbeefdeadbeef")
	if err != nil {
		t.Fatal(err)
	}
	to := common.HexToAddress("0x" + strings.Repeat("bb", 20))
	tx := types.NewTransaction(7, to, big.NewInt(1_000_000_000_000_000_000), 21000, big.NewInt(1_000_000_000), nil)
	signed, err := types.SignTx(tx, types.HomesteadSigner{}, key)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := signed.MarshalJSON()
	if err != nil {
		t.Fatal(err)
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil {
		t.Fatal(err)
	}
	obj["hash"] = json.RawMessage(fmt.Sprintf("%q", signed.Hash().Hex()))
	obj["from"] = json.RawMessage(fmt.Sprintf("%q", crypto.PubkeyToAddress(key.PublicKey).Hex()))
	if mined {
		obj["blockNumber"] = json.RawMessage(`"0x10"`)
		obj["blockHash"], _ = json.Marshal(agreedHeadHash)
		obj["blockTimestamp"] = json.RawMessage(`"0x1"`)
		obj["transactionIndex"] = json.RawMessage(`"0x0"`)
	} else {
		for _, field := range []string{"blockHash", "blockNumber", "blockTimestamp", "transactionIndex"} {
			obj[field] = json.RawMessage("null")
		}
	}
	out, err := json.Marshal(obj)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestClientCorroboratesTransactionByHash(t *testing.T) {
	client, nodes := fleet(t, 1, 1, 3)
	raw := signedTxFixture(t, true)
	var want types.Transaction
	if err := json.Unmarshal(raw, &want); err != nil {
		t.Fatal(err)
	}
	for _, node := range nodes {
		node.Return(methods.MethodGetTransactionByHash, raw)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	tx, _, _, err := client.TransactionByHash(ctx, ethapi.Hash(want.Hash().Hex()))
	if err != nil {
		t.Fatal(err)
	}
	decision, _ := callDecision(client.Call(ctx, methods.MethodGetTransactionByHash, want.Hash().Hex()))
	if typedTransactionBridge(t, tx).Hash() != want.Hash() || decision.Status != rpc.Corroborated || len(decision.Support) != t09ObservedCount(t, decision, 3) {
		t.Fatalf("expected corroborated transaction across three sources, got %+v %+v", tx, decision)
	}
}

func TestClientRejectsTransactionThatDoesNotMatchRequestedHash(t *testing.T) {
	client, nodes := fleet(t, 1, 1, 3)
	raw := signedTxFixture(t, true)
	for _, node := range nodes {
		node.Return(methods.MethodGetTransactionByHash, raw)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	requested := ethapi.Hash(common.HexToHash("0x" + strings.Repeat("42", 32)).Hex())
	if _, _, _, err := client.TransactionByHash(ctx, requested); !errors.Is(err, ethguard.ErrMalformedResponse) {
		t.Fatalf("expected ErrMalformedResponse for wrong requested transaction, got %v", err)
	}
}

func TestClientRejectsTransactionWithFabricatedHash(t *testing.T) {
	client, nodes := fleet(t, 1, 1, 3)
	broken := signedTxFixture(t, true)
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(broken, &obj); err != nil {
		t.Fatal(err)
	}
	obj["hash"] = json.RawMessage(fmt.Sprintf("%q", "0x"+strings.Repeat("77", 32)))
	out, err := json.Marshal(obj)
	if err != nil {
		t.Fatal(err)
	}
	for _, node := range nodes {
		node.Return(methods.MethodGetTransactionByHash, json.RawMessage(out))
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// The fleet agrees, so corroboration passes; the wire hash disagrees with
	// the recomputed signature hash, so the typed boundary rejects it.
	if _, _, _, err := client.TransactionByHash(ctx, ethapi.Hash(common.HexToHash("0x"+strings.Repeat("42", 32)).Hex())); !errors.Is(err, ethguard.ErrMalformedResponse) {
		t.Fatalf("expected ErrMalformedResponse for fabricated wire hash, got %v", err)
	}
}

func TestClientMapsTransactionAbsenceToNotFound(t *testing.T) {
	client, nodes := fleet(t, 1, 1, 3)
	for _, node := range nodes {
		node.Return(methods.MethodGetTransactionByHash, nil)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	_, _, _, err := client.TransactionByHash(ctx, ethapi.Hash(common.HexToHash("0x"+strings.Repeat("42", 32)).Hex()))
	if !errors.Is(err, ethguard.ErrNotFound) {
		t.Fatalf("expected ethguard.ErrNotFound, got %v", err)
	}
	// Same boundary rule as receipts: corroborated absence maps to NotFound
	// at the typed boundary, and the decision view retains the agreement.
	if decision, err := callDecision(client.Call(ctx, methods.MethodGetTransactionByHash, common.HexToHash("0x"+strings.Repeat("42", 32)).Hex())); err != nil || decision.Status != rpc.Corroborated {
		t.Fatalf("expected corroborated null agreement behind the NotFound mapping, got %+v %v", decision, err)
	}
}

func TestClientPinsBlockReceiptsToCorroboratedReference(t *testing.T) {
	client, nodes := fleet(t, 1, 1, 3)
	receipt := receiptFixture("0x" + strings.Repeat("42", 32))
	receipt["blockHash"] = agreedHeadHash
	receipt["blockNumber"] = "0x10"
	receipts := []any{receipt}
	for _, node := range nodes {
		node.Return("eth_getBlockByNumber", referenceHeader(16, 0))
		node.Handle(methods.MethodGetBlockReceipts, func(c rpctest.Call) (any, error) {
			var pin struct {
				BlockHash string `json:"blockHash"`
			}
			if err := json.Unmarshal(c.Params[0], &pin); err != nil {
				t.Errorf("decode fixture request: %v", err)
				return nil, err
			}
			if pin.BlockHash == agreedHeadHash {
				return receipts, nil
			}
			return fmt.Sprintf("unpinned reference %s", c.Params[0]), nil // divergence for anything unrewritten
		})
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	decision, err := callDecision(client.Call(ctx, methods.MethodGetBlockReceipts, "latest"))
	if err != nil {
		t.Fatal(err)
	}
	if decision.Status != rpc.Corroborated || len(decision.Support) != t09ObservedCount(t, decision, 3) {
		t.Fatalf("expected anchored receipts read to corroborate across three sources, got %+v", decision)
	}
	for i, node := range nodes {
		for _, call := range node.Calls() {
			if call.Method != methods.MethodGetBlockReceipts {
				continue
			}
			var pin struct {
				BlockHash string `json:"blockHash"`
			}
			if err := json.Unmarshal(call.Params[0], &pin); err != nil || pin.BlockHash != agreedHeadHash {
				t.Fatalf("node %d received unrewritten reference %s", i, call.Params[0])
			}
		}
	}
}

func TestClientMapsUnknownBlockReceiptsToNotFound(t *testing.T) {
	client, nodes := fleet(t, 1, 1, 3)
	for _, node := range nodes {
		node.Return(methods.MethodGetBlockReceipts, nil)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	requestedHash := ethapi.Hash(common.HexToHash("0x" + strings.Repeat("11", 32)).Hex())
	if _, _, err := client.BlockReceipts(ctx, blockHashRef(string(requestedHash))); !errors.Is(err, ethguard.ErrNotFound) {
		t.Fatalf("expected ethguard.ErrNotFound, got %v", err)
	}
}

func TestClientRejectsBlockReceiptsFromAnotherBlock(t *testing.T) {
	client, nodes := fleet(t, 1, 1, 3)
	for _, node := range nodes {
		node.Return(methods.MethodGetBlockReceipts, []any{
			receiptFixture("0x" + strings.Repeat("42", 32)),
		})
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	requested := ethapi.Hash(common.HexToHash("0x" + strings.Repeat("22", 32)).Hex())
	if _, _, err := client.BlockReceipts(ctx, blockHashRef(string(requested))); !errors.Is(err, ethguard.ErrMalformedResponse) {
		t.Fatalf("expected ErrMalformedResponse for receipts from another block, got %v", err)
	}
}

func TestMaxPriorityFeePerGasTakesLowerMedian(t *testing.T) {
	client, nodes := fleet(t, 1, 1, 3)
	nodes[0].Return(methods.MethodMaxPriorityFeePerGas, "0x3b9aca00") // 1 gwei
	nodes[1].Return(methods.MethodMaxPriorityFeePerGas, "0x3b9aca00")
	nodes[2].Return(methods.MethodMaxPriorityFeePerGas, "0x77359400") // 2 gwei outlier
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	tip, _, err := client.SuggestGasTipCap(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if tip.Int64() != 1_000_000_000 {
		t.Fatalf("expected lower median 1 gwei, got %v", tip)
	}
	decision, _ := callDecision(client.Call(ctx, methods.MethodMaxPriorityFeePerGas))
	if decision.Status != rpc.Selected {
		t.Fatalf("expected Selected ceiling for a variable result, got %+v", decision)
	}
}

func TestClientCorroboratesNetVersionAcrossSpellings(t *testing.T) {
	client, nodes := fleet(t, 1, 1, 3)
	nodes[0].Return(methods.MethodNetVersion, "1")
	nodes[1].Return(methods.MethodNetVersion, "1")
	nodes[2].Return(methods.MethodNetVersion, "01") // same identity, looser spelling
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	version, _, err := client.NetworkID(ctx)
	if err != nil {
		t.Fatal(err)
	}
	decision, _ := callDecision(client.Call(ctx, methods.MethodNetVersion))
	if version.Int64() != 1 || decision.Status != rpc.Corroborated || len(decision.Support) != t09ObservedCount(t, decision, 3) {
		t.Fatalf("expected cross-spelling net_version agreement to corroborate, got %v %+v", version, decision)
	}
}

func TestListeningIsUpstreamLocalSelected(t *testing.T) {
	client, nodes := fleet(t, 1, 1, 3)
	nodes[0].Return(methods.MethodListening, true)
	nodes[1].Return(methods.MethodListening, false) // differing answers are not dissent
	nodes[2].Return(methods.MethodListening, true)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// net_listening has no typed facade method: its full decision comes from
	// the generic entry, and the local answer decodes from the decision value.
	decision, err := callDecision(client.Call(ctx, methods.MethodListening))
	if err != nil {
		t.Fatal(err)
	}
	var listening bool
	if err := json.Unmarshal(decision.Value, &listening); err != nil {
		t.Fatal(err)
	}
	if !listening {
		t.Fatalf("expected the first source's answer, got %v", listening)
	}
	if decision.Status != rpc.Selected {
		t.Fatalf("expected Selected ceiling for a local result, got %+v", decision)
	}
}

func TestClientBlockNumberDerivesFromCorroboratedReference(t *testing.T) {
	t.Run("agrees on one head", func(t *testing.T) {
		client, nodes := fleet(t, 1, 1, 3)
		// A schema-valid block: the derivation decodes the reference fully,
		// not just its head identity. Anchor establishment rides the head
		// policy; the height fetch rides the hash-addressed method.
		pinned := fixtureBlock(t, 16)
		for _, node := range nodes {
			node.Return("eth_getBlockByNumber", json.RawMessage(pinned))
			node.Return("eth_getBlockByHash", json.RawMessage(pinned))
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		height, _, err := client.BlockNumber(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if height != 16 {
			t.Fatalf("expected derived height 16, got %d", height)
		}
		// The derivation must be visible in what does NOT hit the wire:
		// eth_blockNumber is never fanned out to any source.
		for i, node := range nodes {
			for _, call := range node.Calls() {
				if call.Method == "eth_blockNumber" {
					t.Fatalf("node %d received an eth_blockNumber fan-out", i)
				}
			}
		}
	})

	t.Run("projects the validated reference without a second fetch", func(t *testing.T) {
		client, nodes := fleet(t, 1, 1, 3)
		anchored := fixtureBlock(t, 16)
		wrong := fixtureBlock(t, 17)
		for _, node := range nodes {
			node.Return(methods.MethodGetBlockByNumber, json.RawMessage(anchored))
			node.Return(methods.MethodGetBlockByHash, json.RawMessage(wrong))
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		if height, _, err := client.BlockNumber(ctx); err != nil || height != 16 {
			t.Fatalf("validated reference projection=%d err=%v", height, err)
		}
		for _, node := range nodes {
			if countMethod(node.Calls(), methods.MethodGetBlockByHash) != 0 {
				t.Fatal("redundant block fetch after validated reference")
			}
		}

	})

	t.Run("divergent tips fail closed through anchor establishment", func(t *testing.T) {
		client, nodes := fleet(t, 1, 1, 3)
		// Three mutually divergent heads: no majority cluster exists, so the
		// anchor establishment itself conflicts.
		nodes[0].Return("eth_getBlockByNumber", referenceHeader(16, 0))
		nodes[1].Return("eth_getBlockByNumber", referenceHeader(16, 1))
		nodes[2].Return("eth_getBlockByNumber", referenceHeader(16, 2))
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		if _, _, err := client.BlockNumber(ctx); !errors.Is(err, rpc.ErrConflict) {
			t.Fatalf("expected anchor failure on divergent tips, got %v", err)
		}
	})
}

// fixtureBlock marshals a self-consistent block at the given height: the
// wire hash equals the header's computed hash, so DecodeBlock's integrity
// check passes.
func fixtureBlock(t *testing.T, number int64) string {
	t.Helper()
	head := &types.Header{
		ParentHash:  common.HexToHash("0x" + strings.Repeat("01", 32)),
		UncleHash:   types.EmptyUncleHash,
		Root:        common.HexToHash("0x" + strings.Repeat("02", 32)),
		TxHash:      types.EmptyTxsHash,
		ReceiptHash: common.HexToHash("0x" + strings.Repeat("03", 32)),
		Difficulty:  new(big.Int), // post-merge zero; must survive the round-trip
		Number:      big.NewInt(number),
		GasLimit:    30_000_000,
		Time:        5,
	}
	block := types.NewBlockWithHeader(head)
	raw, err := head.MarshalJSON()
	if err != nil {
		t.Fatal(err)
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil {
		t.Fatal(err)
	}
	obj["hash"] = json.RawMessage(fmt.Sprintf("%q", block.Hash().Hex()))
	obj["size"] = json.RawMessage(fmt.Sprintf("%q", fmt.Sprintf("0x%x", block.Size())))
	obj["transactions"] = json.RawMessage(`[]`)
	obj["uncles"] = json.RawMessage(`[]`)
	out, err := json.Marshal(obj)
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

// balanceDissentAt scripts three sources to answer want at the pinned hash
// and the rest dissent, so the winning cluster holds exactly three of the
// five attempted sources.
func balanceDissentAt(nodes []*rpctest.Node, hash, want, dissent string) {
	for i, node := range nodes {
		agree := i < 3
		node.Handle("eth_getBalance", func(c rpctest.Call) (any, error) {
			if objectBlockHash(c) == hash {
				if agree {
					return want, nil
				}
				return dissent, nil
			}
			return "0x1", nil // divergent elsewhere; only the anchor matters
		})
	}
}

// TestClientDynamicMajorityCoversAnchoredStateReads pins the fixed-basis
// majority path for anchored reads. Three of five sources agree at the
// corroborated anchor while two dissent, so the 3-source cluster is accepted.
func TestClientDynamicMajorityCoversAnchoredStateReads(t *testing.T) {
	client, nodes := fleet(t, 1, 1, 5)
	agreeOnHead(nodes) // anchor establishment still sees full agreement
	balanceDissentAt(nodes, agreedHeadHash, "0x64", "0x65")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	decision, err := callDecision(client.Call(ctx, methods.MethodGetBalance, "0xaddr", "latest"))
	if err != nil {
		t.Fatalf("dynamic majority should resolve the anchored read over dissent: %v", err)
	}
	if decision.Status != rpc.Corroborated || len(decision.Support) != 3 || len(decision.Participants) != 5 || decision.Adjudication.Required != 3 {
		t.Fatalf("expected a corroborated 3-source cluster, got %+v", decision)
	}
	if string(decision.Value) != `"0x64"` {
		t.Fatalf("expected the majority cluster's balance, got %s", decision.Value)
	}
}

// callAt scripts eth_call to answer want only at the anchored hash and
// revert everywhere else, so the test proves which reference rode the wire.
func callAt(nodes []*rpctest.Node, hash, want string) {
	for _, node := range nodes {
		node.Handle("eth_call", func(c rpctest.Call) (any, error) {
			if objectBlockHash(c) == hash {
				return want, nil
			}
			return nil, rpctest.RPCError(-32000, "execution reverted")
		})
	}
}

func TestClientCorroboratesCallOutcomeAcrossSources(t *testing.T) {
	client, nodes := fleet(t, 1, 1, 3)
	agreeOnHead(nodes)
	callAt(nodes, agreedHeadHash, "0xdeadbeef")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	decision, err := callDecision(client.Call(ctx, methods.MethodCall, map[string]any{"to": "0x1", "input": "0x00"}, "latest"))
	if err != nil {
		t.Fatal(err)
	}
	if decision.Status != rpc.Corroborated || string(decision.Value) != `"0xdeadbeef"` {
		t.Fatalf("expected corroborated call result, got %+v", decision)
	}
	if decision.BlockRef != agreedHeadHash {
		t.Fatalf("expected the anchored rewrite recorded as block ref, got %q", decision.BlockRef)
	}
}

type decisionEvents chan observe.DecisionEvent

func (events decisionEvents) RecordDecision(event observe.DecisionEvent) { events <- event }

func TestClientCorroboratedRevertIsAnObservation(t *testing.T) {
	events := make(decisionEvents, 8)
	client, nodes := fleet(t, 1, 1, 2, ethguard.Config{Recorder: events})
	agreeOnHead(nodes)
	for _, node := range nodes {
		node.Fail("eth_call", -32000, "execution reverted")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	decision, err := callDecision(client.Call(ctx, methods.MethodCall, map[string]any{"to": "0x1", "input": "0x00"}, "latest"))
	if err != nil {
		t.Fatalf("a unanimous revert is a corroborated observation, not a failure: %v", err)
	}
	if decision.Status != rpc.Corroborated {
		t.Fatalf("expected corroborated revert observation, got %+v", decision)
	}
	if string(decision.Value) != "{}" || decision.Revert == nil || decision.Revert.Message != "execution reverted" {
		t.Fatalf("expected protected empty revert value and separate context, got value=%s context=%+v", decision.Value, decision.Revert)
	}
	callEvents := 0
	for len(events) > 0 {
		event := <-events
		if event.Method != methods.MethodCall {
			continue
		}
		callEvents++
		if event.Status != "corroborated" || len(event.Attempts) != len(nodes) {
			t.Fatalf("unexpected event: %+v", event)
		}
		for _, attempt := range event.Attempts {
			if attempt.Failed {
				t.Fatalf("corroborated revert must not fail its source: %+v", attempt)
			}
		}
	}
	if callEvents != 1 {
		t.Fatalf("expected one call event, got %d", callEvents)
	}
}

// TestClientMajorityResolvesCallClassSplit pins how the default mode treats a
// result/revert split: a revert envelope is a comparable class whose key
// includes revert data, so the split is ordinary dissent and the 2-of-3
// result cluster corroborates.
func TestClientMajorityResolvesCallClassSplit(t *testing.T) {
	client, nodes := fleet(t, 1, 1, 3)
	agreeOnHead(nodes)
	callAt(nodes, agreedHeadHash, "0xdeadbeef") // two sources answer; the third reverts below
	nodes[2].Handle("eth_call", func(c rpctest.Call) (any, error) {
		return nil, rpctest.RPCError(-32000, "execution reverted")
	})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	decision, err := callDecision(client.Call(ctx, methods.MethodCall, map[string]any{"to": "0x1", "input": "0x00"}, "latest"))
	if err != nil {
		t.Fatal(err)
	}
	assertTwoSourceMajority(t, decision, nodes[2])
	if string(decision.Value) != `"0xdeadbeef"` || decision.Revert != nil {
		t.Fatalf("expected majority call result, got value=%s revert=%+v", decision.Value, decision.Revert)
	}
}

func TestEstimateGasIsAnchoredMedian(t *testing.T) {
	client, nodes := fleet(t, 1, 1, 3)
	agreeOnHead(nodes)
	estimates := []string{"0x64", "0x66", "0x68"}
	for i, node := range nodes {
		want := estimates[i]
		node.Handle("eth_estimateGas", func(c rpctest.Call) (any, error) {
			if objectBlockHash(c) == agreedHeadHash {
				return want, nil
			}
			return nil, rpctest.RPCError(-32000, "execution reverted")
		})
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	decision, err := callDecision(client.Call(ctx, methods.MethodEstimateGas, map[string]any{"to": "0x1", "gas": 21000}, "latest"))
	if err != nil {
		t.Fatal(err)
	}
	if decision.Status != rpc.Selected || string(decision.Value) != `"0x66"` {
		t.Fatalf("expected selected lower median 0x66, got %+v", decision)
	}
}

func TestGetLogsPinsTheFilterRangeOnTheWire(t *testing.T) {
	client, nodes := fleet(t, 1, 1, 3)
	agreeOnHead(nodes)
	logs := []map[string]any{{
		"address": "0x0000000000000000000000000000000000000001",
		"topics":  []string{}, "data": "0x", "blockNumber": "0x10",
		"transactionHash":  "0x0000000000000000000000000000000000000000000000000000000000000001",
		"transactionIndex": "0x0", "blockHash": agreedHeadHash,
		"logIndex": "0x0", "removed": false,
	}}
	for _, node := range nodes {
		node.Handle("eth_getLogs", func(c rpctest.Call) (any, error) {
			if len(c.Params) != 1 {
				return nil, rpctest.RPCError(-32602, "expected filter object")
			}
			var filter map[string]any
			if err := json.Unmarshal(c.Params[0], &filter); err != nil {
				return nil, rpctest.RPCError(-32602, "malformed filter")
			}
			if filter["blockHash"] == agreedHeadHash && filter["fromBlock"] == nil && filter["toBlock"] == nil {
				return logs, nil
			}
			return nil, rpctest.RPCError(-32602, "range was not pinned to the corroborated block identity")
		})
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	decision, err := callDecision(client.Call(ctx, methods.MethodGetLogs, map[string]any{"fromBlock": "latest", "toBlock": "latest"}))
	if err != nil {
		t.Fatal(err)
	}
	if decision.Status != rpc.Corroborated || decision.BlockRef != "0x10" {
		t.Fatalf("expected corroborated height-pinned log query, got %+v", decision)
	}
}

func TestFeeHistoryPinsNewestToTheCorroboratedHeight(t *testing.T) {
	client, nodes := fleet(t, 1, 1, 3)
	installFeePath(nodes)
	fixture := map[string]any{
		"oldestBlock":   "0xe",
		"baseFeePerGas": []string{"0x0", "0x1", "0x2", "0x3"},
		"gasUsedRatio":  []float64{0, 0.5, 0.25},
	}
	for _, node := range nodes {
		node.Handle("eth_feeHistory", func(c rpctest.Call) (any, error) {
			var newest string
			if len(c.Params) == 3 && json.Unmarshal(c.Params[1], &newest) == nil && newest == "0x10" {
				return fixture, nil
			}
			return nil, rpctest.RPCError(-32602, "newest was not the corroborated height")
		})
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	history, _, err := client.FeeHistory(ctx, 3, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	decision, _ := callDecision(client.Call(ctx, methods.MethodFeeHistory, uint64(3), "latest", []float64(nil)))
	if decision.Status != rpc.Corroborated || decision.BlockRef != "0x10" {
		t.Fatalf("expected corroborated height-pinned history, got %+v", decision)
	}
	if history.OldestBlock != "0xe" || len(history.BaseFeePerGas) != 4 {
		t.Fatalf("unexpected decoded history: %+v", history)
	}
}

// A failed latest query must never be silently reinterpreted as finalized.
func TestLatestDoesNotFallBackToFinalized(t *testing.T) {
	client, nodes := fleet(t, 1, 1, 3)
	scriptFinalizedHeads(t, nodes, func(i int) *types.Header { return referenceHeader(16, byte(i+1)) }, func(int) *types.Header { return referenceHeader(8, 0) })
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	_, err := client.Call(ctx, methods.MethodGetBalance, t09Address, "latest")
	if !errors.Is(err, ethguard.ErrConflict) {
		t.Fatalf("expected conflict, got %v", err)
	}
	for _, node := range nodes {
		for _, call := range node.Calls() {
			if call.Method == methods.MethodGetBlockByNumber && string(call.Params[0]) == `"finalized"` {
				t.Fatal("latest fell back to finalized")
			}
		}
	}
}

func TestClientAnchorBlockHeightRidesTheEstablishment(t *testing.T) {
	client, nodes := fleet(t, 1, 1, 3)
	agreeOnHead(nodes) // head fixture: number 0x10, hash 0xabc
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	height, _, err := client.AnchorBlockHeight(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if height != 16 {
		t.Fatalf("expected height 16 from the corroborated reference, got %d", height)
	}
	// Cross-call cache is disabled by the T03 migration rule.
	callsBefore := 0
	for _, node := range nodes {
		callsBefore += len(node.Calls())
	}
	if _, _, err := client.AnchorBlockHeight(ctx); err != nil {
		t.Fatal(err)
	}
	callsAfter := 0
	for _, node := range nodes {
		callsAfter += len(node.Calls())
	}
	if callsAfter <= callsBefore {
		t.Fatalf("expected a fresh establishment after cache migration: before=%d after=%d", callsBefore, callsAfter)
	}
}

func TestClientResolvesNewMethods(t *testing.T) {
	client, nodes := fleet(t, 1, 0, 3)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	t.Run("eth_blockNumber common reference projection", func(t *testing.T) {
		for _, node := range nodes {
			node.Return("eth_blockNumber", "0xffff")
		}
		d, err := callDecision(client.Call(ctx, "eth_blockNumber"))
		if err != nil || d.Status != rpc.Corroborated || string(d.Value) != `"0x10"` || d.Reference == nil || d.Reference.Height != 16 {
			t.Fatalf("projection=%+v err=%v", d, err)
		}
	})

	t.Run("eth_blobBaseFee lower median", func(t *testing.T) {
		nodes[0].Return("eth_blobBaseFee", "0x1")
		nodes[1].Return("eth_blobBaseFee", "0x3")
		nodes[2].Return("eth_blobBaseFee", "0x2")

		fee, _, err := client.BlobBaseFee(ctx)
		if err != nil {
			t.Fatalf("blobBaseFee failed: %v", err)
		}
		d, _ := callDecision(client.Call(ctx, methods.MethodBlobBaseFee))
		if d.Status != rpc.Selected {
			t.Fatalf("status = %v, want Selected", d.Status)
		}
		if fee.Int64() != 2 {
			t.Fatalf("fee = %d, want 2", fee.Int64())
		}
	})

	t.Run("eth_createAccessList anchored corroboration", func(t *testing.T) {
		head := referenceHeader(1, 0)
		// All nodes answer head block for anchoring
		for _, n := range nodes {
			n.Return("eth_getBlockByNumber", head)
			n.Return("eth_createAccessList", map[string]any{
				"accessList": []map[string]any{
					{
						"address":     "0x0000000000000000000000000000000000000001",
						"storageKeys": []string{"0x0000000000000000000000000000000000000000000000000000000000000001"},
					},
				},
				"gasUsed": "0x5208",
			})
		}

		res, _, err := client.CreateAccessList(ctx, map[string]any{"to": "0x0000000000000000000000000000000000000001"}, "latest")
		if err != nil {
			t.Fatalf("createAccessList failed: %v", err)
		}
		d, _ := callDecision(client.Call(ctx, methods.MethodCreateAccessList, map[string]any{"to": "0x0000000000000000000000000000000000000001"}, "latest"))
		if d.Status != rpc.Corroborated {
			t.Fatalf("status = %v, want Corroborated", d.Status)
		}
		if res.GasUsed == nil || *res.GasUsed != "0x5208" {
			t.Fatalf("gasUsed = %d, want %d", res.GasUsed, 0x5208)
		}
		if res.AccessList == nil || len(*res.AccessList) != 1 {
			t.Fatalf("accessList length = %d, want 1", len(*res.AccessList))
		}
	})
}
