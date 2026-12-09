package adjudication

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"sort"

	"github.com/codermaybe/ethguard/internal/jsonsafe"
	"github.com/codermaybe/ethguard/rpc"
)

// CheckedProcessor interprets one complete JSON-safe candidate. It must not
// retain the borrowed view. Its key and optional canonical value are produced
// together, so selection and replay never call method code again. A non-nil
// Canonical must own its bytes; ownership transfers to the saved result.
type CheckedProcessor func(jsonsafe.Value) (ProcessedValue, error)

type ProcessedValue struct {
	Key       string
	Canonical json.RawMessage
	raw       json.RawMessage
	evidence  json.RawMessage
}

func (v *ProcessedValue) value() json.RawMessage {
	if v.Canonical != nil {
		return v.Canonical
	}
	return v.raw
}

// CheckedObservation owns only saved method output and payload-free source
// facts. A nil Result is unavailable, rejected or not yet processed; Source's
// interpretation retains the reason. No borrowed view survives processing.
type CheckedObservation struct {
	Source rpc.SourceSummary
	Result *ProcessedValue
}

type CheckedResolver interface {
	ProcessChecked(rpc.Observation, jsonsafe.Value) CheckedObservation
	EvaluateChecked(Corroboration, []CheckedObservation) (rpc.Decision, error)
	ResolveChecked(Corroboration, []CheckedObservation) (Outcome, error)
}

// CheckedResolverFor selects only policies explicitly declaring this capability.
// A legacy resolver's raw entry remains an independent safety boundary.
func CheckedResolverFor(resolver Resolver) CheckedResolver {
	switch f := resolver.(type) {
	case strictFunc:
		if f.checked != nil {
			return f
		}
	case medianFunc:
		if f.checked != nil {
			return f
		}
	case localFunc:
		if f.checked != nil {
			return f
		}
	}
	return nil
}

func processChecked(item rpc.Observation, view jsonsafe.Value, process CheckedProcessor, includeProtocol bool) CheckedObservation {
	out := CheckedObservation{Source: SourceFacts(item)}
	if err := item.Response.Validate(); err != nil && !errors.Is(err, rpc.ErrNoResponse) {
		out.Source.Answer.Interpretation = rpc.Interpretation{State: rpc.InterpretationInternalFailure, Cause: fmt.Errorf("%w: invalid source response: %w", rpc.ErrInvalidOutcome, err)}
		return out
	}
	if err := item.Response.CandidateErr(includeProtocol); err != nil {
		if item.Response.CandidateErr(true) == nil {
			out.Source.Answer.Interpretation = rpc.Interpretation{State: rpc.InterpretationExcluded, Cause: err}
		}
		return out
	}
	if view.Kind() == 0 || process == nil {
		out.Source.Answer.Interpretation = rpc.Interpretation{State: rpc.InterpretationInternalFailure, Cause: fmt.Errorf("checked processing requires a parsed view and processor: %w", rpc.ErrInvalidOutcome)}
		return out
	}
	value, err := process(view)
	if err != nil {
		verdict := SourceVerdict{}
		rejectVerdict(&verdict, err)
		out.Source.Answer.Interpretation = verdict.Method
		return out
	}
	if value.Canonical == nil {
		value.raw = bytes.Clone(view.Raw())
	}
	value.evidence = bytes.Clone(item.Evidence)
	out.Result = &value
	out.Source.Answer.Interpretation = rpc.Interpretation{State: rpc.InterpretationValidated}
	return out
}

// processRawPolicy is the independent safety boundary for standalone Resolve.
func processRawPolicy(item rpc.Observation, policy CheckedResolver) CheckedObservation {
	includeProtocol := false
	if strict, ok := policy.(strictFunc); ok {
		includeProtocol = strict.includeRPCError
	}
	raw, err := item.Response.Candidate(includeProtocol)
	if err != nil {
		return policy.ProcessChecked(item, jsonsafe.Value{})
	}
	view, err := jsonsafe.Parse(raw)
	if err != nil {
		out := CheckedObservation{Source: SourceFacts(item)}
		out.Source.Answer.Interpretation = rpc.Interpretation{State: rpc.InterpretationRejected, Cause: fmt.Errorf("%w: %w", rpc.ErrMalformedResponse, err)}
		return out
	}
	return policy.ProcessChecked(item, view)
}

