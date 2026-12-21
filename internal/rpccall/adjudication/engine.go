package adjudication

import (
	"context"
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

// ReadEngine is the single unified parsing, evaluation, and adjudication
// contract for all read methods (Canonical Strict, Checked Strict/Median/Local,
// and CallRevert).
type ReadEngine interface {
	Corroborating() bool
	AcceptsProtocolError() bool
	MethodRule() MethodRule
	Process(ctx context.Context, req rpc.Request, obs rpc.Observation, view jsonsafe.Value, call rpc.AdmissionCaller) SlotObservation
	Evaluate(snapshot *Corroboration, items []SlotObservation) (rpc.Decision, error)
	// Judge supplies final judgments only. Call Resolve to validate and project them.
	Judge(snapshot *Corroboration, pendingLocal bool, items []SlotObservation) (Outcome, error)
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
	if err == nil && !result.IsZero() {
		source.Answer.Interpretation = rpc.Interpretation{State: rpc.InterpretationValidated}
		return SlotObservation{Source: source, Value: canonicalSlot{result: result}}
	}
	if err == nil || !result.IsZero() && !errors.Is(err, rpc.ErrInvalidCanonicalResult) {
		err = fmt.Errorf("%w: processor returned an inconsistent result/error pair", rpc.ErrInvalidCanonicalResult)
	}
	// A same-source dependency can fail internally after the primary result
	// was delivered. It is not a rejection of the provider's result.
	if internalResponseCause(err) {
		source.Answer.Interpretation = rpc.Interpretation{State: rpc.InterpretationInternalFailure, Cause: err}
		return SlotObservation{Source: source}
	}
	judgment := rpc.InterpretationRejected
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		judgment = rpc.InterpretationUnassessed
	}
	source.Answer.Interpretation = rpc.Interpretation{State: judgment, Cause: fmt.Errorf("admission: %w", err)}
	return SlotObservation{Source: source}
}

func (e canonicalEngine) Intern(table *CandidateTable, source rpc.SourceSummary, slot ProcessedSlot) (ProcessedSlot, error) {
	paired, err := table.Retain(SlotObservation{Source: source, Value: slot})
	if err != nil {
		return nil, err
	}
	return paired.Value, nil
}

// Evaluate queries saved support without materializing a body or provenance.
func (e canonicalEngine) Evaluate(snapshot *Corroboration, items []SlotObservation) (rpc.Decision, error) {
	c, direct := executionRule(snapshot)
	ranked, _, err := rankCanonical(items, false)
	return evaluateStrict(c, direct, slotSources(items), ranked, err)
}

func (e canonicalEngine) Judge(snapshot *Corroboration, pendingLocal bool, items []SlotObservation) (Outcome, error) {
	c, direct := executionRule(snapshot)
	if pendingLocal || c.Mode == rpc.CorroborationForwarded {
		return resolveLocalCanonical(c, pendingLocal, items)
	}
	ranked, skipped, err := rankCanonical(items, true)
	return adjudicationCore(c, direct, slotSources(items), ranked, skipped, err)
}

