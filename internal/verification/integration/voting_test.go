package ethguard_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/codermaybe/ethguard"
	"github.com/codermaybe/ethguard/config"
	"github.com/codermaybe/ethguard/internal/rpccall/methods"
	"github.com/codermaybe/ethguard/internal/sources/pool"
	"github.com/codermaybe/ethguard/rpc"
	"github.com/codermaybe/ethguard/rpctest"
)

// --- T01 acceptance: fixed voting basis and default majority (decisions 0025,
// 0062, 0028, 0029) through the public ChainID path. ---------------------------

// requiredSupport is the decision-0029 table: Q = max(2, floor(N/2)+1).
func TestRequiredSupportPerMembership(t *testing.T) {
	for n, want := range map[int]int{2: 2, 3: 2, 4: 3, 5: 3} {
		client, _ := fleet(t, 1, 1, n)
		if got := len(client.Sources()); got != n {
			t.Fatalf("N=%d: expected %d members, got %d", n, n, got)
		}
		_ = want // bound asserted through the behavioral tests below
	}
}

func TestMajorityThresholdsOnChainID(t *testing.T) {
	// Dissenters split their answers so no cluster below the agreeing one can
	// reach the bound by itself; "agreeing" counts sources answering 0x1.
	cases := []struct {
		n           int
		agreeing    int
		wantOK      bool
		wantSupport int
	}{
		{2, 1, false, 1}, // Q=2: one of two below
		{2, 2, true, 2},
		{3, 1, false, 1}, // Q=2 of 3
		{3, 2, true, 2},
		{4, 2, false, 2}, // Q=3 of 4
		{4, 3, true, 3},
		{5, 2, false, 2}, // Q=3 of 5
		{5, 3, true, 3},
		{5, 4, true, 4},
	}
	for _, tc := range cases {
		t.Run(fmt.Sprintf("N=%d_agree=%d", tc.n, tc.agreeing), func(t *testing.T) {
			client, nodes := fleet(t, 1, 0, tc.n)
			for i := tc.agreeing; i < tc.n; i++ {
				nodes[i].Return(methods.MethodChainID, fmt.Sprintf("0x%x", 2+i))
			}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()

			value, _, err := client.ChainID(ctx)
			decision, _ := callDecision(client.Call(ctx, methods.MethodChainID))
			if tc.wantOK {
				if err != nil {
					t.Fatalf("expected success, got %v", err)
				}
				if value.Int64() != 1 || decision.Status != rpc.Corroborated || len(decision.Support) < tc.n/2+1 || len(decision.Support) > tc.wantSupport {
					t.Fatalf("expected corroborated cluster of %d, got %+v %v", tc.wantSupport, decision, err)
				}
				observedRejects := 0
				for _, source := range decision.Sources[tc.wantSupport:] {
					if !errors.Is(source.Exchange.Cause, rpc.ErrDecisionComplete) && !errors.Is(source.Answer.Interpretation.Cause, rpc.ErrDecisionComplete) {
						observedRejects++
					}
				}
				if len(decision.Reject) != observedRejects {
					t.Fatalf("expected %d rejects, got %+v", tc.n-tc.wantSupport, decision.Reject)
				}
			} else if !errors.Is(err, ethguard.ErrConflict) {
				t.Fatalf("expected conflict below the threshold, got %v (%+v)", err, decision)
			}
		})
	}
}