func rawCheckedObservations(obs []rpc.Observation, policy CheckedResolver) []CheckedObservation {
	items := make([]CheckedObservation, len(obs))
	for i, item := range obs {
		items[i] = processRawPolicy(item, policy)
	}
	return items
}

// Local raw entry points process only the visited prefix of frozen membership.
func rawCheckedLocal(obs []rpc.Observation, policy CheckedResolver) []CheckedObservation {
	items := make([]CheckedObservation, len(obs))
	stopped := false
	for i, item := range obs {
		items[i].Source = SourceFacts(item)
		if stopped {
			continue
		}
		items[i] = processRawPolicy(item, policy)
		if items[i].Result != nil {
			stopped = true
			continue
		}
		_, cause := localRefusal(items[i].Source)
		stopped = cause != nil
	}
	return items
}

func internalCheckedError(err error) bool {
	return errors.Is(err, rpc.ErrInvalidCanonicalResult) || errors.Is(err, rpc.ErrInvalidOutcome)
}

func checkedSources(items []CheckedObservation) []rpc.SourceSummary {
	out := make([]rpc.SourceSummary, len(items))
	for i, item := range items {
		out[i] = item.Source
	}
	return out
}

func checkedRefusal(item CheckedObservation, includeProtocol bool) error {
	cause := SourceCause(item.Source, includeProtocol)
	if cause == nil && item.Result == nil {
		return fmt.Errorf("successful checked observation has no processed value: %w", rpc.ErrInvalidCanonicalResult)
	}
	if cause != nil && item.Result != nil {
		return fmt.Errorf("failed checked observation carries a processed value: %w", rpc.ErrInvalidCanonicalResult)
	}
	return cause
}

func (f strictFunc) ProcessChecked(item rpc.Observation, view jsonsafe.Value) CheckedObservation {
	out := processChecked(item, view, f.checked, f.includeRPCError)
	if out.Result != nil && f.canonicalEncoder() != nil {
		if out.Result.Canonical == nil {
			out.Result = nil
			out.Source.Answer.Interpretation = rpc.Interpretation{State: rpc.InterpretationInternalFailure, Cause: fmt.Errorf("canonical-key processor omitted canonical bytes: %w", rpc.ErrInvalidCanonicalResult)}
		} else if f.encode != nil {
			out.Result.Key = string(out.Result.Canonical)
		}
	}
	return out
}
func (f medianFunc) ProcessChecked(item rpc.Observation, view jsonsafe.Value) CheckedObservation {
	return requireCheckedCanonical(processChecked(item, view, f.checked, false), f.encode)
}
func (f localFunc) ProcessChecked(item rpc.Observation, view jsonsafe.Value) CheckedObservation {
	return requireCheckedCanonical(processChecked(item, view, f.checked, false), f.encode)
}

func requireCheckedCanonical(out CheckedObservation, encode CanonicalEncoder) CheckedObservation {
	if out.Result != nil && encode != nil && out.Result.Canonical == nil {
		out.Result = nil
		out.Source.Answer.Interpretation = rpc.Interpretation{State: rpc.InterpretationInternalFailure, Cause: fmt.Errorf("checked processor omitted canonical bytes: %w", rpc.ErrInvalidCanonicalResult)}
	}
	return out
}