func resolveLocalCanonical(c Corroboration, pending bool, cobs []SlotObservation) (Outcome, error) {
	obs := slotSources(cobs)
	verdicts := initialSourceVerdicts(obs)
	decision := rpc.Decision{Adjudication: rpc.Adjudication{Basis: len(obs), Required: 1, Reason: rpc.ReasonNoCandidate}}
	for _, item := range cobs {
		if item.unprocessed {
			continue
		}
		if err := validateCanonicalSlot(item); err != nil {
			return judgment(decision, verdicts, err)
		}
		if _, internal := sourceLocalRefusal(item.Source); internal != nil {
			decision.Adjudication.Reason = rpc.ReasonInternalFailure
			return judgment(decision, verdicts, internal)
		}
	}
	for i, item := range cobs {
		if SourceCause(obs[i], false) != nil {
			unavailableSourceVerdict(&verdicts[i], obs[i])
			if reason, cause := localRefusal(obs[i]); cause != nil {
				decision.Adjudication.Reason = reason
				return judgment(decision, verdicts, cause)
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
		return judgment(decision, verdicts, nil)
	}
	return judgment(decision, verdicts, noValidResponse("pending canonical", len(obs)))
}

// Resolve is the common completion boundary for built-in and custom engines.
// Snapshot facts before Judge so an engine cannot rewrite the inputs used to
// check its own verdicts. Only this boundary derives source and fault views.
func Resolve(engine ReadEngine, snapshot *Corroboration, pendingLocal bool, items []SlotObservation) (Outcome, error) {
	return resolve(engine, snapshot, pendingLocal, items, nil)
}

// Resolve checks live inputs against the invocation's fixed membership. Slot
// order can differ from member order when the pool forwards a request.
func (basis Basis) Resolve(engine ReadEngine, pendingLocal bool, items []SlotObservation) (Outcome, error) {
	return resolve(engine, &basis.Corroboration, pendingLocal, items, &basis)
}

func resolve(engine ReadEngine, snapshot *Corroboration, pendingLocal bool, items []SlotObservation, basis *Basis) (Outcome, error) {
	facts := slotSources(items)
	rule := snapshot
	if snapshot != nil {
		frozen := *snapshot
		rule = &frozen
	}
	outcome, err := engine.Judge(rule, pendingLocal, items)
	return completeOutcome(outcome, err, facts, basis)
}

func completeOutcome(outcome Outcome, err error, facts []rpc.SourceSummary, basis *Basis) (Outcome, error) {
	ledger, contractErr := outcome.validate(facts)
	if contractErr == nil && basis != nil {
		contractErr = basis.checkMembers(ledger.inputs)
	}
	if contractErr != nil {
		failed := UnassessedSources(facts)
		failed.Decision.Adjudication.Reason = rpc.ReasonInternalFailure
		required := outcome.Decision.Adjudication.Required
		if basis != nil {
			required = basis.Required()
		}
		failed.Decision.Adjudication.Required = max(0, required)
		failed.Decision.Faults = append(failed.Decision.Faults, contractErr)
		return failed, errors.Join(contractErr, err)
	}
	outcome.projectOwned(facts, ledger.verdicts)
	return outcome, err
}

func (b Basis) checkMembers(inputs map[string]rpc.SourceSummary) error {
	if len(b.members) != len(inputs) {
		return invalidOutcome("resolution input differs from frozen membership")
	}
	for _, member := range b.members {
		if input, ok := inputs[member.ID]; !ok || member != input.Source {
			return invalidOutcome("resolution input changed a frozen member")
		}
	}
	return nil
}

// ResolveObservations freezes caller parameters once, processes raw observations
// through engine and resolves them once. This standalone replay boundary does
// not select a method plan, apply defaults or establish a reference.
func ResolveObservations(ctx context.Context, engine ReadEngine, snapshot *Corroboration, pendingLocal bool, req rpc.Request, obs []rpc.Observation) (Outcome, error) {
	frozen, err := FreezeRequest(req, RequestLimits{
		MaxBytes: jsonsafe.MaxBodyBytes,
		MaxItems: 2 * jsonsafe.MaxValues,
		MaxDepth: jsonsafe.MaxNestingDepth,
	})
	if err != nil {
		return Outcome{}, err
	}
	req = frozen.Request()
	slots := make([]SlotObservation, len(obs))
	local := pendingLocal || engine.MethodRule().Resolver == RuleResolverLocal || snapshot != nil && snapshot.Mode == rpc.CorroborationForwarded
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
			stopped = slots[i].Value != nil || cause != nil
		}
	}
	return Resolve(engine, snapshot, pendingLocal, slots)
}

// A nil snapshot requests standalone resolution. An explicit zero snapshot
// applies the majority rule with no additional support floor.
func executionRule(snapshot *Corroboration) (rule Corroboration, standalone bool) {
	if snapshot == nil {
		return Corroboration{}, true
	}
	return *snapshot, false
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
