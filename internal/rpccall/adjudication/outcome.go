package adjudication

import (
	"context"
	"errors"
	"fmt"

	"github.com/codermaybe/ethguard/internal/sources/transport"
	"github.com/codermaybe/ethguard/rpc"
)

// SourceFacts projects material-bearing input after its owner has checked the
// Response contract. The projection borrows immutable causes and owns no body.
func SourceFacts(item rpc.Observation) rpc.SourceSummary {
	a := item.Response.Answer
	return rpc.SourceSummary{Attempted: item.Attempted, Source: item.Source, Exchange: item.Response.Exchange,
		Answer: rpc.AnswerSummary{Kind: a.Kind, Cause: a.Cause, Interpretation: a.Interpretation}}
}

func sourceFacts(items []rpc.Observation) []rpc.SourceSummary {
	facts := make([]rpc.SourceSummary, len(items))
	for i, item := range items {
		facts[i] = SourceFacts(item)
	}
	return facts
}

// SourceCause projects a saved refusal without requiring released material.
// Protocol errors become candidates only for an explicitly opted-in resolver.
// Passing false also gives the final health/diagnostic cause of a source.
func SourceCause(source rpc.SourceSummary, includeProtocolError bool) error {
	a := source.Answer
	if err := a.Validate(source.Exchange); err != nil {
		return err
	}
	if source.Exchange.Cause != nil {
		return source.Exchange.Cause
	}
	if a.Interpretation.Cause != nil {
		return a.Interpretation.Cause
	}
	if a.Kind == rpc.AnswerResult || includeProtocolError && a.Kind == rpc.AnswerProtocolError {
		return nil
	}
	if a.Cause != nil {
		return a.Cause
	}
	return rpc.ErrNoResponse
}

// SourceResourceCause borrows the authoritative local resource refusal. A
// protocol answer, upstream HTTP failure, cancellation or internal contract
// failure cannot become an unknown resource vote merely by wrapping a cause.
func SourceResourceCause(source rpc.SourceSummary) error {
	// Protocol-error causes belong to the upstream answer. Only an exchange
	// refusal or an actual local interpretation can leave resource-unknown work.
	if source.Exchange.Cause == nil && (source.Answer.Interpretation.Cause == nil || source.Answer.Interpretation.State == rpc.InterpretationExcluded) {
		return nil
	}
	cause := SourceCause(source, false)
	if source.Answer.Interpretation.State == rpc.InterpretationInternalFailure ||
		errors.Is(cause, rpc.ErrInvalidCanonicalResult) || errors.Is(cause, rpc.ErrInvalidOutcome) ||
		errors.Is(cause, context.Canceled) || errors.Is(cause, context.DeadlineExceeded) ||
		errors.Is(cause, rpc.ErrDecisionComplete) || errors.Is(cause, transport.ErrBoundedReadUnsupported) || source.Exchange.HTTPStatus >= 400 {
		return nil
	}
	if errors.Is(cause, rpc.ErrMemoryBudget) {
		return cause
	}
	return nil
}

// SourceVerdict owns only the resolver's method judgment and relation.
// Communication and protocol facts remain owned by the input Observation.
type SourceVerdict struct {
	Source rpc.SourceRef
	Method rpc.Interpretation
	Kind   rpc.VerdictKind
}

func (v SourceVerdict) Summary(response rpc.Response) rpc.SourceSummary {
	return rpc.SourceSummary{Source: v.Source, Exchange: response.Exchange,
		Answer: rpc.AnswerSummary{Kind: response.Answer.Kind, Cause: response.Answer.Cause, Interpretation: v.Method}, Relation: v.Kind}
}

// Outcome is the mandatory output of every resolver. Verdicts covers every
// input, including sources not reached after a local/forward selection.
// Decision.Sources is a payload-free projection of these same judgments.
type Outcome struct {
	Decision rpc.Decision
	Verdicts []SourceVerdict
}

