package adjudication

import (
	"bytes"
	"context"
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

func checkedSlotValue(item SlotObservation) *ProcessedValue {
	if cs, ok := item.Value.(checkedSlot); ok {
		return cs.result
	}
	return nil
}

func processChecked(item rpc.Observation, view jsonsafe.Value, process CheckedProcessor, includeProtocol bool) SlotObservation {
	out := SlotObservation{Source: SourceFacts(item)}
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
	out.Value = checkedSlot{result: &value}
	out.Source.Answer.Interpretation = rpc.Interpretation{State: rpc.InterpretationValidated}
	return out
}

func internalCheckedError(err error) bool {
	return errors.Is(err, rpc.ErrInvalidCanonicalResult) || errors.Is(err, rpc.ErrInvalidOutcome)
}

func slotSources(items []SlotObservation) []rpc.SourceSummary {
	out := make([]rpc.SourceSummary, len(items))
	for i, item := range items {
		out[i] = item.Source
	}
	return out
}

func checkedRefusal(item SlotObservation, includeProtocol bool) error {
	cause := SourceCause(item.Source, includeProtocol)
	result := checkedSlotValue(item)
	if cause == nil && result == nil {
		return fmt.Errorf("successful checked observation has no processed value: %w", rpc.ErrInvalidCanonicalResult)
	}
	if cause != nil && result != nil {
		return fmt.Errorf("failed checked observation carries a processed value: %w", rpc.ErrInvalidCanonicalResult)
	}
	return cause
}

func (f strictFunc) Corroborating() bool        { return true }
func (f strictFunc) SingleSource() bool         { return false }
func (f strictFunc) AcceptsProtocolError() bool { return f.includeRPCError }

func (f strictFunc) Process(_ context.Context, _ rpc.Request, item rpc.Observation, view jsonsafe.Value, _ rpc.AdmissionCaller) SlotObservation {
	out := requireCheckedCanonical(processChecked(item, view, f.checked, f.includeRPCError), f.canonical)
	if res := checkedSlotValue(out); res != nil && f.canonicalKey {
		res.Key = string(res.Canonical)
	}
	return out
}

func (f medianFunc) Corroborating() bool        { return false }
func (f medianFunc) SingleSource() bool         { return false }
func (f medianFunc) AcceptsProtocolError() bool { return false }

func (f medianFunc) Process(_ context.Context, _ rpc.Request, item rpc.Observation, view jsonsafe.Value, _ rpc.AdmissionCaller) SlotObservation {
	return requireCheckedCanonical(processChecked(item, view, f.checked, false), f.canonical)
}

func (f localFunc) Corroborating() bool        { return false }
func (f localFunc) SingleSource() bool         { return false }
func (f localFunc) AcceptsProtocolError() bool { return false }

func (f localFunc) Process(_ context.Context, _ rpc.Request, item rpc.Observation, view jsonsafe.Value, _ rpc.AdmissionCaller) SlotObservation {
	return requireCheckedCanonical(processChecked(item, view, f.checked, false), f.canonical)
}

// Once local normalization selects a candidate, encoding cannot select another provider.
type localEncodingFailure struct{ error }

func (e localEncodingFailure) Unwrap() error { return e.error }
func isLocalEncodingFailure(err error) bool {
	var failure localEncodingFailure
	return errors.As(err, &failure)
}

func requireCheckedCanonical(out SlotObservation, canonical bool) SlotObservation {
	if res := checkedSlotValue(out); res != nil && canonical && res.Canonical == nil {
		out.Value = nil
		out.Source.Answer.Interpretation = rpc.Interpretation{State: rpc.InterpretationInternalFailure, Cause: fmt.Errorf("checked processor omitted canonical bytes: %w", rpc.ErrInvalidCanonicalResult)}
	}
	return out
}

func rankChecked(items []SlotObservation, material, includeProtocol bool) ([]cluster, []skippedAnswer, error) {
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
			if item.Source.Answer.Interpretation.State == rpc.InterpretationInternalFailure || internalCheckedError(cause) && item.Source.Answer.Interpretation.State != rpc.InterpretationExcluded {
				return nil, skipped, cause
			}
			skipped = append(skipped, skippedAnswer{source: source, err: cause})
			continue
		}
		value := checkedSlotValue(item)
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
	if f.canonical && !f.canonicalKey {
		return commitProcessed(decision, err, ranked)
	}
	decision.Value = bytes.Clone(decision.Value)
	return decision, err
}

func (f strictFunc) Resolve(snapshot *Corroboration, pendingLocal bool, items []SlotObservation) (Outcome, error) {
	c, direct := executionRule(snapshot, f.corroboration)
	if c.Mode == rpc.CorroborationForwarded {
		return resolveCheckedLocal(c, items, false, true)
	}
	if pendingLocal {
		return resolveCheckedLocal(c, items, true, true)
	}
	obs := slotSources(items)
	ranked, skipped, err := rankChecked(items, true, f.includeRPCError)
	var decision rpc.Decision
	var verdicts []SourceVerdict
	if direct {
		decision, verdicts, err = strictAgreement(obs, ranked, skipped, err, f.finishChecked)
	} else {
		decision, verdicts, err = adjudicationCore(c, obs, ranked, skipped, err, f.finishChecked)
	}
	return completeSourceOutcome(obs, decision, verdicts, err)
}

