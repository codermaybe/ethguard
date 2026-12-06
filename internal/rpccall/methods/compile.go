package methods

import (
	"fmt"

	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
)

// assembleResolver assembles the raw value domain for CompilePlan. Methods
// with a canonical processor cannot expose this execution route.
func assembleResolver(spec MethodSpec, opts []adjudication.StrictOption) (adjudication.Resolver, error) {
	if spec.ProcessCanonical != nil {
		return nil, fmt.Errorf("methods: %s uses canonical execution", spec.Method)
	}
	switch spec.Resolver {
	case ResolverStrict, ResolverCallRevert:
		opts = append([]adjudication.StrictOption{adjudication.WithRuleCompareKind(spec.CompareKind)}, opts...)
		switch spec.KeySource {
		case adjudication.RuleKeyCanonicalBytes:
			opts = append([]adjudication.StrictOption{adjudication.WithCanonicalValue(spec.Encode)}, opts...)
		case adjudication.RuleKeyNormalizer:
			if spec.Encode != nil {
				opts = append([]adjudication.StrictOption{adjudication.WithCanonicalObject(spec.Encode)}, opts...)
			}
		}
		if spec.ProcessChecked != nil {
			opts = append(opts, adjudication.WithCheckedProcessing(spec.ProcessChecked))
		}
	}

	switch spec.Resolver {
	case ResolverStrict:
		return adjudication.Strict(spec.Normalize, opts...), nil
	case ResolverMedian:
		// The median resolver pins its comparison-key class internally; the
		// spec's declaration is informational and must agree.
		if spec.CompareKind != "" && spec.CompareKind != adjudication.RuleCompareQuantity {
			return nil, fmt.Errorf("methods: median resolver %s declares compare kind %q, want %q",
				spec.Method, spec.CompareKind, adjudication.RuleCompareQuantity)
		}
		medianOpts := []adjudication.MedianOption{}
		if spec.Encode != nil {
			medianOpts = append(medianOpts, adjudication.WithMedianCanonical(spec.Encode))
		}
		if spec.ProcessChecked != nil {
			medianOpts = append(medianOpts, adjudication.WithMedianCheckedProcessing(spec.ProcessChecked))
		}
		return adjudication.Median(spec.Normalize, medianOpts...), nil
	case ResolverLocal:
		localOpts := []adjudication.LocalOption{adjudication.WithLocalRuleCompareKind(spec.CompareKind)}
		if spec.Encode != nil {
			localOpts = append(localOpts, adjudication.WithLocalCanonical(spec.Encode))
		}
		if spec.ProcessChecked != nil {
			localOpts = append(localOpts, adjudication.WithLocalCheckedProcessing(spec.ProcessChecked))
		}
		return adjudication.Local(spec.Normalize, localOpts...), nil
	case ResolverCallRevert:
		// The controlled escape hatch: the call-revert resolver's value
		// domain (error bodies in, canonical success encoding) is the
		// escape's own identity, fixed here and pinned by the call-revert
		// tests — not spec fields.
		inner := append([]adjudication.StrictOption{adjudication.WithRPCErrorBodies(), adjudication.WithCanonicalValue(encodeCallSuccess)}, opts...)
		return adjudication.NewCallRevertResolver(normalizeCallOutcome, inner...), nil
	default:
		return nil, fmt.Errorf("methods: unknown resolver kind %q for %s", spec.Resolver, spec.Method)
	}
}

// CompilePlan assembles one MethodSpec into the explicit execution plan a
// registry drives through the fixed phase pipeline.
//
// The plan carries the assembled resolver, reference shape, pending handling,
// hooks, and projector binding, with no network callback: reference data arrives
// as established evidence at execution time, and the admission caller is a
// runtime dependency. The resolver owns adjudication; Normalize remains a
// separate capability. The plan owns preparation, admission, reference, and
// pending declarations.
//
// Compilation rejects an impossible declaration before it can register:
// a missing comparison key, an unknown resolver class, an illegal
// reference or pending shape, and a declared key source that contradicts
// the resolver's own are all composition errors, not runtime surprises.
func CompilePlan(spec MethodSpec) (adjudication.ReadPlan, error) {
	if err := validatePlanComposition(spec); err != nil {
		return adjudication.ReadPlan{}, err
	}
	plan := adjudication.ReadPlan{
		ProjectReference: spec.ProjectReference,
		Method:           spec.Method,
		Workload:         spec.Workload,
		RequestFacts:     spec.RequestFacts,
		PrepareBounded:   spec.PrepareBounded,
		Read:             spec.Read,
		Bind:             spec.Bind,
		Normalize:        spec.Normalize,
		Reference:        spec.Reference,
		Pending:          spec.Pending,
		Prepare:          spec.Prepare,
	}
	if spec.ProcessCanonical != nil {
		plan.Canonical = &adjudication.CanonicalRead{Process: spec.ProcessCanonical, Resolver: adjudication.CanonicalStrict(spec.CompareKind)}
	} else {
		resolver, err := assembleResolver(spec, nil)
		if err != nil {
			return adjudication.ReadPlan{}, err
		}
		plan.Resolver = resolver
	}
	// The declared pending rejection executes locally only when the method
	// does not own its rejection in the validate hook; otherwise the
	// declaration contributes the rule column alone.
	if spec.Pending.Mode == PendingRefuse && spec.Prepare == nil {
		plan.PendingReject = adjudication.PendingRejectAt(spec.Pending.Pos, spec.Method)
	}
	if err := validatePlanBindings(plan, spec); err != nil {
		return adjudication.ReadPlan{}, err
	}
	return plan, nil
}