// Validate rejects incomplete or contradictory resolver output. It never
// attempts a second interpretation of a provider's payload.
func (o Outcome) Validate(obs []rpc.Observation) error {
	if err := validateMaterialObservations(obs); err != nil {
		return err
	}
	return o.ValidateSources(sourceFacts(obs))
}

// Raw/custom resolver boundaries still enforce material presence. This check
// performs no voting/identity validation; that runs once over source facts.
func validateMaterialObservations(obs []rpc.Observation) error {
	for _, item := range obs {
		if err := item.Response.Validate(); err != nil && !errors.Is(err, rpc.ErrNoResponse) {
			return fmt.Errorf("%w: invalid input response: %w", rpc.ErrInvalidOutcome, err)
		}
	}
	return nil
}

// ValidateSources checks outcomes over already-processed, payload-free facts.
func (o Outcome) ValidateSources(obs []rpc.SourceSummary) error {
	_, err := o.validate(obs)
	return err
}

func (o Outcome) validate(obs []rpc.SourceSummary) (outcomeLedger, error) {
	ledger, err := buildOutcomeLedger(o, obs)
	if err == nil {
		err = validateSupportRejectPartition(o, &ledger)
	}
	if err == nil {
		err = validateCandidatesAndAdjudication(o, &ledger)
	}
	return ledger, err
}

type outcomeLedger struct {
	inputs   map[string]rpc.SourceSummary
	verdicts map[string]SourceVerdict
	members  map[string]rpc.VerdictKind
}

func invalidOutcome(reason string) error {
	return fmt.Errorf("%w: %s", rpc.ErrInvalidOutcome, reason)
}

// buildOutcomeLedger performs single-pass ledger construction while running
// predicates 1 (identity & coverage), 2 (per-source facts & prior refusal
// preservation), and 3 (verdict legality).
func buildOutcomeLedger(o Outcome, obs []rpc.SourceSummary) (outcomeLedger, error) {
	inputs, err := validateOutcomeCoverage(o, obs)
	if err != nil {
		return outcomeLedger{}, err
	}
	verdicts := make(map[string]SourceVerdict, len(o.Verdicts))
	for _, v := range o.Verdicts {
		input, exists := inputs[v.Source.ID]
		if _, duplicate := verdicts[v.Source.ID]; !exists || duplicate || input.Source != v.Source {
			return outcomeLedger{}, invalidOutcome("unknown, duplicate or changed source")
		}
		verdicts[v.Source.ID] = v
		if err := validateVerdictFacts(v, input); err != nil {
			return outcomeLedger{}, err
		}
		if err := validateVerdictLegality(v, input); err != nil {
			return outcomeLedger{}, err
		}
	}
	return outcomeLedger{inputs: inputs, verdicts: verdicts}, nil
}

// Predicate 1: identity & coverage.
func validateOutcomeCoverage(o Outcome, obs []rpc.SourceSummary) (map[string]rpc.SourceSummary, error) {
	if o.Decision.Status < rpc.Unknown || o.Decision.Status > rpc.Forwarded || o.Decision.Adjudication.Reason > rpc.ReasonResourceLimit {
		return nil, invalidOutcome("unknown decision status or reason")
	}
	if len(o.Verdicts) != len(obs) {
		return nil, invalidOutcome("source coverage differs from input")
	}
	inputs := make(map[string]rpc.SourceSummary, len(obs))
	for _, item := range obs {
		if item.Source.ID == "" {
			return nil, invalidOutcome("empty input source identity")
		}
		if _, duplicate := inputs[item.Source.ID]; duplicate {
			return nil, invalidOutcome("duplicate input source identity")
		}
		if !item.Attempted && (item.Exchange.Progress != rpc.ExchangeNotStarted || item.Answer.Kind != rpc.AnswerUnassessed) {
			return nil, invalidOutcome("unattempted source carries an exchange or answer")
		}
		inputs[item.Source.ID] = item
	}
	return inputs, nil
}

