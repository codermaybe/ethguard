package adjudication

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/codermaybe/ethguard/internal/jsonsafe"
	"github.com/codermaybe/ethguard/rpc"
)

// ProcessedSlot is the opaque per-source processed value stored in a member
// slot. Each ReadEngine implementation owns its private concrete type.
type ProcessedSlot interface {
	processedSlot()
}

// SlotObservation pairs payload-free source facts with one engine-processed
// slot value. A nil Value denotes an unavailable, rejected, or not-yet-processed
// member.
type SlotObservation struct {
	Source rpc.SourceSummary
	Value  ProcessedSlot
	// unprocessed marks replay tail facts deliberately left uninterpreted after selection.
	unprocessed bool
}

// A nil rule snapshot uses the engine construction default; a non-nil snapshot
// overrides it, including an explicit zero-floor majority rule.
// ReadEngine is the single unified parsing, evaluation, and adjudication
// contract for all read methods (Canonical Strict, Checked Strict/Median/Local,
// CallRevert, and Forward).
type ReadEngine interface {
	Corroborating() bool
	SingleSource() bool
	AcceptsProtocolError() bool
	MethodRule() MethodRule
	Process(ctx context.Context, req rpc.Request, obs rpc.Observation, view jsonsafe.Value, call rpc.AdmissionCaller) SlotObservation
	Evaluate(snapshot *Corroboration, items []SlotObservation) (rpc.Decision, error)
	Resolve(snapshot *Corroboration, pendingLocal bool, items []SlotObservation) (Outcome, error)
}

// SlotInterner is an optional capability for ReadEngine implementations that
// deduplicate identical canonical bodies across member slots via CandidateTable.
type SlotInterner interface {
	Intern(table *CandidateTable, source rpc.SourceSummary, slot ProcessedSlot) (ProcessedSlot, error)
}

type canonicalSlot struct {
	result CanonicalResult
}

func (canonicalSlot) processedSlot() {}

type checkedSlot struct {
	result *ProcessedValue
}

func (checkedSlot) processedSlot() {}

type callSlot struct {
	result *CallResult
}

func (c callSlot) processedSlot() {}

type forwardSlot struct {
	value       json.RawMessage
	protocolErr error
}

func (c forwardSlot) processedSlot() {}

// canonicalEngine implements ReadEngine and SlotInterner for methods that
// produce immutable CanonicalResult values via a CanonicalProcessor.
type canonicalEngine struct {
	process     CanonicalProcessor
	compareKind string
}

// NewCanonicalEngine constructs a ReadEngine backed by a CanonicalProcessor
// and strict canonical-byte adjudication.
func NewCanonicalEngine(process CanonicalProcessor, compareKind string) ReadEngine {
	return canonicalEngine{process: process, compareKind: compareKind}
}

func (e canonicalEngine) Corroborating() bool        { return true }
func (e canonicalEngine) SingleSource() bool         { return false }
func (e canonicalEngine) AcceptsProtocolError() bool { return false }

func (e canonicalEngine) MethodRule() MethodRule {
	return MethodRule{
		Resolver:    RuleResolverStrict,
		CompareKind: e.compareKind,
		KeySource:   RuleKeyCanonicalBytes,
		Result:      RuleResultCanonical,
	}
}

func (e canonicalEngine) Process(ctx context.Context, req rpc.Request, obs rpc.Observation, view jsonsafe.Value, call rpc.AdmissionCaller) SlotObservation {
	source := SourceFacts(obs)
	if err := obs.Response.CandidateErr(false); err != nil {
		if obs.Response.CandidateErr(true) == nil {
			source.Answer.Interpretation = rpc.Interpretation{State: rpc.InterpretationExcluded, Cause: err}
		}
		return SlotObservation{Source: source}
	}
	if e.process == nil {
		source.Answer.Interpretation = rpc.Interpretation{
			State: rpc.InterpretationInternalFailure,
			Cause: fmt.Errorf("%w: missing canonical processor", rpc.ErrInvalidCanonicalResult),
		}
		return SlotObservation{Source: source}
	}
	result, err := e.process(ctx, req, view, call)
	switch {
	case errors.Is(err, rpc.ErrInvalidCanonicalResult), err != nil && !result.IsZero(), err == nil && result.IsZero():
		if !errors.Is(err, rpc.ErrInvalidCanonicalResult) {
			err = fmt.Errorf("%w: processor returned an inconsistent result/error pair", rpc.ErrInvalidCanonicalResult)
		}
		source.Answer.Interpretation = rpc.Interpretation{State: rpc.InterpretationInternalFailure, Cause: err}
		return SlotObservation{Source: source}
	case err != nil:
		judgment := rpc.InterpretationRejected
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			judgment = rpc.InterpretationUnassessed
		}
		source.Answer.Interpretation = rpc.Interpretation{State: judgment, Cause: fmt.Errorf("admission: %w", err)}
		return SlotObservation{Source: source}
	default:
		source.Answer.Interpretation = rpc.Interpretation{State: rpc.InterpretationValidated}
		return SlotObservation{Source: source, Value: canonicalSlot{result: result}}
	}
}

