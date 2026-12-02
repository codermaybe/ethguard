package methods

import (
	"encoding/json"
	"testing"

	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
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
		plan adjudication.ReadPlan
		want bool
	}{
		{"strict", adjudication.ReadPlan{Resolver: adjudication.Strict(normalize)}, true},
		{"call-revert", adjudication.ReadPlan{Resolver: adjudication.NewCallRevertResolver(normalize)}, true},
		{"median", adjudication.ReadPlan{Resolver: adjudication.Median(normalize)}, false},
		{"local", adjudication.ReadPlan{Resolver: adjudication.Local(normalize)}, false},
		{"forwarded", adjudication.ReadPlan{Resolver: adjudication.ForwardResolver{}}, false},
		{"canonical", adjudication.ReadPlan{Canonical: &adjudication.CanonicalRead{Resolver: adjudication.CanonicalStrict(adjudication.RuleCompareMethodSpecific)}}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.plan.Corroborating(); got != tc.want {
				t.Fatalf("corroborates=%v, want %v", got, tc.want)
			}
		})
	}
}