// Predicate 2: per-source facts & prior refusal preservation.
func validateVerdictFacts(v SourceVerdict, input rpc.SourceSummary) error {
	if v.Kind > rpc.VerdictExcluded || v.Method.State > rpc.InterpretationValidated {
		return invalidOutcome("unknown source relation")
	}
	prior := input.Answer.Interpretation
	if prior.Cause != nil && (v.Method.State != prior.State || v.Method.Cause == nil) {
		return invalidOutcome("resolver overwrote a prior method refusal")
	}
	b := input
	b.Answer.Interpretation = v.Method
	if b.Answer.Validate(b.Exchange) != nil && input.Answer.Validate(input.Exchange) == nil {
		return invalidOutcome("invalid method interpretation")
	}
	return nil
}

// Predicate 3: verdict legality.
func validateVerdictLegality(v SourceVerdict, input rpc.SourceSummary) error {
	b := input
	b.Answer.Interpretation = v.Method
	switch v.Kind {
	case rpc.VerdictSupported, rpc.VerdictDissented:
		if SourceCause(input, true) != nil || SourceCause(b, true) != nil || b.Answer.Interpretation.State != rpc.InterpretationValidated {
			return invalidOutcome("support/dissent without completed method interpretation")
		}
	case rpc.VerdictAbsent:
		if input.Attempted {
			return invalidOutcome("absence after scheduling an attempt")
		}
	case rpc.VerdictExcluded:
		if b.Answer.Interpretation.State != rpc.InterpretationExcluded {
			return invalidOutcome("exclusion without interpretation")
		}
	case rpc.VerdictUnusable:
		if SourceCause(b, false) == nil {
			return invalidOutcome("unusable source has no recorded cause")
		}
	}
	return nil
}

// Predicate 4: support/reject partition consistency.
func validateSupportRejectPartition(o Outcome, ledger *outcomeLedger) error {
	if o.Decision.Adjudication.Basis != len(ledger.inputs) {
		return invalidOutcome("voting basis differs from input membership")
	}
	if o.Decision.Adjudication.Required < 0 || (o.Decision.Adjudication.Reason != rpc.ReasonUnassessed && o.Decision.Adjudication.Required < 1) {
		return invalidOutcome("invalid required support")
	}
	members := make(map[string]rpc.VerdictKind, len(o.Decision.Support)+len(o.Decision.Reject))
	for _, set := range []struct {
		sources []rpc.SourceRef
		kind    rpc.VerdictKind
	}{
		{o.Decision.Support, rpc.VerdictSupported}, {o.Decision.Reject, rpc.VerdictDissented},
	} {
		for _, source := range set.sources {
			if _, duplicate := members[source.ID]; duplicate {
				return invalidOutcome("duplicate supporter or source in both support and dissent")
			}
			if input, exists := ledger.inputs[source.ID]; !exists || input.Source != source || ledger.verdicts[source.ID].Kind != set.kind {
				return invalidOutcome("support/dissent disagrees with source judgment")
			}
			members[source.ID] = set.kind
		}
	}
	for _, v := range o.Verdicts {
		if (v.Kind == rpc.VerdictSupported || v.Kind == rpc.VerdictDissented) && members[v.Source.ID] != v.Kind {
			return invalidOutcome("judged candidate missing from support/dissent")
		}
	}
	ledger.members = members
	return nil
}