func rankChecked(items []CheckedObservation, material, includeProtocol bool) ([]cluster, []skippedAnswer, error) {
	groups := make(map[string][]representativeCandidate)
	var skipped []skippedAnswer
	seen := make(map[string]int, len(items))
	for i, item := range items {
		source := item.Source.Source
		if source.ID == "" {
			return nil, skipped, missingIdentity("strict", "observation", i)
		}
		if first, duplicate := seen[source.ID]; duplicate {
			return nil, skipped, duplicateIdentity("strict", "observation", source.ID, first, i)
		}
		seen[source.ID] = i
		if cause := checkedRefusal(item, includeProtocol); cause != nil {
			if item.Source.Answer.Interpretation.State == rpc.InterpretationInternalFailure || internalCheckedError(cause) {
				return nil, skipped, cause
			}
			skipped = append(skipped, skippedAnswer{source: source, cause: "response", err: cause})
			continue
		}
		value := item.Result
		candidate := representativeCandidate{source: source, canonical: value.Canonical}
		if material {
			candidate.value, candidate.evidence = value.value(), value.evidence
		}
		groups[value.Key] = append(groups[value.Key], candidate)
	}
	if len(groups) == 0 {
		return nil, skipped, noValidResponse("strict", len(items))
	}
	keys := make([]string, 0, len(groups))
	for key := range groups {
		keys = append(keys, key)
	}
	sort.Slice(keys, func(i, j int) bool {
		if len(groups[keys[i]]) != len(groups[keys[j]]) {
			return len(groups[keys[i]]) > len(groups[keys[j]])
		}
		return keys[i] < keys[j]
	})
	ranked := make([]cluster, 0, len(keys))
	for _, key := range keys {
		members := groups[key]
		cl := cluster{key: key, sources: make([]rpc.SourceRef, len(members)), canonical: make([]json.RawMessage, len(members))}
		if material {
			cl.value, cl.evidence = members[0].value, members[0].evidence
		}
		for i, member := range members {
			cl.sources[i] = member.source
			cl.canonical[i] = member.canonical
		}
		ranked = append(ranked, cl)
	}
	return ranked, skipped, nil
}

func (f strictFunc) finishChecked(decision rpc.Decision, err error, ranked []cluster) (rpc.Decision, error) {
	if f.canonicalEncoder() != nil {
		return f.finish(decision, err, ranked)
	}
	decision.Value = bytes.Clone(decision.Value)
	return decision, err
}

func (f strictFunc) ResolveChecked(c Corroboration, items []CheckedObservation) (Outcome, error) {
	if c.Mode == rpc.CorroborationForwarded {
		return ResolveForwardedChecked(c, items)
	}
	obs := checkedSources(items)
	ranked, skipped, err := rankChecked(items, true, f.includeRPCError)
	decision, verdicts, err := adjudicationCore(c, obs, ranked, skipped, err, f.finishChecked)
	return completeSourceOutcome(obs, decision, verdicts, err)
}
func (f strictFunc) EvaluateChecked(c Corroboration, items []CheckedObservation) (rpc.Decision, error) {
	if c.Mode == rpc.CorroborationForwarded {
		out, err := resolveCheckedLocal(c, items, false, false)
		return out.Decision, err
	}
	obs := checkedSources(items)
	ranked, skipped, err := rankChecked(items, false, f.includeRPCError)
	if decision, resourceErr, handled := resourceAdjudication(c, false, obs, ranked, skipped, err); handled {
		return decision, resourceErr
	}
	if err != nil {
		return rpc.Decision{Status: rpc.Unknown}, err
	}
	decision, err := c.adjudicate(len(items), ranked, nil)
	if f.canonicalEncoder() != nil {
		if cause := checkCanonical(ranked[0].canonical); cause != nil {
			decision.Status, decision.Adjudication.Reason = rpc.Unknown, rpc.ReasonInternalFailure
			return decision, cause
		}
	}
	return decision, err
}