func (e canonicalEngine) Intern(table *CandidateTable, source rpc.SourceSummary, slot ProcessedSlot) (ProcessedSlot, error) {
	paired, err := table.Retain(SlotObservation{Source: source, Value: slot})
	if err != nil {
		return nil, err
	}
	return paired.Value, nil
}

func (e canonicalEngine) Evaluate(snapshot *Corroboration, items []SlotObservation) (rpc.Decision, error) {
	c, _ := executionRule(snapshot, nil)
	return e.evaluateCanonical(c, items)
}

func (e canonicalEngine) Resolve(snapshot *Corroboration, pendingLocal bool, items []SlotObservation) (Outcome, error) {
	c, _ := executionRule(snapshot, nil)
	if pendingLocal || c.Mode == rpc.CorroborationForwarded {
		return resolveLocalCanonical(c, pendingLocal, items)
	}
	return e.canonicalCore(c, items)
}

func resolveLocalCanonical(c Corroboration, pending bool, cobs []SlotObservation) (Outcome, error) {
	obs := make([]rpc.SourceSummary, len(cobs))
	for i, item := range cobs {
		obs[i] = item.Source
	}
	verdicts := initialSourceVerdicts(obs)
	decision := rpc.Decision{Adjudication: rpc.Adjudication{Basis: len(obs), Required: 1, Reason: rpc.ReasonNoCandidate}}
	for _, item := range cobs {
		if item.unprocessed {
			continue
		}
		if err := validateCanonicalSlot(item); err != nil {
			return completeSourceOutcome(obs, decision, verdicts, err)
		}
		if _, internal := sourceLocalRefusal(item.Source); internal != nil {
			decision.Adjudication.Reason = rpc.ReasonInternalFailure
			return completeSourceOutcome(obs, decision, verdicts, internal)
		}
	}
	for i, item := range cobs {
		if SourceCause(obs[i], false) != nil {
			unavailableSourceVerdict(&verdicts[i], obs[i])
			if reason, cause := localRefusal(obs[i]); cause != nil {
				decision.Adjudication.Reason = reason
				return completeSourceOutcome(obs, decision, verdicts, cause)
			}
			continue
		}
		decision.Value = canonicalSlotValue(item).Value()
		decision.Provenance = canonicalSlotValue(item).Evidence()
		status := rpc.Selected
		if !pending && c.Mode == rpc.CorroborationForwarded {
			status = rpc.Forwarded
			decision.Representative = obs[i].Source
		}
		selectSingleSource(&decision, &verdicts[i], obs[i].Source, status)
		return completeSourceOutcome(obs, decision, verdicts, nil)
	}
	return completeSourceOutcome(obs, decision, verdicts, noValidResponse("pending canonical", len(obs)))
}

// ForwardEngine returns the single-source forwarding ReadEngine for unknown methods.
func ForwardEngine() ReadEngine {
	return forwardEngine{}
}

type forwardEngine struct{}

func (forwardEngine) Corroborating() bool        { return false }
func (forwardEngine) SingleSource() bool         { return true }
func (forwardEngine) AcceptsProtocolError() bool { return true }
func (forwardEngine) MethodRule() MethodRule     { return MethodRule{} }

