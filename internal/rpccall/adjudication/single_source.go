package adjudication

import (
	"encoding/json"
	"errors"
	"fmt"

	"github.com/codermaybe/ethguard/rpc"
)

// Local binds a normalizer to upstream-local resolution for results that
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
func Local(normalize func(json.RawMessage) (string, error), opts ...LocalOption) Resolver {
	f := localFunc{normalize: normalize}
	for _, opt := range opts {
		opt(&f)
	}
	return f
}

// LocalOption carries introspection or a scalar encoder for a local policy.
// WithLocalRuleCompareKind is not read by Normalize or Resolve.
// WithLocalCanonical encodes only the source Resolve already selected.
type LocalOption func(*localFunc)

// WithLocalRuleCompareKind records the coarse comparison-key class for a
// local policy. It does not change which source is selected.
func WithLocalRuleCompareKind(kind string) LocalOption {
	return func(f *localFunc) { f.compareKind = kind }
}

// WithLocalCanonical encodes the one selected source. It does not change
// which source is selected and it does not raise Status to Corroborated.
func WithLocalCanonical(encode CanonicalEncoder) LocalOption {
	return func(f *localFunc) { f.encode = encode }
}

type localFunc struct {
	normalize   func(json.RawMessage) (string, error)
	compareKind string
	encode      CanonicalEncoder
}

// MethodRule reports local resolution and the coarse comparison-key class
// supplied at construction. It does not participate in request handling.
func (f localFunc) MethodRule() MethodRule {
	return MethodRule{Resolver: RuleResolverLocal, CompareKind: f.compareKind, Result: resultRule(f.encode)}
}

func (f localFunc) CanonicalValue(raw json.RawMessage) (json.RawMessage, error) {
	return encodeCanonicalValue(f.encode, raw)
}

func (f localFunc) Resolve(obs []rpc.Observation) (Outcome, error) {
	return resolveLocal(f.normalize, f, obs, false)
}

// ResolveLocalObservation resolves one observation set as a node-local
// pending observation (decision 0035): the first source with a normalizable
// answer stands with Selected status and its source as Support — unanimous
// agreement stays Selected, because agreement over pending state is
// coincidence of independent node views, not corroboration of a
// deterministic truth. No usable source fails Unknown with
// ErrNoValidResponse.
//
// The policy argument is the method's resolver value: normalization and the
// canonical encoder are the resolver's own, and the value domain includes
// structured RPC error bodies only when the resolver opted in. The plan
// selects this entry for its pending-local route.
func ResolveLocalObservation(normalize func(json.RawMessage) (string, error), policy Resolver, obs []rpc.Observation) (Outcome, error) {
	return resolveLocal(normalize, policy, obs, true)
}

func resolveLocal(normalize func(json.RawMessage) (string, error), policy Resolver, obs []rpc.Observation, pending bool) (Outcome, error) {
	includeProtocol := false
	if provider, ok := policy.(RPCErrorResolver); ok {
		includeProtocol = provider.IncludeRPCError()
	}
	verdicts := initialVerdicts(obs)
	decision := rpc.Decision{Adjudication: rpc.Adjudication{Basis: len(obs), Required: 1, Reason: rpc.ReasonNoCandidate}}
	for i, item := range obs {
		v := &verdicts[i]
		value, candidateErr := item.Response.Candidate(includeProtocol)
		if candidateErr != nil {
			if item.Response.CandidateErr(true) == nil {
				v.Kind, v.Method = rpc.VerdictUnusable, rpc.Interpretation{State: rpc.InterpretationExcluded, Cause: candidateErr}
			} else {
				unavailableVerdict(v, item.Response)
			}
			if reason, cause := localRefusal(SourceFacts(item)); cause != nil {
				decision.Adjudication.Reason = reason
				return completeOutcome(obs, decision, verdicts, cause)
			}
			continue
		}
		if call, ok := policy.(callRevertFunc); ok {
			// Calls must preserve the result/error distinction even on the local
			// pending route. Reuse admission, not just the comparison normalizer.
			answer, _, err := call.processCallValue(item, value)
			if err != nil {
				rejectVerdict(v, err)
				if reason, cause := localRefusal(v.Summary(item.Response)); cause != nil {
					decision.Adjudication.Reason = reason
					return completeOutcome(obs, decision, verdicts, cause)
				}
				continue
			}
			value = answer.value
		} else {
			if _, err := normalize(value); err != nil {
				rejectVerdict(v, err)
				if reason, cause := localRefusal(v.Summary(item.Response)); cause != nil {
					decision.Adjudication.Reason = reason
					return completeOutcome(obs, decision, verdicts, cause)
				}
				continue
			}
			if canonical, err := CanonicalOf(policy, value); err == nil {
				value = canonical
			} else if !errors.Is(err, rpc.ErrNotCanonicalScalar) {
				rejectVerdict(v, err)
				if reason, _ := localRefusal(v.Summary(item.Response)); reason != rpc.ReasonUnassessed {
					decision.Adjudication.Reason = reason
				}
				return completeOutcome(obs, decision, verdicts, fmt.Errorf("local encode: %w", err))
			}
		}
		v.Kind, v.Method = rpc.VerdictSupported, rpc.Interpretation{State: rpc.InterpretationValidated}
		decision.Status, decision.Value, decision.Support = rpc.Selected, value, []rpc.SourceRef{item.Source}
		decision.Adjudication.Reason = rpc.ReasonAccepted
		decision.Adjudication.Candidates = []rpc.CandidateGroup{{Sources: decision.Support}}
		if pending {
			decision.Provenance = append(json.RawMessage(nil), item.Evidence...)
		}
		return completeOutcome(obs, decision, verdicts, nil)
	}
	return completeOutcome(obs, decision, verdicts, noValidResponse("local", len(obs)))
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

// ForwardResolver returns the first successful observation without claiming any
// agreement between sources. It is the fallback for unknown methods.
type ForwardResolver struct{}

// SingleSource marks the policy as requiring ordered one-source forwarding.
func (ForwardResolver) SingleSource() bool { return true }

// IncludeRPCError preserves authoritative protocol answers in observations.
func (ForwardResolver) IncludeRPCError() bool { return true }

func (ForwardResolver) Normalize(value json.RawMessage) (string, error) { return string(value), nil }

func (ForwardResolver) Resolve(obs []rpc.Observation) (Outcome, error) {
	verdicts := initialVerdicts(obs)
	decision := rpc.Decision{Adjudication: rpc.Adjudication{Basis: len(obs), Required: 1, Reason: rpc.ReasonNoCandidate}}
	for i, item := range obs {
		if item.Response.CandidateErr(true) != nil {
			unavailableVerdict(&verdicts[i], item.Response)
			continue
		}
		verdicts[i].Kind, verdicts[i].Method = rpc.VerdictSupported, rpc.Interpretation{State: rpc.InterpretationValidated}
		decision.Support = []rpc.SourceRef{item.Source}
		decision.Status = rpc.Forwarded
		decision.Adjudication.Reason = rpc.ReasonAccepted
		decision.Adjudication.Candidates = []rpc.CandidateGroup{{Sources: decision.Support}}
		if item.Response.Answer.Kind == rpc.AnswerProtocolError {
			return completeOutcome(obs, decision, verdicts, item.Response.Answer.Cause)
		}
		decision.Status, decision.Value = rpc.Forwarded, item.Response.Answer.Result
		return completeOutcome(obs, decision, verdicts, nil)
	}
	return completeOutcome(obs, decision, verdicts, fmt.Errorf("forward: no source responded: %w", rpc.ErrNoValidResponse))
}