// Predicate 5: candidate group & adjudication arithmetic consistency.
func validateCandidatesAndAdjudication(o Outcome, ledger *outcomeLedger) error {
	supportedGroups := 0
	grouped := make(map[string]bool, len(ledger.members))
	for _, group := range o.Decision.Adjudication.Candidates {
		if len(group.Sources) == 0 {
			return invalidOutcome("empty candidate group")
		}
		var relation rpc.VerdictKind
		for i, source := range group.Sources {
			input, exists := ledger.inputs[source.ID]
			kind := ledger.verdicts[source.ID].Kind
			if !exists || source != input.Source || grouped[source.ID] || (kind != rpc.VerdictSupported && kind != rpc.VerdictDissented) {
				return invalidOutcome("duplicate or invalid candidate member")
			}
			if i > 0 && relation != kind {
				return invalidOutcome("candidate group mixes support and dissent")
			}
			relation, grouped[source.ID] = kind, true
		}
		if relation == rpc.VerdictSupported {
			supportedGroups++
			if supportedGroups > 1 {
				return invalidOutcome("support split across multiple candidates")
			}
		}
	}
	for id := range ledger.members {
		if !grouped[id] {
			return invalidOutcome("candidate missing from groups")
		}
	}
	if o.Decision.Adjudication.Reason == rpc.ReasonAccepted && len(o.Decision.Support) < o.Decision.Adjudication.Required {
		return invalidOutcome("acceptance below required support")
	}
	if o.Decision.Status == rpc.Corroborated && len(o.Decision.Support) < 2 {
		return invalidOutcome("corroboration requires distinct supporters")
	}
	if o.Decision.Adjudication.Reason == rpc.ReasonAccepted && o.Decision.Status == rpc.Unknown {
		return invalidOutcome("accepted conclusion without formed status")
	}
	return nil
}

// ProjectSources derives public evidence once from the resolver's judgments.
// Coordinators call Validate first when accepting a custom resolver's output.
func (o *Outcome) ProjectSources(obs []rpc.Observation) {
	o.ProjectSummaries(sourceFacts(obs))
}

// ProjectSummaries derives evidence from the same saved facts used in voting.
func (o *Outcome) ProjectSummaries(obs []rpc.SourceSummary) {
	verdicts := make(map[string]SourceVerdict, len(o.Verdicts))
	for _, verdict := range o.Verdicts {
		verdicts[verdict.Source.ID] = verdict
	}
	owned := make([]rpc.SourceSummary, len(obs))
	copy(owned, obs)
	o.projectOwned(owned, verdicts)
}

// projectOwned transfers an isolated snapshot in the original slot order.
func (o *Outcome) projectOwned(obs []rpc.SourceSummary, verdicts map[string]SourceVerdict) {
	for i := range obs {
		v := verdicts[obs[i].Source.ID]
		obs[i].Answer.Interpretation, obs[i].Relation = v.Method, v.Kind
	}
	o.Decision.Sources = obs
	o.projectSourceFaults()
}

// sourceFaultView marks provider-attributed errors rendered from Sources.
// ProjectSources can safely render again at the coordinator boundary,
// including custom Outcomes, without duplicating errors or comparing arbitrary
// error identities. Resolver-owned faults are preserved while these derived
// views are rebuilt.
type sourceFaultView struct{ rpc.SourceFault }

func (f sourceFaultView) Error() string {
	if f.Source.Name == "" {
		return fmt.Sprintf("source %q: response: %v", f.Source.ID, f.Err)
	}
	return fmt.Sprintf("source %q (%s): response: %v", f.Source.Name, f.Source.ID, f.Err)
}

func (f sourceFaultView) Unwrap() error { return f.Err }

type internalSourceFaultView struct {
	source rpc.SourceRef
	err    error
}

func (f internalSourceFaultView) Error() string {
	if f.source.Name == "" {
		return fmt.Sprintf("internal response handoff from %q: %v", f.source.ID, f.err)
	}
	return fmt.Sprintf("internal response handoff from %q (%s): %v", f.source.Name, f.source.ID, f.err)
}

func (f internalSourceFaultView) Unwrap() error { return f.err }

// internalSourceFailure reports a coordinator or adapter contract failure. It
// remains in the source observation and call-level faults, but is not attributed
// to the provider through Decision.SourceFaults.
func internalResponseCause(cause error) bool {
	return errors.Is(cause, rpc.ErrInvalidOutcome) || errors.Is(cause, rpc.ErrInvalidCanonicalResult) || errors.Is(cause, rpc.ErrInvalidResponseState)
}