func (f medianFunc) checkedSamples(items []CheckedObservation) ([]rpc.SourceSummary, []medianSample, []SourceVerdict, localRefusals) {
	obs := checkedSources(items)
	verdicts := initialSourceVerdicts(obs)
	samples := make([]medianSample, 0, len(items))
	var refusals localRefusals
	for i, item := range items {
		if cause := checkedRefusal(item, false); cause != nil {
			if internalCheckedError(cause) {
				rejectVerdict(&verdicts[i], cause)
				if refusals.internal == nil {
					refusals.internal = cause
				}
			} else {
				unavailableSourceVerdict(&verdicts[i], item.Source)
				refusals.observe(item.Source)
			}
			continue
		}
		n, ok := new(big.Int).SetString(item.Result.Key, 10)
		if !ok {
			rejectVerdict(&verdicts[i], fmt.Errorf("normalize: median selection needs an integer, got %q", item.Result.Key))
			continue
		}
		samples = append(samples, medianSample{source: item.Source.Source, value: n, raw: item.Result.value(), canonical: item.Result.Canonical, evidence: item.Result.evidence})
	}
	return obs, samples, verdicts, refusals
}
func (f medianFunc) ResolveChecked(c Corroboration, items []CheckedObservation) (Outcome, error) {
	if c.Mode == rpc.CorroborationForwarded {
		return ResolveForwardedChecked(c, items)
	}
	obs, samples, verdicts, refusals := f.checkedSamples(items)
	return f.resolveSamples(obs, samples, verdicts, refusals, true)
}
func (f medianFunc) EvaluateChecked(c Corroboration, items []CheckedObservation) (rpc.Decision, error) {
	if c.Mode == rpc.CorroborationForwarded {
		out, err := resolveCheckedLocal(c, items, false, false)
		return out.Decision, err
	}
	obs, samples, verdicts, refusals := f.checkedSamples(items)
	out, err := f.resolveSamples(obs, samples, verdicts, refusals, false)
	return out.Decision, err
}
func (f localFunc) ResolveChecked(c Corroboration, items []CheckedObservation) (Outcome, error) {
	if c.Mode == rpc.CorroborationForwarded {
		return ResolveForwardedChecked(c, items)
	}
	return resolveCheckedLocal(c, items, false, true)
}
func (f localFunc) EvaluateChecked(c Corroboration, items []CheckedObservation) (rpc.Decision, error) {
	out, err := resolveCheckedLocal(c, items, false, false)
	return out.Decision, err
}

// ResolvePendingChecked preserves ordered first-usable node-local selection.
func ResolvePendingChecked(c Corroboration, items []CheckedObservation) (Outcome, error) {
	return resolveCheckedLocal(c, items, true, true)
}
func ResolveForwardedChecked(c Corroboration, items []CheckedObservation) (Outcome, error) {
	c.Mode = rpc.CorroborationForwarded
	return resolveCheckedLocal(c, items, false, true)
}
func resolveCheckedLocal(c Corroboration, items []CheckedObservation, pending, material bool) (Outcome, error) {
	obs := checkedSources(items)
	verdicts := initialSourceVerdicts(obs)
	decision := rpc.Decision{Adjudication: rpc.Adjudication{Basis: len(items), Required: 1, Reason: rpc.ReasonNoCandidate}}
	for i, item := range items {
		if cause := checkedRefusal(item, false); cause != nil {
			if internalCheckedError(cause) {
				rejectVerdict(&verdicts[i], cause)
				decision.Adjudication.Reason = rpc.ReasonInternalFailure
				return completeSourceOutcome(obs, decision, verdicts, cause)
			}
			unavailableSourceVerdict(&verdicts[i], item.Source)
			if reason, err := localRefusal(item.Source); err != nil {
				decision.Adjudication.Reason = reason
				return completeSourceOutcome(obs, decision, verdicts, err)
			}
			continue
		}
		verdicts[i].Kind, verdicts[i].Method = rpc.VerdictSupported, rpc.Interpretation{State: rpc.InterpretationValidated}
		decision.Status, decision.Support = rpc.Selected, []rpc.SourceRef{item.Source.Source}
		if !pending && c.Mode == rpc.CorroborationForwarded {
			decision.Status = rpc.Forwarded
			decision.Representative = item.Source.Source
		}
		decision.Adjudication.Reason = rpc.ReasonAccepted
		decision.Adjudication.Candidates = []rpc.CandidateGroup{{Sources: decision.Support}}
		if material {
			decision.Value = bytes.Clone(item.Result.value())
			if pending {
				decision.Provenance = bytes.Clone(item.Result.evidence)
			}
		}
		return completeSourceOutcome(obs, decision, verdicts, nil)
	}
	return completeSourceOutcome(obs, decision, verdicts, noValidResponse("local", len(items)))
}
