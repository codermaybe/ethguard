package ethguard_test

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/codermaybe/ethguard"
	"github.com/codermaybe/ethguard/config"
	"github.com/codermaybe/ethguard/rpc"
	"github.com/codermaybe/ethguard/rpctest"
)

// dialFleet spins up count scripted nodes and dials them the way an
// application would — through the endpoint-list entries, not a hand-built
// Config.
func dialFleet(t *testing.T, count int) (*ethguard.Client, []*rpctest.Node) {
	t.Helper()
	urls := make([]string, 0, count)
	nodes := make([]*rpctest.Node, 0, count)
	for range count {
		node := rpctest.NewNode(1)
		t.Cleanup(node.Close)
		nodes = append(nodes, node)
		urls = append(urls, node.URL())
	}
	client, err := ethguard.Dial(urls...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(client.Close)
	return client, nodes
}

func TestDialRequiresDistinctEndpoints(t *testing.T) {
	client, err := ethguard.Dial("https://a.example")
	if err != nil {
		t.Fatalf("single endpoint: %v", err)
	}
	t.Cleanup(client.Close)
	if client.Mode() != rpc.CorroborationForwarded {
		t.Fatalf("single mode = %v", client.Mode())
	}
	if _, err := ethguard.Dial(); err == nil || !strings.Contains(err.Error(), "at least one upstream") {
		t.Fatalf("empty dial must fail, got %v", err)
	}
	_, err = ethguard.Dial("https://a.example", "https://a.example")
	if err == nil || !strings.Contains(err.Error(), "duplicates an earlier entry") {
		t.Fatalf("duplicate endpoints must fail, got %v", err)
	}
}

func TestDialRejectsUnsupportedSchemeWithFixHint(t *testing.T) {
	_, err := ethguard.Dial("ftp://a.example", "https://b.example")
	if err == nil {
		t.Fatal("expected scheme rejection")
	}
	for _, want := range []string{"upstreams[0]", `"ftp"`, "use http, https, ws, or wss"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("error must carry field path, index, and fix hint; missing %q in %v", want, err)
		}
	}
}