func (f strictFunc) Evaluate(snapshot *Corroboration, items []SlotObservation) (rpc.Decision, error) {
	c, direct := executionRule(snapshot, f.corroboration)
	if c.Mode == rpc.CorroborationForwarded {
		out, err := resolveCheckedLocal(c, items, false, false)
		return out.Decision, err
	}
	obs := slotSources(items)
	ranked, skipped, err := rankChecked(items, false, f.includeRPCError)
	if decision, resourceErr, handled := resourceAdjudication(c, direct, obs, ranked, err); handled {
		return decision, resourceErr
	}
	if err != nil {
		return rpc.Decision{Status: rpc.Unknown}, err
	}
	var decision rpc.Decision
	if direct {
		decision, _, err = strictAgreement(obs, ranked, skipped, err, func(d rpc.Decision, err error, _ []cluster) (rpc.Decision, error) { return d, err })
	} else {
		decision, err = c.adjudicate(len(items), ranked, nil)
	}
	if f.canonical && !f.canonicalKey {
		if cause := checkCanonical(ranked[0].canonical); cause != nil {
			decision.Status, decision.Adjudication.Reason = rpc.Unknown, rpc.ReasonInternalFailure
			return decision, cause
		}
	}
	return decision, err
}

func (f medianFunc) checkedSamples(items []SlotObservation) ([]rpc.SourceSummary, []medianSample, []SourceVerdict, localRefusals) {
	obs := slotSources(items)
	verdicts := initialSourceVerdicts(obs)
	samples := make([]medianSample, 0, len(items))
	var refusals localRefusals
	for i, item := range items {
		if cause := checkedRefusal(item, false); cause != nil {
			if internalCheckedError(cause) && item.Source.Answer.Interpretation.State != rpc.InterpretationExcluded {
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
		res := checkedSlotValue(item)
		n, ok := new(big.Int).SetString(res.Key, 10)
		if !ok {
			rejectVerdict(&verdicts[i], fmt.Errorf("normalize: median selection needs an integer, got %q", res.Key))
			continue
		}
		samples = append(samples, medianSample{source: item.Source.Source, value: n, raw: res.value(), canonical: res.Canonical, evidence: res.evidence})
	}
	return obs, samples, verdicts, refusals
}

func (f medianFunc) Resolve(snapshot *Corroboration, pendingLocal bool, items []SlotObservation) (Outcome, error) {
	c, _ := executionRule(snapshot, nil)
	if c.Mode == rpc.CorroborationForwarded {
		return resolveCheckedLocal(c, items, false, true)
	}
	if pendingLocal {
		return resolveCheckedLocal(c, items, true, true)
	}
	obs, samples, verdicts, refusals := f.checkedSamples(items)
	return f.resolveSamples(obs, samples, verdicts, refusals, true)
}

func (f medianFunc) Evaluate(snapshot *Corroboration, items []SlotObservation) (rpc.Decision, error) {
	c, _ := executionRule(snapshot, nil)
	if c.Mode == rpc.CorroborationForwarded {
		out, err := resolveCheckedLocal(c, items, false, false)
		return out.Decision, err
	}
	obs, samples, verdicts, refusals := f.checkedSamples(items)
	out, err := f.resolveSamples(obs, samples, verdicts, refusals, false)
	return out.Decision, err
}

func (f localFunc) Resolve(snapshot *Corroboration, pendingLocal bool, items []SlotObservation) (Outcome, error) {
	c, _ := executionRule(snapshot, nil)
	if c.Mode == rpc.CorroborationForwarded {
		return resolveCheckedLocal(c, items, false, true)
	}
	if pendingLocal {
		return resolveCheckedLocal(c, items, true, true)
	}
	return resolveCheckedLocal(c, items, false, true)
}

func (f localFunc) Evaluate(snapshot *Corroboration, items []SlotObservation) (rpc.Decision, error) {
	c, _ := executionRule(snapshot, nil)
	out, err := resolveCheckedLocal(c, items, false, false)
	return out.Decision, err
}

func resolveCheckedLocal(c Corroboration, items []SlotObservation, pending, material bool) (Outcome, error) {
	obs := slotSources(items)
	verdicts := initialSourceVerdicts(obs)
	decision := rpc.Decision{Adjudication: rpc.Adjudication{Basis: len(items), Required: 1, Reason: rpc.ReasonNoCandidate}}
	for i, item := range items {
		if cause := checkedRefusal(item, false); cause != nil {
			if internalCheckedError(cause) && item.Source.Answer.Interpretation.State != rpc.InterpretationExcluded {
				rejectVerdict(&verdicts[i], cause)
				decision.Adjudication.Reason = rpc.ReasonInternalFailure
				return completeSourceOutcome(obs, decision, verdicts, cause)
			}
			unavailableSourceVerdict(&verdicts[i], item.Source)
			if isLocalEncodingFailure(cause) {
				if reason, _ := localRefusal(item.Source); reason != rpc.ReasonUnassessed {
					decision.Adjudication.Reason = reason
				}
				return completeSourceOutcome(obs, decision, verdicts, cause)
			}
			if reason, err := localRefusal(item.Source); err != nil {
				decision.Adjudication.Reason = reason
				return completeSourceOutcome(obs, decision, verdicts, err)
			}
			continue
		}
		res := checkedSlotValue(item)
		status := rpc.Selected
		if !pending && c.Mode == rpc.CorroborationForwarded {
			status = rpc.Forwarded
			decision.Representative = item.Source.Source
		}
		selectSingleSource(&decision, &verdicts[i], item.Source.Source, status)
		if material {
			decision.Value = bytes.Clone(res.value())
			if pending {
				decision.Provenance = bytes.Clone(res.evidence)
			}
		}
		return completeSourceOutcome(obs, decision, verdicts, nil)
	}
	return completeSourceOutcome(obs, decision, verdicts, noValidResponse("local", len(items)))
}
