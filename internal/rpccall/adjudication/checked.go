package adjudication

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"slices"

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

func processChecked(item rpc.Observation, view jsonsafe.Value, process CheckedProcessor, requireCanonical bool) SlotObservation {
	out := SlotObservation{Source: SourceFacts(item)}
	if err := item.Response.Validate(); err != nil && !errors.Is(err, rpc.ErrNoResponse) {
		out.Source.Answer.Interpretation = rpc.Interpretation{State: rpc.InterpretationInternalFailure, Cause: fmt.Errorf("%w: invalid source response: %w", rpc.ErrInvalidOutcome, err)}
		return out
	}
	if err := item.Response.CandidateErr(false); err != nil {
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
		if requireCanonical {
			out.Source.Answer.Interpretation = rpc.Interpretation{State: rpc.InterpretationInternalFailure, Cause: fmt.Errorf("checked processor omitted canonical bytes: %w", rpc.ErrInvalidCanonicalResult)}
			return out
		}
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

func checkedRefusal(item SlotObservation) error {
	cause := SourceCause(item.Source, false)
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
func (f strictFunc) AcceptsProtocolError() bool { return false }

func (f strictFunc) Process(_ context.Context, _ rpc.Request, item rpc.Observation, view jsonsafe.Value, _ rpc.AdmissionCaller) SlotObservation {
	return processChecked(item, view, f.checked, true)
}

func (f medianFunc) Corroborating() bool        { return false }
func (f medianFunc) SingleSource() bool         { return false }
func (f medianFunc) AcceptsProtocolError() bool { return false }

func (f medianFunc) Process(_ context.Context, _ rpc.Request, item rpc.Observation, view jsonsafe.Value, _ rpc.AdmissionCaller) SlotObservation {
	return processChecked(item, view, f.checked, f.canonical)
}

func (f localFunc) Corroborating() bool        { return false }
func (f localFunc) SingleSource() bool         { return false }
func (f localFunc) AcceptsProtocolError() bool { return false }

func (f localFunc) Process(_ context.Context, _ rpc.Request, item rpc.Observation, view jsonsafe.Value, _ rpc.AdmissionCaller) SlotObservation {
	return processChecked(item, view, f.checked, true)
}

func rankChecked(items []SlotObservation, material bool) ([]cluster, []skippedAnswer, error) {
	type member struct {
		source rpc.SourceRef
		value  *ProcessedValue
	}
	members := make([]member, 0, len(items))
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
		if cause := checkedRefusal(item); cause != nil {
			if item.Source.Answer.Interpretation.State == rpc.InterpretationInternalFailure || internalCheckedError(cause) && item.Source.Answer.Interpretation.State != rpc.InterpretationExcluded {
				return nil, skipped, cause
			}
			skipped = append(skipped, skippedAnswer{source: source, err: cause})
			continue
		}
		members = append(members, member{source: source, value: checkedSlotValue(item)})
	}
	if len(members) == 0 {
		return nil, skipped, noValidResponse("strict", len(items))
	}
	slices.SortStableFunc(members, func(left, right member) int {
		return bytes.Compare(left.value.Canonical, right.value.Canonical)
	})
	var ranked []cluster
	for len(members) > 0 {
		first := members[0].value
		count := 1
		for count < len(members) && bytes.Equal(first.Canonical, members[count].value.Canonical) {
			count++
		}
		group := cluster{sources: make([]rpc.SourceRef, count)}
		for index, candidate := range members[:count] {
			group.sources[index] = candidate.source
		}
		if material {
			group.value, group.evidence = first.Canonical, first.evidence
		}
		ranked = append(ranked, group)
		members = members[count:]
	}
	slices.SortStableFunc(ranked, func(left, right cluster) int {
		return len(right.sources) - len(left.sources)
	})
	return ranked, skipped, nil
}

func (f strictFunc) Judge(snapshot *Corroboration, pendingLocal bool, items []SlotObservation) (Outcome, error) {
	c, direct := executionRule(snapshot)
	if c.Mode == rpc.CorroborationForwarded {
		return resolveCheckedLocal(c, items, false, true)
	}
	if pendingLocal {
		return resolveCheckedLocal(c, items, true, true)
	}
	ranked, skipped, err := rankChecked(items, true)
	return adjudicationCore(c, direct, slotSources(items), ranked, skipped, err)
}

func (f strictFunc) Evaluate(snapshot *Corroboration, items []SlotObservation) (rpc.Decision, error) {
	c, direct := executionRule(snapshot)
	if c.Mode == rpc.CorroborationForwarded {
		out, err := resolveCheckedLocal(c, items, false, false)
		return out.Decision, err
	}
	ranked, _, err := rankChecked(items, false)
	return evaluateStrict(c, direct, slotSources(items), ranked, err)
}

func (f medianFunc) checkedSamples(items []SlotObservation) ([]rpc.SourceSummary, []medianSample, []SourceVerdict, localRefusals) {
	obs := slotSources(items)
	verdicts := initialSourceVerdicts(obs)
	samples := make([]medianSample, 0, len(items))
	var refusals localRefusals
	for i, item := range items {
		if cause := checkedRefusal(item); cause != nil {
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

func (f medianFunc) Judge(snapshot *Corroboration, pendingLocal bool, items []SlotObservation) (Outcome, error) {
	c, _ := executionRule(snapshot)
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
	c, _ := executionRule(snapshot)
	if c.Mode == rpc.CorroborationForwarded {
		out, err := resolveCheckedLocal(c, items, false, false)
		return out.Decision, err
	}
	obs, samples, verdicts, refusals := f.checkedSamples(items)
	out, err := f.resolveSamples(obs, samples, verdicts, refusals, false)
	return out.Decision, err
}

func (f localFunc) Judge(snapshot *Corroboration, pendingLocal bool, items []SlotObservation) (Outcome, error) {
	c, _ := executionRule(snapshot)
	if c.Mode == rpc.CorroborationForwarded {
		return resolveCheckedLocal(c, items, false, true)
	}
	if pendingLocal {
		return resolveCheckedLocal(c, items, true, true)
	}
	return resolveCheckedLocal(c, items, false, true)
}

func (f localFunc) Evaluate(snapshot *Corroboration, items []SlotObservation) (rpc.Decision, error) {
	c, _ := executionRule(snapshot)
	out, err := resolveCheckedLocal(c, items, false, false)
	return out.Decision, err
}

func resolveCheckedLocal(c Corroboration, items []SlotObservation, pending, material bool) (Outcome, error) {
	obs := slotSources(items)
	verdicts := initialSourceVerdicts(obs)
	decision := rpc.Decision{Adjudication: rpc.Adjudication{Basis: len(items), Required: 1, Reason: rpc.ReasonNoCandidate}}
	for i, item := range items {
		if cause := checkedRefusal(item); cause != nil {
			if internalCheckedError(cause) && item.Source.Answer.Interpretation.State != rpc.InterpretationExcluded {
				rejectVerdict(&verdicts[i], cause)
				decision.Adjudication.Reason = rpc.ReasonInternalFailure
				return judgment(decision, verdicts, cause)
			}
			unavailableSourceVerdict(&verdicts[i], item.Source)
			if reason, err := localRefusal(item.Source); err != nil {
				decision.Adjudication.Reason = reason
				return judgment(decision, verdicts, err)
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
		return judgment(decision, verdicts, nil)
	}
	return judgment(decision, verdicts, noValidResponse("local", len(items)))
}