func internalSourceFailure(source rpc.SourceSummary) bool {
	if err := source.Answer.Validate(source.Exchange); err != nil && internalResponseCause(err) {
		return true
	}
	if source.Answer.Interpretation.State == rpc.InterpretationInternalFailure {
		return true
	}
	if internalResponseCause(source.Exchange.Cause) {
		return true
	}
	// An excluded protocol answer carries its upstream cause in the method
	// projection so the resolver can explain why it was not selected. That
	// projection is still provider protocol evidence, not local corruption.
	if !(source.Answer.Kind == rpc.AnswerProtocolError && source.Answer.Interpretation.State == rpc.InterpretationExcluded) && internalResponseCause(source.Answer.Interpretation.Cause) {
		return true
	}
	// A valid protocol answer owns its Cause chain. A provider error may wrap an
	// application sentinel without turning the answer into local corruption;
	// structural handoff failures are already exposed through Response.Validate
	// or the interpretation state above.
	return source.Answer.Kind != rpc.AnswerProtocolError && internalResponseCause(source.Answer.Cause)
}

// projectSourceFaults rebuilds the derived views; source facts remain in Sources.
func (o *Outcome) projectSourceFaults() {
	o.Decision.SourceFaults = nil
	faults := make([]error, 0, len(o.Decision.Faults))
	for _, fault := range o.Decision.Faults {
		// Only this owner's direct projections are replaceable. An enclosing
		// diagnostic may carry independent coordinator context or joined causes.
		_, providerProjection := fault.(sourceFaultView)         //nolint:errorlint // Direct owner marker; wrapped diagnostics remain independent.
		_, internalProjection := fault.(internalSourceFaultView) //nolint:errorlint // Direct owner marker; wrapped diagnostics remain independent.
		if !providerProjection && !internalProjection {
			faults = append(faults, fault)
		}
	}
	o.Decision.Faults = faults
	for _, source := range o.Decision.Sources {
		if errors.Is(source.Exchange.Cause, rpc.ErrDecisionComplete) || errors.Is(source.Answer.Interpretation.Cause, rpc.ErrDecisionComplete) {
			continue
		}
		cause := source.Exchange.Cause
		if cause == nil {
			cause = source.Answer.Interpretation.Cause
		}
		if cause == nil {
			cause = source.Answer.Cause
		}
		if internalSourceFailure(source) {
			if source.Attempted && cause != nil {
				o.Decision.Faults = append(o.Decision.Faults, internalSourceFaultView{source: source.Source, err: cause})
			}
			continue
		}
		if source.Relation != rpc.VerdictUnusable && source.Relation != rpc.VerdictAbsent && source.Exchange.Cause == nil && source.Answer.Kind != rpc.AnswerMissing && source.Answer.Kind != rpc.AnswerInvalid {
			continue
		}
		if cause == nil {
			continue
		}
		o.Decision.SourceFaults = append(o.Decision.SourceFaults, rpc.SourceFault{Source: source.Source, Err: cause})
		if source.Attempted {
			o.Decision.Faults = append(o.Decision.Faults, sourceFaultView{rpc.SourceFault{Source: source.Source, Err: cause}})
		}
	}
}

func (o Outcome) VerdictFor(id string) (SourceVerdict, bool) {
	for _, verdict := range o.Verdicts {
		if verdict.Source.ID == id {
			return verdict, true
		}
	}
	return SourceVerdict{}, false
}

func sourceRefLess(left, right rpc.SourceRef) bool {
	if left.ID != right.ID {
		return left.ID < right.ID
	}
	return left.Name < right.Name
}

func sortSourceVerdicts(verdicts []SourceVerdict) {
	for i := 1; i < len(verdicts); i++ {
		for j := i; j > 0 && sourceRefLess(verdicts[j].Source, verdicts[j-1].Source); j-- {
			verdicts[j], verdicts[j-1] = verdicts[j-1], verdicts[j]
		}
	}
}