func (forwardEngine) Process(_ context.Context, _ rpc.Request, obs rpc.Observation, _ jsonsafe.Value, _ rpc.AdmissionCaller) SlotObservation {
	source := SourceFacts(obs)
	if obs.Response.CandidateErr(true) != nil {
		return SlotObservation{Source: source}
	}
	source.Answer.Interpretation = rpc.Interpretation{State: rpc.InterpretationValidated}
	if obs.Response.Answer.Kind == rpc.AnswerProtocolError {
		return SlotObservation{Source: source, Value: forwardSlot{protocolErr: obs.Response.Answer.Cause}}
	}
	return SlotObservation{Source: source, Value: forwardSlot{value: bytes.Clone(obs.Response.Answer.Result)}}
}

func (forwardEngine) Evaluate(_ *Corroboration, _ []SlotObservation) (rpc.Decision, error) {
	return rpc.Decision{}, nil
}

func (forwardEngine) Resolve(_ *Corroboration, _ bool, items []SlotObservation) (Outcome, error) {
	obs := make([]rpc.SourceSummary, len(items))
	for i, item := range items {
		obs[i] = item.Source
	}
	verdicts := initialSourceVerdicts(obs)
	decision := rpc.Decision{Adjudication: rpc.Adjudication{Basis: len(obs), Required: 1, Reason: rpc.ReasonNoCandidate}}
	for i, item := range items {
		if SourceCause(item.Source, true) != nil || item.Value == nil {
			unavailableSourceVerdict(&verdicts[i], item.Source)
			continue
		}
		fs, ok := item.Value.(forwardSlot)
		if !ok {
			decision.Adjudication.Reason = rpc.ReasonInternalFailure
			return completeSourceOutcome(obs, decision, verdicts, fmt.Errorf("forward: unexpected slot type %T: %w", item.Value, rpc.ErrInvalidOutcome))
		}
		selectSingleSource(&decision, &verdicts[i], item.Source.Source, rpc.Forwarded)
		if fs.protocolErr != nil {
			return completeSourceOutcome(obs, decision, verdicts, fs.protocolErr)
		}
		decision.Value = bytes.Clone(fs.value)
		return completeSourceOutcome(obs, decision, verdicts, nil)
	}
	return completeSourceOutcome(obs, decision, verdicts, fmt.Errorf("forward: no source responded: %w", rpc.ErrNoValidResponse))
}

// ResolveObservations processes raw observations through engine and resolves
// them once. It is the standalone replay helper for offline tools and tests.
func ResolveObservations(ctx context.Context, engine ReadEngine, snapshot *Corroboration, pendingLocal bool, req rpc.Request, obs []rpc.Observation) (Outcome, error) {
	slots := make([]SlotObservation, len(obs))
	local := pendingLocal || engine.SingleSource() || engine.MethodRule().Resolver == RuleResolverLocal || snapshot != nil && snapshot.Mode == rpc.CorroborationForwarded
	stopped := false
	for i, item := range obs {
		slots[i].Source = SourceFacts(item)
		if stopped {
			slots[i].unprocessed = true
			continue
		}
		slots[i] = processObservation(ctx, req, item, engine)
		if local {
			_, cause := localRefusal(slots[i].Source)
			stopped = slots[i].Value != nil || cause != nil || isLocalEncodingFailure(slots[i].Source.Answer.Interpretation.Cause)
		}
	}
	return engine.Resolve(snapshot, pendingLocal, slots)
}

// executionRule distinguishes standalone defaults from invocation snapshots.
func executionRule(snapshot, fallback *Corroboration) (Corroboration, bool) {
	if snapshot != nil {
		return *snapshot, false
	}
	if fallback != nil {
		return *fallback, false
	}
	return Corroboration{}, true
}

// processObservation performs the same complete-document validation as live reads.
func processObservation(ctx context.Context, req rpc.Request, item rpc.Observation, engine ReadEngine) SlotObservation {
	raw, err := item.Response.Candidate(engine.AcceptsProtocolError())
	if err != nil {
		return engine.Process(ctx, req, item, jsonsafe.Value{}, nil)
	}
	view, err := jsonsafe.Parse(raw)
	if err != nil {
		src := SourceFacts(item)
		src.Answer.Interpretation = rpc.Interpretation{State: rpc.InterpretationRejected, Cause: fmt.Errorf("%w: %w", rpc.ErrMalformedResponse, err)}
		return SlotObservation{Source: src}
	}
	return engine.Process(ctx, req, item, view, nil)
}
