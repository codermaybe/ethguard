package runtime

import (
	"strings"
	"testing"

	"github.com/codermaybe/ethguard/config"
	"github.com/codermaybe/ethguard/internal/rpccall/methods"
	"github.com/codermaybe/ethguard/internal/sources/pool"
)

func TestBuildAssemblesRegisteredRuntime(t *testing.T) {
	p, err := pool.NewWithMembers(0, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Close)
	bundle, err := Build(Inputs{Pool: p})
	if err != nil {
		t.Fatal(err)
	}
	if bundle.aggregator == nil {
		t.Fatal("runtime bundle has no aggregator")
	}
	for _, method := range methods.RegisteredNames() {
		plan, ok := bundle.aggregator.Plan(method)
		if !ok || plan.Method != method || plan.ValidateExecution() != nil {
			t.Fatalf("runtime omitted the %s plan", method)
		}
	}
}

// TestComposeRejectsCollapsedBasis exercises the composition backstop
// directly: Compose normalizes its own inputs, so a caller that
// bypasses the public configuration entry points must still fail construction
// when spelling variants would collapse the declared membership denominator.
func TestComposeRejectsCollapsedBasis(t *testing.T) {
	input := Composition{
		Upstreams: []config.Upstream{
			{ID: "a", Endpoint: "https://node.example"},
			{ID: "b", Endpoint: "https://node.example:443"},
		},
	}
	_, err := Compose(input)
	if err == nil {
		t.Fatal("expected Compose to reject the collapsed basis")
	}
	if !strings.Contains(err.Error(), "upstreams[1]") || !strings.Contains(err.Error(), "same member as upstreams[0]") {
		t.Fatalf("normalization must name the duplicate, got %v", err)
	}
}