func initialSourceVerdicts(obs []rpc.SourceSummary) []SourceVerdict {
	out := make([]SourceVerdict, len(obs))
	for i, item := range obs {
		out[i] = SourceVerdict{Source: item.Source, Method: item.Answer.Interpretation}
		if !item.Attempted {
			out[i].Kind = rpc.VerdictAbsent
		}
	}
	return out
}

func unavailableSourceVerdict(v *SourceVerdict, response rpc.SourceSummary) {
	if v.Kind == rpc.VerdictAbsent {
		return
	}
	switch {
	case response.Answer.Interpretation.State == rpc.InterpretationExcluded:
		v.Kind = rpc.VerdictExcluded
	default:
		v.Kind = rpc.VerdictUnusable
	}
}

func rejectVerdict(v *SourceVerdict, cause error) {
	state := rpc.InterpretationRejected
	if errors.Is(cause, rpc.ErrInvalidCanonicalResult) || errors.Is(cause, rpc.ErrInvalidOutcome) {
		state = rpc.InterpretationInternalFailure
	}
	v.Method = rpc.Interpretation{State: state, Cause: cause}
	v.Kind = rpc.VerdictUnusable
}

// selectSingleSource records a single-source acceptance consistently across
// the source's verdict, Decision.Support, and Decision.Adjudication.Candidates.
func selectSingleSource(decision *rpc.Decision, verdict *SourceVerdict, source rpc.SourceRef, status rpc.Status) {
	verdict.Kind = rpc.VerdictSupported
	verdict.Method = rpc.Interpretation{State: rpc.InterpretationValidated}
	decision.Status = status
	decision.Support = []rpc.SourceRef{source}
	decision.Adjudication.Reason = rpc.ReasonAccepted
	decision.Adjudication.Candidates = []rpc.CandidateGroup{{Sources: decision.Support}}
}

// applyCandidateVerdicts updates verdicts in O(n) from canonical Support and Reject lists.
func applyCandidateVerdicts(verdicts []SourceVerdict, support, reject []rpc.SourceRef) {
	kinds := make(map[string]rpc.VerdictKind, len(support)+len(reject))
	for _, source := range support {
		kinds[source.ID] = rpc.VerdictSupported
	}
	for _, source := range reject {
		kinds[source.ID] = rpc.VerdictDissented
	}
	for i := range verdicts {
		if kind, ok := kinds[verdicts[i].Source.ID]; ok {
			verdicts[i].Kind = kind
			verdicts[i].Method = rpc.Interpretation{State: rpc.InterpretationValidated}
		}
	}
}

func judgment(decision rpc.Decision, verdicts []SourceVerdict, err error) (Outcome, error) {
	if errors.Is(err, rpc.ErrInvalidCanonicalResult) || errors.Is(err, rpc.ErrInvalidOutcome) {
		decision.Adjudication.Reason = rpc.ReasonInternalFailure
	}
	return Outcome{Decision: decision, Verdicts: verdicts}, err
}

// UnassessedOutcome preserves a collected round before a resolver runs. It uses
// scheduling facts for absence and never evaluates or votes on candidate bytes.
func UnassessedOutcome(obs []rpc.Observation) Outcome { return UnassessedSources(sourceFacts(obs)) }

// UnassessedSources preserves frozen member facts before adjudication.
func UnassessedSources(obs []rpc.SourceSummary) Outcome {
	verdicts := initialSourceVerdicts(obs)
	for i, input := range obs {
		v := &verdicts[i]
		switch {
		case !input.Attempted:
			v.Kind = rpc.VerdictAbsent
		case v.Method.State == rpc.InterpretationInternalFailure:
		case v.Method.State == rpc.InterpretationExcluded:
			v.Kind = rpc.VerdictExcluded
		case SourceCause(input, true) != nil:
			v.Kind = rpc.VerdictUnusable
		}
	}
	outcome := Outcome{Decision: rpc.Decision{Adjudication: rpc.Adjudication{Basis: len(obs)}}, Verdicts: verdicts}
	outcome.ProjectSummaries(obs)
	return outcome
}
