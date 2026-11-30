package methods

import (
	"encoding/json"
	"testing"

	"github.com/codermaybe/ethguard/internal/rpcengine"
)

// Assembly consumes the method's resolver selection once. The compiled plan's
// collection, resolution, and agreement gate all use its executable capability.
func TestDeclaredResolverClassesMapToTheirValues(t *testing.T) {
	kinds := map[ResolverKind]bool{
		ResolverStrict:     true,
		ResolverCallRevert: true,
		ResolverMedian:     false,
		ResolverLocal:      false,
	}
	for _, spec := range Specs() {
		plan, err := CompilePlan(spec)
		if err != nil {
			t.Fatalf("%s: compile plan: %v", spec.Method, err)
		}
		want, declared := kinds[spec.Resolver]
		if !declared {
			t.Fatalf("%s: unknown resolver selection %q", spec.Method, spec.Resolver)
		}
		if plan.Corroborating() != want {
			t.Fatalf("%s: selection %q corroborates=%v, want %v", spec.Method, spec.Resolver, plan.Corroborating(), want)
		}
	}
}

func TestReadPlanUsesExecutableCorroborationCapability(t *testing.T) {
	normalize := func(json.RawMessage) (string, error) { return "", nil }
	for _, tc := range []struct {
		name string
		plan rpcengine.ReadPlan
		want bool
	}{
		{"strict", rpcengine.ReadPlan{Resolver: rpcengine.Strict(normalize)}, true},
		{"call-revert", rpcengine.ReadPlan{Resolver: rpcengine.NewCallRevertResolver(normalize)}, true},
		{"median", rpcengine.ReadPlan{Resolver: rpcengine.Median(normalize)}, false},
		{"local", rpcengine.ReadPlan{Resolver: rpcengine.Local(normalize)}, false},
		{"forwarded", rpcengine.ReadPlan{Resolver: rpcengine.ForwardResolver{}}, false},
		{"canonical", rpcengine.ReadPlan{Canonical: &rpcengine.CanonicalRead{Resolver: rpcengine.CanonicalStrict(rpcengine.RuleCompareMethodSpecific)}}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.plan.Corroborating(); got != tc.want {
				t.Fatalf("corroborates=%v, want %v", got, tc.want)
			}
		})
	}
}
