package methods

import (
	"encoding/json"
	"testing"

	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/internal/verification/testkit/adjudicationfixture"
)

// Assembly consumes the method's resolver selection once. The compiled plan's
// collection, resolution, and agreement gate all use its executable capability.
func TestDeclaredResolverClassesMapToTheirValues(t *testing.T) {
	kinds := map[string]bool{
		adjudication.RuleResolverStrict:     true,
		adjudication.RuleResolverCallRevert: true,
		adjudication.RuleResolverMedian:     false,
		adjudication.RuleResolverLocal:      false,
	}
	for _, spec := range Specs() {
		plan, err := CompilePlan(spec)
		if err != nil {
			t.Fatalf("%s: compile plan: %v", spec.Method, err)
		}
		want, declared := kinds[spec.Engine.MethodRule().Resolver]
		if !declared {
			t.Fatalf("%s: unknown resolver selection %q", spec.Method, spec.Engine.MethodRule().Resolver)
		}
		if plan.Corroborating() != want {
			t.Fatalf("%s: selection %q corroborates=%v, want %v", spec.Method, spec.Engine.MethodRule().Resolver, plan.Corroborating(), want)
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
		{"strict", adjudication.ReadPlan{Engine: adjudicationfixture.Strict(normalize)}, true},
		{"call-revert", adjudication.ReadPlan{Engine: adjudication.NewCheckedCallEngine(nil)}, true},
		{"median", adjudication.ReadPlan{Engine: adjudicationfixture.Median(normalize)}, false},
		{"local", adjudication.ReadPlan{Engine: adjudicationfixture.Local(normalize)}, false},
		{"forwarded", adjudication.ReadPlan{Engine: adjudication.ForwardEngine()}, false},
		{"canonical", adjudication.ReadPlan{Engine: adjudication.NewCanonicalEngine(nil, adjudication.RuleCompareMethodSpecific)}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.plan.Corroborating(); got != tc.want {
				t.Fatalf("corroborates=%v, want %v", got, tc.want)
			}
		})
	}
}