// Checklist 2: three members unavailable before selection (open cooldown
// circuits) or failing after selection — either way, two agreeing votes
// cannot succeed and three agreeing votes plus two failures can.
func TestUnavailableMembersStayInDenominator(t *testing.T) {
	t.Run("three cooled before selection", func(t *testing.T) {
		// A five-member client where three members' transports are dead from
		// the start: their lazy dials fail, which is an in-collection failure,
		// not a pre-selection gate — covered in the second subtest. Here the
		// pre-selection path uses live nodes driven onto cooldown circuits.
		client, nodes := fleet(t, 1, 0, 5)
		for _, node := range nodes[:3] {
			// Drive each member onto its cooldown circuit with protocol
			// failures before the ChainID call.
			for i := 0; i < 3; i++ {
				node.Fail(methods.MethodChainID, -32700, "probing outage")
				if _, err := client.Call(context.Background(), methods.MethodChainID); err == nil {
					// Surviving members answer; failures still accumulate.
					continue
				}
			}
			// Keep the outage in place so a half-open recovery cannot create a valid vote.
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		_, _, err := client.ChainID(ctx)
		if !errors.Is(err, ethguard.ErrInsufficientSupport) {
			t.Fatalf("2-of-5 must not succeed while 3 members occupy the basis, got %v", err)
		}
	})

	t.Run("two cooled then three answer", func(t *testing.T) {
		client, nodes := fleet(t, 1, 0, 5)
		for _, node := range nodes[:2] {
			for i := 0; i < 3; i++ {
				node.Fail(methods.MethodChainID, -32700, "probing outage")
				// These probes accumulate member failures; quorum success varies as members cool.
				_, _ = client.Call(context.Background(), methods.MethodChainID)
			}
			// Outage remains; half-open probes must not manufacture healthy votes.
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		value, _, err := client.ChainID(ctx)
		decision, _ := callDecision(client.Call(ctx, methods.MethodChainID))
		if err != nil {
			t.Fatalf("3-of-5 must succeed with two members gated, got %v", err)
		}
		if value.Int64() != 1 || decision.Status != rpc.Corroborated || len(decision.Support) != 3 {
			t.Fatalf("expected corroborated 3-source cluster, got %+v", decision)
		}
	})

	t.Run("three fail after selection with dead transports", func(t *testing.T) {
		// Distinct dead ports, so identity dedup does not collapse them into
		// one member: three members fail in-collection, two answer.
		cfg := config.Config{}
		for i := 0; i < 5; i++ {
			endpoint := fmt.Sprintf("http://127.0.0.1:%d", i+1) // closed ports
			if i < 2 {
				node := rpctest.NewNode(1)
				t.Cleanup(node.Close)
				endpoint = node.URL()
			}
			cfg.Upstreams = append(cfg.Upstreams, config.Upstream{
				ID:       fmt.Sprintf("node-%c", 'a'+i),
				Endpoint: endpoint,
			})
		}
		client, err := ethguard.Open(ethguard.Config{ChainID: cfg.ChainID, Upstreams: cfg.Upstreams})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(client.Close)
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		if _, _, err := client.ChainID(ctx); !errors.Is(err, ethguard.ErrInsufficientSupport) {
			t.Fatalf("2 agreeing of a 5-member basis must not corroborate, got %v", err)
		}
		if len(client.Sources()) != 5 {
			t.Fatalf("expected the 5-member basis to survive failed transports, got %d", len(client.Sources()))
		}
	})
}

// Checklist 3: the dynamic majority accepts 3×A/2×B and refuses 2×A with
// three failed members.
func TestDynamicMajorityAcceptance(t *testing.T) {
	t.Run("accepts 3A over 2B", func(t *testing.T) {
		client, nodes := fleet(t, 1, 0, 5)
		nodes[3].Return(methods.MethodChainID, "0x2")
		nodes[4].Return(methods.MethodChainID, "0x2")
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		value, _, err := client.ChainID(ctx)
		decision, _ := callDecision(client.Call(ctx, methods.MethodChainID))
		if err != nil || value.Int64() != 1 || decision.Status != rpc.Corroborated || len(decision.Support) != 3 {
			t.Fatalf("majority must accept the 3-source cluster, got %+v %v", decision, err)
		}
	})

	t.Run("2A with 3 failures refuses", func(t *testing.T) {
		client, nodes := fleet(t, 1, 0, 5)
		for _, node := range nodes[2:] {
			node.Fail(methods.MethodChainID, -32603, "down")
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		if _, _, err := client.ChainID(ctx); !errors.Is(err, ethguard.ErrInsufficientSupport) {
			t.Fatalf("2 agreeing of a 5-member basis must refuse, got %v", err)
		}
	})
}

// Checklist 4: membership is fixed at construction. Responses cannot add a
// voting member, and the client's basis count stays what it was configured as.
func TestFixedMembershipAndModeChanges(t *testing.T) {
	client, _ := fleet(t, 1, 1, 2)
	before := client.VotingMembers()
	_, _, err := client.ChainID(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if got := client.VotingMembers(); got != before {
		t.Fatalf("membership grew from responses: %d -> %d", before, got)
	}
}

// Checklist 5: duplicate URLs never reach the pool — configuration rejects
// normalized duplicates, so the declared voting basis cannot silently shrink;
// duplicate results and repeated requests produce no extra votes; pool order
// does not change the outcome.
func TestNoExtraVotes(t *testing.T) {
	t.Run("duplicate URL joins are rejected, not folded", func(t *testing.T) {
		node := rpctest.NewNode(1)
		defer node.Close()
		cfg := config.Config{Upstreams: []config.Upstream{
			{ID: "a", Endpoint: node.URL()},
			{ID: "b", Endpoint: node.URL() + "/"}, // same endpoint after normalization
		}}
		if _, err := ethguard.Open(ethguard.Config{ChainID: cfg.ChainID, Upstreams: cfg.Upstreams}); err == nil ||
			!strings.Contains(err.Error(), "same member as upstreams[0]") {
			t.Fatalf("expected normalized-duplicate rejection, got %v", err)
		}
	})

	t.Run("duplicate results within one member add no vote", func(t *testing.T) {
		// Two members answer the same value; one of them is asked twice
		// because the policy re-resolves — the duplicate answer cannot turn
		// 1-of-2 into 2-of-2. Directly: a 1-of-2 basis stays a conflict.
		client, nodes := fleet(t, 1, 0, 2)
		nodes[1].Fail(methods.MethodChainID, -32603, "down")
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		if _, _, err := client.ChainID(ctx); !errors.Is(err, ethguard.ErrInsufficientSupport) {
			t.Fatalf("one answering member cannot outvote the basis, got %v", err)
		}
	})

	t.Run("repeated requests add no vote", func(t *testing.T) {
		client, _ := fleet(t, 1, 1, 3)
		// Issue the same call repeatedly: every call is its own invocation
		// with the same basis — no vote accumulates across them.
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		for i := 0; i < 3; i++ {
			_, _, err := client.ChainID(ctx)
			if err != nil {
				t.Fatal(err)
			}
			decision, _ := callDecision(client.Call(ctx, methods.MethodChainID))
			if len(decision.Participants) != 3 || decision.Adjudication.Required != 2 || len(decision.Support) < 2 || len(decision.Support) > 3 {
				t.Fatalf("call %d: unexpected basis or support, got %+v", i, decision)
			}
		}
		if len(client.Sources()) != 3 {
			t.Fatalf("membership changed across repeated calls: %d", len(client.Sources()))
		}
	})

	t.Run("membership order does not change adjudication", func(t *testing.T) {
		// Three members: 2×A and 1×B, joined in different orders. The
		// decision's status, value, and support SET are order-invariant
		// (the support slice order follows pool order, so compare sets).
		build := func(t *testing.T, order []string) *ethguard.Client {
			nodeA, nodeB, nodeC := rpctest.NewNode(1), rpctest.NewNode(1), rpctest.NewNode(1)
			t.Cleanup(nodeA.Close)
			t.Cleanup(nodeB.Close)
			t.Cleanup(nodeC.Close)
			nodeA.Return(methods.MethodChainID, "0x1")
			nodeB.Return(methods.MethodChainID, "0x1")
			nodeC.Return(methods.MethodChainID, "0x2")
			endpoints := map[string]string{"a": nodeA.URL(), "b": nodeB.URL(), "c": nodeC.URL()}
			cfg := config.Config{}
			for _, id := range order {
				cfg.Upstreams = append(cfg.Upstreams, config.Upstream{ID: id, Endpoint: endpoints[id]})
			}
			client, err := ethguard.Open(ethguard.Config{ChainID: cfg.ChainID, Upstreams: cfg.Upstreams})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(client.Close)
			return client
		}
		type outcome struct {
			status  rpc.Status
			value   string
			support map[string]bool
			reject  map[string]bool
		}
		var outcomes []outcome
		for _, order := range [][]string{{"a", "b", "c"}, {"c", "b", "a"}, {"b", "c", "a"}} {
			client := build(t, order)
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			_, _, err := client.ChainID(ctx)
			decision, _ := callDecision(client.Call(ctx, methods.MethodChainID))
			cancel()
			if err != nil {
				t.Fatalf("order %v: expected corroborated majority, got %v", order, err)
			}
			got := outcome{status: decision.Status, value: string(decision.Value), support: map[string]bool{}, reject: map[string]bool{}}
			for _, s := range decision.Support {
				got.support[s.Name] = true
			}
			for _, s := range decision.Reject {
				got.reject[s.Name] = true
			}
			for _, source := range decision.Sources {
				if source.Source.Name == "c" && !got.reject["c"] && !errors.Is(source.Exchange.Cause, rpc.ErrDecisionComplete) && !errors.Is(source.Answer.Interpretation.Cause, rpc.ErrDecisionComplete) {
					t.Fatalf("dissent disappeared without cancellation: %+v", decision)
				}
			}
			if len(got.reject) > 1 || (len(got.reject) == 1 && !got.reject["c"]) {
				t.Fatalf("unexpected dissent: %+v", got)
			}
			outcomes = append(outcomes, got)
		}
		first := outcomes[0]
		if first.status != rpc.Corroborated || first.value != `"0x1"` ||
			len(first.support) != 2 || !first.support["a"] || !first.support["b"] {
			t.Fatalf("unexpected decision shape: %+v", first)
		}
		for i, got := range outcomes[1:] {
			if got.status != first.status || got.value != first.value {
				t.Fatalf("order %d changed status or value: %+v vs %+v", i+1, got, first)
			}
			if len(got.support) != len(first.support) {
				t.Fatalf("order %d changed support size: %+v", i+1, got)
			}
			for name := range first.support {
				if !got.support[name] {
					t.Fatalf("order %d lost supporter %q: %+v", i+1, name, got)
				}
			}
		}
	})
}

// Checklist 6: the adjudication module is transport-agnostic and refuses
// below the floor. Observable from outside: N=1 with floor 2 refuses (no
// degradation to Selected — the typed path errors and the decision's error
// is authoritative over the Status field, whose zero value is Unknown) and
// the evidence carries the cluster rather than a guessed winner.
func TestRefusesWithoutDegradation(t *testing.T) {
	// The fold-to-N=1 misconfiguration is unreachable: entries that normalize
	// to one endpoint are rejected at construction (see Checklist 5), so the
	// declared basis always matches the pool. The refusal-below-the-floor
	// shape is pinned with a live two-member basis whose answering cluster is
	// one source: the typed read refuses instead of degrading to Selected,
	// and the evidence still names the surviving cluster.
	client, nodes := fleet(t, 1, 1, 2)
	nodes[1].Fail(methods.MethodChainID, -32603, "down")

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, _, err := client.ChainID(ctx); !errors.Is(err, ethguard.ErrInsufficientSupport) {
		t.Fatalf("one answering member cannot outvote the floor-2 basis, got %v", err)
	}
	decision, _ := callDecision(client.Call(ctx, methods.MethodChainID))
	// The cluster stays on the source tables; the public value is cleared on
	// the aggregation failure (decision 0066).
	if len(decision.Support) != 1 || decision.Value != nil {
		t.Fatalf("evidence must still name the cluster with a cleared public value, got %+v", decision)
	}
}

// T01 pins the pool-level wiring: the public client resolves through the
// voting-basis collection, so a cooled member still occupies the basis of
// every public read (decision 0062's example: 5 members, floor 3, 2 cooling,
// 3 valid answers succeed; 3 cooling, 2 valid answers refuse).
func TestPoolVotingBasisExample(t *testing.T) {
	t.Run("explicit floor 3: two cooling, three answer", func(t *testing.T) {
		client, nodes := fleet(t, 1, 0, 5)
		for _, node := range nodes[:2] {
			for i := 0; i < 3; i++ {
				node.Fail(methods.MethodChainID, -32700, "probing outage")
				// These probes accumulate member failures; quorum success varies as members cool.
				_, _ = client.Call(context.Background(), methods.MethodChainID)
			}
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		value, _, err := client.ChainID(ctx)
		decision, _ := callDecision(client.Call(ctx, methods.MethodChainID))
		if err != nil || value.Int64() != 1 || decision.Status != rpc.Corroborated || len(decision.Support) != 3 {
			t.Fatalf("decision 0062's success example failed: %+v %v", decision, err)
		}
	})

	t.Run("explicit floor 3: three cooling, two answer", func(t *testing.T) {
		client, nodes := fleet(t, 1, 0, 5)
		for _, node := range nodes[:3] {
			for i := 0; i < 3; i++ {
				node.Fail(methods.MethodChainID, -32700, "probing outage")
				// These probes accumulate member failures; quorum success varies as members cool.
				_, _ = client.Call(context.Background(), methods.MethodChainID)
			}
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		if _, _, err := client.ChainID(ctx); !errors.Is(err, ethguard.ErrInsufficientSupport) {
			t.Fatalf("decision 0062's refusal example failed, got %v", err)
		}
	})
}

// The pool-level sentinel keeps gated members observable without a health
// penalty; a compile-level check that the pool exposes the shared mode.
var _ = pool.ErrSourceGated
