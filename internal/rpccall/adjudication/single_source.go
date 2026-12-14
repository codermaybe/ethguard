package adjudication

import "github.com/codermaybe/ethguard/rpc"

// localFunc binds a checked processor to upstream-local resolution for results that
// describe one provider's own state (peer tables, sync progress): there is
// no fleet truth to agree on, so the first healthy source's answer stands —
// deterministically in pool order — labelled Selected at best, never
// Corroborated.
//
// Honesty notes: Support names only the consulted source; local answers are
// not comparable, so no cluster semantics apply. The caller inherits the
// trust of whichever source answered first — health gates keep failing
// sources out, but a live liar's local view cannot be cross-checked by
// definition. Consumers needing conservatism over local state should consult
// several sources themselves or wait for a derivation strategy.
type localFunc struct {
	canonical   bool
	compareKind string
	checked     CheckedProcessor
}

// MethodRule reports local resolution and the coarse comparison-key class
// supplied at construction. It does not participate in request handling.
func (f localFunc) MethodRule() MethodRule {
	return MethodRule{Resolver: RuleResolverLocal, CompareKind: f.compareKind, Result: resultRule(f.canonical)}
}

// localRefusal protects the first-usable selection using only a visited source's
// actual facts. Later sources are not normalized or encoded for this query.
func localRefusal(source rpc.SourceSummary) (rpc.DecisionReason, error) {
	resource, internal := sourceLocalRefusal(source)
	if internal != nil {
		return rpc.ReasonInternalFailure, internal
	}
	if resource != nil {
		return rpc.ReasonResourceLimit, resource
	}
	return rpc.ReasonUnassessed, nil
}