func TestDialBuildsCorroboratedClient(t *testing.T) {
	client, _ := dialFleet(t, 3)
	if client.Mode() != rpc.CorroborationMajority {
		t.Fatalf("mode = %v, want majority from the default configuration", client.Mode())
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	id, _, err := client.ChainID(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if id.Int64() != 1 {
		t.Fatalf("chain id = %v, want 1", id)
	}
}

func TestDialDoesNotImplicitlyPinChainID(t *testing.T) {
	// The dial path never sets ChainID: the derived config's zero value must
	// reach composition, so a fleet on any chain answers without a mismatch.
	urls := []string{resourceUnavailableURL(t), "https://b.example"}
	cfg, err := config.FromEndpoints(urls...)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.ChainID != 0 {
		t.Fatalf("FromEndpoints set chain_id = %d; dial must not pin a chain implicitly", cfg.ChainID)
	}
}

func TestDialSingleSourceIsForwardedMode(t *testing.T) {
	node := rpctest.NewNode(1)
	t.Cleanup(node.Close)
	client, err := ethguard.Dial(node.URL())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(client.Close)
	if client.Mode() != rpc.CorroborationForwarded {
		t.Fatalf("mode = %v, want forwarded", client.Mode())
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	id, _, err := client.ChainID(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if id.Int64() != 1 {
		t.Fatalf("chain id = %v, want 1", id)
	}
}

// TestDialConstructionIsLazy pins the construction contract: no endpoint is
// contacted while building, so unreachable endpoints still yield a usable
// Client object (its first call will classify the failure).
func TestDialConstructionIsLazy(t *testing.T) {
	client, err := ethguard.Dial("http://127.0.0.1:1", "http://127.0.0.1:2")
	if err != nil {
		t.Fatalf("lazy construction must not dial: %v", err)
	}
	t.Cleanup(client.Close)
	if client.VotingMembers() != 2 {
		t.Fatalf("voting members = %d, want the two configured endpoints", client.VotingMembers())
	}
}

func TestDialContextRespectsCanceledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := ethguard.DialContext(ctx, "https://a.example", "https://b.example")
	if err == nil || !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled construction must fail with context.Canceled, got %v", err)
	}
}

func TestLoadFileSurfacesFileErrors(t *testing.T) {
	_, err := ethguard.LoadConfig(t.TempDir() + "/missing.yaml")
	if err == nil || !strings.Contains(err.Error(), "missing.yaml") {
		t.Fatalf("file-path errors must surface the path, got %v", err)
	}
}

// TestConfigPinsExplicitChainID exercises the
// configured chain identity in both directions.
func TestConfigPinsExplicitChainID(t *testing.T) {
	node := rpctest.NewNode(1)
	t.Cleanup(node.Close)

	// Runtime Config supplies the requested chain identity.
	cfg, err := config.FromEndpoints(node.URL())
	if err != nil {
		t.Fatal(err)
	}
	cfg.ChainID = 999
	client, err := ethguard.Open(ethguard.Config{ChainID: 1, Upstreams: cfg.Upstreams})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(client.Close)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if id, _, err := client.ChainID(ctx); err != nil || id.Int64() != 1 {
		t.Fatalf("Config.ChainID must apply, got id=%v err=%v", id, err)
	}

	// A mismatched configured chain identity rejects the source.
	cfg, err = config.FromEndpoints(node.URL())
	if err != nil {
		t.Fatal(err)
	}
	mismatched, err := ethguard.Open(ethguard.Config{ChainID: 999, Upstreams: cfg.Upstreams})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(mismatched.Close)
	if _, _, err := mismatched.ChainID(ctx); err == nil {
		t.Fatal("pinned foreign chain must fail the read")
	}
}

// resourceUnavailableURL returns a legal but uncontactable endpoint for
// config-only assertions.
func resourceUnavailableURL(t *testing.T) string {
	t.Helper()
	return "http://127.0.0.1:1"
}

// TestNewRejectsNormalizedDuplicateUpstreams is the composition backstop's
// pin: pool folds spelling variants of one endpoint into one member, so a
// hand-written or YAML configuration whose upstreams collapse must fail
// construction instead of silently shrinking the voting basis (decision 0065's
// declared-basis rule).
func TestNewRejectsNormalizedDuplicateUpstreams(t *testing.T) {
	cfg := config.Config{Upstreams: []config.Upstream{
		{ID: "a", Endpoint: "https://node.example"},
		{ID: "b", Endpoint: "https://node.example:443"},
	}}
	// New validates the config first, so the config layer's normalized-
	// duplicate error fires before composition sees the fold.
	_, err := ethguard.Open(ethguard.Config{ChainID: cfg.ChainID, Upstreams: cfg.Upstreams})
	if err == nil {
		t.Fatal("expected construction to reject the collapsed basis")
	}
	if !strings.Contains(err.Error(), "same member as upstreams[0]") {
		t.Fatalf("error must name the fold, got %v", err)
	}

	// The YAML path shares the same domain rule.
	path := t.TempDir() + "/dup.yaml"
	yaml := "upstreams:\n" +
		"  - id: a\n    endpoint: https://node.example\n" +
		"  - id: b\n    endpoint: HTTPS://NODE.EXAMPLE/\n"
	if err := os.WriteFile(path, []byte(yaml), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := ethguard.LoadConfig(path); err == nil || !strings.Contains(err.Error(), "same member as upstreams[0]") {
		t.Fatalf("LoadFile must reject normalized duplicates, got %v", err)
	}

	// Distinct spellings that address distinct listeners stay valid, and a
	// trailing slash on a single upstream does not fold against itself.
	okCfg, err := config.FromEndpoints("http://127.0.0.1:1", "http://127.0.0.1:2", "http://127.0.0.1:3/")
	if err != nil {
		t.Fatalf("distinct ports and a trailing slash must stay valid: %v", err)
	}
	client, err := ethguard.Open(ethguard.Config{ChainID: okCfg.ChainID, Upstreams: okCfg.Upstreams})
	if err != nil {
		t.Fatalf("construction failed: %v", err)
	}
	t.Cleanup(client.Close)
	if client.VotingMembers() != 3 {
		t.Fatalf("voting members = %d, want the three declared upstreams", client.VotingMembers())
	}
}

// TestOpenPassesOptions pins the option passthrough on the
// endpoint-list option entry: the chain pin rides the option, not the URL.
func TestOpenPassesOptions(t *testing.T) {
	node := rpctest.NewNode(1)
	t.Cleanup(node.Close)
	client, err := ethguard.Open(ethguard.Config{Endpoints: []string{node.URL()}, ChainID: 1})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(client.Close)
	if client.Mode() != rpc.CorroborationForwarded {
		t.Fatalf("mode = %v, want forwarded", client.Mode())
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if id, _, err := client.ChainID(ctx); err != nil || id.Int64() != 1 {
		t.Fatalf("Config.ChainID must apply through Open, got id=%v err=%v", id, err)
	}

	// A foreign pin still fails the read on the single source.
	mismatched, err := ethguard.Open(ethguard.Config{Endpoints: []string{node.URL()}, ChainID: 999})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(mismatched.Close)
	if _, _, err := mismatched.ChainID(ctx); err == nil {
		t.Fatal("pinned foreign chain must fail the read")
	}
}
