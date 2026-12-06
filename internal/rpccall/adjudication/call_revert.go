package adjudication

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/codermaybe/ethguard/rpc"
)

const (
	callDimensionExecution = "execution"
	callDimensionData      = "data"
)

// NewCallRevertResolver resolves eth_call on two dimensions. Execution
// (a successful result versus a revert, including distinct successful
// return data) is one comparison. Revert data is abstainable: missing and
// JSON null are non-assertions, not empty bytes. A concrete data cluster
// that misses quorum, or any concrete split in unanimity mode, is deleted
// from one admitted payload and kept only as audit evidence. Generic Strict
// is a different resolver and stays single-key.
func NewCallRevertResolver(normalize func(json.RawMessage) (string, error), opts ...StrictOption) Resolver {
	cfg := strictConfig{}
	for _, opt := range opts {
		opt(&cfg)
	}
	p := callRevertFunc{normalize: normalize, includeRPCError: cfg.includeRPCError, encode: cfg.encode}
	if cfg.modeSet || cfg.floorSet {
		p.fallback = &Corroboration{Mode: cfg.mode, Floor: cfg.floor}
	}
	return p
}

type callRevertFunc struct {
	normalize       func(json.RawMessage) (string, error)
	fallback        *Corroboration
	includeRPCError bool
	encode          CanonicalEncoder
}

func (p callRevertFunc) IncludeRPCError() bool { return p.includeRPCError }

// MethodRule reports the call-revert resolver and its coarse comparison-key
// class. Revert-data states stay out of the index. This method does not
// participate in Normalize or Resolve.
func (p callRevertFunc) MethodRule() MethodRule {
	return MethodRule{Resolver: RuleResolverCallRevert, CompareKind: RuleCompareMethodSpecific, Result: resultRule(p.encode)}
}

func (p callRevertFunc) CanonicalValue(raw json.RawMessage) (json.RawMessage, error) {
	return encodeCanonicalValue(p.encode, raw)
}

func (p callRevertFunc) Resolve(obs []rpc.Observation) (Outcome, error) {
	if p.fallback != nil {
		return p.outcome(*p.fallback, false, obs)
	}
	return p.outcome(Corroboration{}, true, obs)
}

func (p callRevertFunc) ResolveCorroborated(c Corroboration, obs []rpc.Observation) (Outcome, error) {
	return p.outcome(c, false, obs)
}

func (p callRevertFunc) outcome(c Corroboration, validAnswersOnly bool, obs []rpc.Observation) (Outcome, error) {
	decision, verdicts, err := p.adjudicated(c, validAnswersOnly, obs)
	return completeOutcome(obs, decision, verdicts, err)
}

// adjudicated is the shared core of every resolution entry: admit, rank the
// execution groups, decide, and classify each source once. validAnswersOnly
// requires all usable execution answers to agree without a fixed-basis floor;
// it applies only when Resolve has no construction-time corroboration options.
func (p callRevertFunc) adjudicated(c Corroboration, validAnswersOnly bool, obs []rpc.Observation) (rpc.Decision, []SourceVerdict, error) {
	admitted, skipped, err := p.admit(obs)
	return p.adjudicateSaved(c, validAnswersOnly, sourceFacts(obs), admitted, skipped, err, true)
}

// adjudicateSaved is the single execution/data kernel. Evaluation reads saved
// facts; only final resolution constructs mutable delivery material.
func (p callRevertFunc) adjudicateSaved(c Corroboration, validAnswersOnly bool, obs []rpc.SourceSummary, admitted []callAnswer, skipped []skippedAnswer, err error, material bool) (rpc.Decision, []SourceVerdict, error) {
	required := c.Required(len(obs))
	if validAnswersOnly || c.Mode == rpc.CorroborationForwarded {
		required = 1
	}
	if err != nil {
		return rpc.Decision{Status: rpc.Unknown, Adjudication: rpc.Adjudication{Basis: len(obs), Required: c.Required(len(obs)), Reason: rpc.ReasonInternalFailure}}, verdictsFromSources(obs, nil, nil, skipped), err
	}
	refusals := resourceRefusals(obs, skipped)
	if len(admitted) == 0 {
		decision := rpc.Decision{Adjudication: rpc.Adjudication{Basis: len(obs), Required: c.Required(len(obs)), Reason: rpc.ReasonNoCandidate}}
		cause := noValidResponse("call", len(obs))
		switch {
		case refusals.internal != nil:
			decision.Adjudication.Reason, cause = rpc.ReasonInternalFailure, refusals.internal
		case len(refusals.causes) > 0:
			decision.Adjudication.Required = required
			decision.Adjudication.Reason, cause = rpc.ReasonResourceLimit, refusals.err()
		}
		return decision, verdictsFromSources(obs, nil, nil, skipped), cause
	}
	ranked := rankCallExecutions(admitted)
	winner := ranked[0]
	rejected := flattenCall(ranked[1:])
	verdicts := callExecutionVerdicts(obs, winner, rejected, skipped)
	rep := winner[0]
	decision := rpc.Decision{
		Representative: rep.source,
		Support:        sourcesOf(winner),
		Reject:         sourcesOf(rejected),
		Adjudication:   rpc.Adjudication{Basis: len(obs), Required: required, Reason: rpc.ReasonAccepted},
	}
	for _, group := range ranked {
		decision.Adjudication.Candidates = append(decision.Adjudication.Candidates, rpc.CandidateGroup{Sources: sourcesOf(group)})
	}
	// Check canonical consistency before choosing any outcome, but defer all
	// delivery copies until execution and protected data are known to be stable.
	var canonical []json.RawMessage
	if rep.success && p.encode != nil {
		canonical = make([]json.RawMessage, len(winner))
		for i := range winner {
			canonical[i] = winner[i].canonical
		}
		if cerr := checkCanonical(canonical); cerr != nil {
			decision.Faults = append(decision.Faults, cerr)
			return decision, verdicts, cerr
		}
	}
	if refusals.internal != nil {
		decision.Adjudication.Reason = rpc.ReasonInternalFailure
		return decision, verdicts, refusals.internal
	}
	resourceReason := resourceConclusion(c, validAnswersOnly, required, len(ranked), len(winner), len(refusals.causes))
	if resourceReason != rpc.ReasonUnassessed {
		decision.Adjudication.Reason = resourceReason
		decision.Dimensions = []rpc.DimensionEvidence{callDimension(callDimensionExecution, decision.Support, decision.Reject, nil, false)}
		if resourceReason == rpc.ReasonConflictingCandidates {
			return decision, verdicts, fmt.Errorf("call: known execution split cannot be repaired: %w", rpc.ErrConflict)
		}
		return decision, verdicts, refusals.err()
	}
	var failed error
	switch {
	case validAnswersOnly && len(ranked) != 1:
		decision.Adjudication.Reason = rpc.ReasonConflictingCandidates
		failed = fmt.Errorf("call: %d disagreeing execution values: %w", len(ranked), rpc.ErrConflict)
	case !validAnswersOnly && c.Mode == rpc.CorroborationUnanimity && len(ranked) > 1:
		decision.Adjudication.Reason = rpc.ReasonConflictingCandidates
		failed = fmt.Errorf("call: %d disagreeing execution values: %w", len(ranked), rpc.ErrConflict)
	case !validAnswersOnly && len(winner) < required:
		cause := rpc.ErrInsufficientSupport
		decision.Adjudication.Reason = rpc.ReasonInsufficientSupport
		if len(ranked) > 1 {
			cause, decision.Adjudication.Reason = rpc.ErrConflict, rpc.ReasonConflictingCandidates
		}
		failed = fmt.Errorf("call: required support %d, winning execution %d of %d voting members: %w", required, len(winner), len(obs), cause)
	case c.Mode == rpc.CorroborationForwarded:
		decision.Status = rpc.Forwarded
	case len(winner) == 1:
		decision.Status = rpc.Selected
	default:
		decision.Status = rpc.Corroborated
	}
	if failed != nil || rep.success || decision.Status == rpc.Selected || decision.Status == rpc.Forwarded {
		if material {
			decision.Provenance = bytes.Clone(rep.evidence)
			decision.Revert = cloneRevertContext(rep.revert)
			if len(canonical) > 0 {
				// The immutable parts passed checkCanonical before adjudication.
				decision.Value = bytes.Clone(canonical[0])
			} else {
				decision.Value = bytes.Clone(rep.value)
			}
		}
		if failed != nil {
			decision.Dimensions = []rpc.DimensionEvidence{callDimension(callDimensionExecution, decision.Support, decision.Reject, nil, false)}
		} else {
			decision.Dimensions = callExecutionDimensions(decision, winner)
		}
		return decision, verdicts, failed
	}
	decision, err = projectRevertData(c, validAnswersOnly, len(obs), decision, winner, refusals, material)
	return decision, verdicts, err
}

// callAnswer is one admitted observation. Successful canonical bytes identify
// execution; without an encoder, execution retains the normalizer key. Reverts
// share one execution key, while data and abstain record their data dimension.
type callAnswer struct {
	source rpc.SourceRef
	CallResult
}

// CallResult owns the method facts produced once for an eth_call observation.
// It has no source identity: the invocation's member slot owns that association.
// Its private bytes are borrowed by evaluation and copied only for delivery.
type CallResult struct {
	value     json.RawMessage
	evidence  json.RawMessage
	canonical json.RawMessage
	// The digest only selects a bucket; canonical bytes decide equality and order.
	executionDigest [sha256.Size]byte
	execution       string
	data            string
	abstain         bool
	success         bool
	revert          *rpc.RevertContext
}

// callExecutionVerdicts classifies each observed source on the execution
// dimension: winning group supported, losing groups dissented, and every
// answer that failed admission unusable with its own cause.
func callExecutionVerdicts(obs []rpc.SourceSummary, winner, rejected []callAnswer, skipped []skippedAnswer) []SourceVerdict {
	supported := make(map[string]struct{}, len(winner))
	for _, answer := range winner {
		supported[answer.source.ID] = struct{}{}
	}
	dissented := make(map[string]struct{}, len(rejected))
	for _, answer := range rejected {
		dissented[answer.source.ID] = struct{}{}
	}
	return verdictsFromSources(obs, supported, dissented, skipped)
}

// admit turns observations into call answers, recording every answer that
// could not enter adjudication as a skipped one. A "response" cause is
// classification-only — the raw transport error stays out of the resolver's
// fault list because the coordinator attributes those — and "encode" /
// "normalize" causes are fault-worthy through skippedFaults, the same shape
// the resolve paths have always produced.
func (p callRevertFunc) admit(obs []rpc.Observation) ([]callAnswer, []skippedAnswer, error) {
	var skipped []skippedAnswer
	seen := make(map[string]int, len(obs))
	var admitted []callAnswer
	for i, item := range obs {
		id := item.Source.ID
		if id == "" {
			return nil, skipped, missingIdentity("call", "observation", i)
		}
		if first, dup := seen[id]; dup {
			return nil, skipped, duplicateIdentity("call", "observation", id, first, i)
		}
		seen[id] = i
		answer, cause, err := p.processCall(item)
		if err != nil {
			skipped = append(skipped, skippedAnswer{source: item.Source, cause: cause, err: err})
			continue
		}
		admitted = append(admitted, answer)
	}
	return admitted, skipped, nil
}

// processCall is the sole Normalize/Encode path for one source, shared by the
// standalone resolver and the receiving coordinator's saved-input route.
func (p callRevertFunc) processCall(item rpc.Observation) (callAnswer, string, error) {
	value, err := item.Response.Candidate(p.includeRPCError)
	if err != nil {
		return callAnswer{}, "response", err
	}
	return p.processCallValue(item, value)
}

// processCallValue also serves pending-local selection after Candidate has
// preserved the protocol kind and material without serializing it twice.
func (p callRevertFunc) processCallValue(item rpc.Observation, value json.RawMessage) (callAnswer, string, error) {
	var canonical json.RawMessage
	if p.encode != nil {
		encoded, err := p.encode(value)
		if err != nil && (item.Response.Answer.Kind == rpc.AnswerResult || !errors.Is(err, rpc.ErrNotCanonicalScalar)) {
			if errors.Is(err, rpc.ErrNotCanonicalScalar) {
				err = fmt.Errorf("%w: %w", rpc.ErrMalformedResponse, err)
			}
			return callAnswer{}, "encode", err
		}
		if err == nil {
			canonical = encoded
		}
	}
	flat, err := p.normalize(value)
	if err != nil {
		return callAnswer{}, "normalize", err
	}
	answer, err := classifyCall(item.Source, value, item.Evidence, flat)
	if err != nil {
		return callAnswer{}, "normalize", err
	}
	if answer.success != (item.Response.Answer.Kind == rpc.AnswerResult) {
		return callAnswer{}, "normalize", fmt.Errorf("%w: call comparison does not match protocol answer kind", rpc.ErrMalformedResponse)
	}
	if !answer.success {
		// Candidate already established a real protocol error. Context is an
		// authoritative response fact, not a second case-insensitive JSON view.
		protocol := item.Response.Answer.RPCError
		answer.revert = &rpc.RevertContext{Code: protocol.Code, Message: protocol.Message}
	}
	if answer.success && p.encode != nil {
		if len(canonical) == 0 {
			return callAnswer{}, "encode", rpc.ErrNotCanonicalScalar
		}
		answer.canonical = bytes.Clone(canonical)
		answer.executionDigest = sha256.Sum256(answer.canonical)
		// Do not retain the full normalizer key alongside the canonical body.
		answer.execution = ""
		// Successful execution returns these same bytes. Retaining the raw
		// spelling beside them would add a second response body per member.
		answer.value = answer.canonical
	}
	return answer, "", nil
}

func classifyCall(source rpc.SourceRef, value, evidence json.RawMessage, flat string) (callAnswer, error) {
	answer := callAnswer{
		source:     source,
		CallResult: CallResult{value: value, evidence: evidence},
	}
	switch {
	case strings.HasPrefix(flat, "ok|"):
		answer.execution = flat
		answer.success = true
	case flat == "reverted|missing" || flat == "reverted|null":
		answer.execution = "reverted"
		answer.abstain = true
		answer.data = flat
	case strings.HasPrefix(flat, "reverted|"):
		answer.execution = "reverted"
		answer.data = strings.TrimPrefix(flat, "reverted|")
	default:
		return callAnswer{}, fmt.Errorf("call: unrecognized comparison %q", flat)
	}
	return answer, nil
}

// projectRevertData applies rule 4e to a corroborated revert. Abstainers stay
// in the voting denominator and out of data Reject. Concrete data is returned
// only when its own cluster meets the invocation quorum; otherwise the
// protected Value loses the data field and the bytes move to Evidence. Error
// code/message remain in RevertContext rather than Value.
func projectRevertData(c Corroboration, validAnswersOnly bool, voters int, decision rpc.Decision, winner []callAnswer, refusals localRefusals, material bool) (rpc.Decision, error) {
	concrete, abstain := dataSplit(winner)
	decision.Status = rpc.Corroborated
	execution := callDimension(callDimensionExecution, decision.Support, decision.Reject, nil, true)
	if len(concrete) == 0 {
		rep := winner[0]
		decision.Representative = rep.source
		decision.Dimensions = []rpc.DimensionEvidence{
			execution,
			callDimension(callDimensionData, nil, nil, sourcesOf(abstain), false),
		}
		if revertDataResourceSensitive(c, validAnswersOnly, voters, nil, len(refusals.causes)) {
			decision.Status, decision.Adjudication.Reason = rpc.Unknown, rpc.ReasonResourceLimit
			return decision, refusals.err()
		}
		if material {
			decision.Value, decision.DeletedFields = withoutData(rep)
			decision.Revert = cloneRevertContext(rep.revert)
			decision.Provenance = bytes.Clone(rep.evidence)
		}
		return decision, nil
	}
	ranked := rankCallAnswers(concrete, func(a callAnswer) string { return a.data })
	dataWinner := ranked[0]
	dataRejected := flattenCall(ranked[1:])
	returned := revertDataReturned(c, validAnswersOnly, voters, ranked)
	// With concrete data the representative always comes from dataWinner,
	// including the branch that withholds data from the delivered value.
	rep := dataWinner[0]
	decision.Representative = rep.source
	decision.Dimensions = []rpc.DimensionEvidence{
		execution,
		callDimension(callDimensionData, sourcesOf(dataWinner), sourcesOf(dataRejected), sourcesOf(abstain), returned),
	}
	if revertDataResourceSensitive(c, validAnswersOnly, voters, ranked, len(refusals.causes)) {
		decision.Status, decision.Adjudication.Reason = rpc.Unknown, rpc.ReasonResourceLimit
		return decision, refusals.err()
	}
	if material {
		decision.Revert = cloneRevertContext(rep.revert)
		if returned {
			decision.Value = revertValue(rep.value)
			decision.Provenance = bytes.Clone(rep.evidence)
		} else {
			decision.Value, decision.DeletedFields = withoutData(rep)
			decision.Provenance = withheldRevertData(dataWinner)
		}
	}
	return decision, nil
}

// revertDataResourceSensitive checks whether local unknowns could change the
// protected data projection. Missing/null and upstream failures never add votes.
func revertDataResourceSensitive(c Corroboration, direct bool, voters int, ranked [][]callAnswer, local int) bool {
	if local == 0 {
		return false
	}
	if direct || c.Mode == rpc.CorroborationUnanimity {
		if len(ranked) > 1 {
			return false
		}
		if revertDataReturned(c, direct, voters, ranked) {
			return true
		}
	} else if revertDataReturned(c, direct, voters, ranked) {
		return false
	}
	required := c.Required(voters)
	if direct {
		required = 2
	}
	known := 0
	if len(ranked) > 0 {
		known = len(ranked[0])
	}
	// known=0 also checks whether the unknowns could form a new data value.
	return known+local >= required
}

func revertDataReturned(c Corroboration, validAnswersOnly bool, voters int, ranked [][]callAnswer) bool {
	if len(ranked) == 0 {
		return false
	}
	if validAnswersOnly || c.Mode == rpc.CorroborationUnanimity {
		if len(ranked) != 1 {
			return false
		}
	}
	if validAnswersOnly {
		return len(ranked[0]) >= 2
	}
	return len(ranked[0]) >= c.Required(voters)
}

func callExecutionDimensions(decision rpc.Decision, winner []callAnswer) []rpc.DimensionEvidence {
	dims := []rpc.DimensionEvidence{
		callDimension(callDimensionExecution, decision.Support, decision.Reject, nil, true),
	}
	if len(winner) == 0 || winner[0].success {
		return dims
	}
	concrete, abstain := dataSplit(winner)
	returned := len(concrete) > 0
	dims = append(dims, callDimension(callDimensionData, sourcesOf(concrete), nil, sourcesOf(abstain), returned))
	return dims
}

func callDimension(name string, support, reject, abstain []rpc.SourceRef, returned bool) rpc.DimensionEvidence {
	return rpc.DimensionEvidence{Name: name, Support: support, Reject: reject, Abstain: abstain, Returned: returned}
}

func dataSplit(answers []callAnswer) (concrete, abstain []callAnswer) {
	for _, answer := range answers {
		if answer.abstain {
			abstain = append(abstain, answer)
			continue
		}
		concrete = append(concrete, answer)
	}
	return concrete, abstain
}

// rankCallExecutions borrows saved canonical bodies instead of retaining a
// string copy as a map key. Digest collisions never merge distinct executions;
// ties use the original comparison bytes, independent of digest or arrival order.
func rankCallExecutions(answers []callAnswer) [][]callAnswer {
	type bucketKey struct {
		digest    [sha256.Size]byte
		length    int
		execution string // Only no-encoder and revert keys; empty for canonical success.
	}
	buckets := make(map[bucketKey][]int)
	var ranked [][]callAnswer
	for _, answer := range answers {
		key := bucketKey{digest: answer.executionDigest, length: len(answer.canonical), execution: answer.execution}
		group := -1
		for _, index := range buckets[key] {
			if bytes.Equal(answer.canonical, ranked[index][0].canonical) {
				group = index
				break
			}
		}
		if group < 0 {
			group = len(ranked)
			ranked = append(ranked, nil)
			buckets[key] = append(buckets[key], group)
		}
		ranked[group] = append(ranked[group], answer)
	}
	sort.Slice(ranked, func(i, j int) bool {
		if len(ranked[i]) != len(ranked[j]) {
			return len(ranked[i]) > len(ranked[j])
		}
		left, right := ranked[i][0], ranked[j][0]
		if len(left.canonical) == 0 && len(right.canonical) == 0 {
			return left.execution < right.execution
		}
		leftKey, rightKey := left.canonical, right.canonical
		if len(leftKey) == 0 {
			leftKey = []byte(left.execution)
		}
		if len(rightKey) == 0 {
			rightKey = []byte(right.execution)
		}
		return bytes.Compare(leftKey, rightKey) < 0
	})
	return ranked
}

func rankCallAnswers(answers []callAnswer, key func(callAnswer) string) [][]callAnswer {
	groups := map[string][]callAnswer{}
	for _, answer := range answers {
		k := key(answer)
		groups[k] = append(groups[k], answer)
	}
	keys := make([]string, 0, len(groups))
	for k := range groups {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		if len(groups[keys[i]]) != len(groups[keys[j]]) {
			return len(groups[keys[i]]) > len(groups[keys[j]])
		}
		return keys[i] < keys[j]
	})
	ranked := make([][]callAnswer, 0, len(keys))
	for _, k := range keys {
		ranked = append(ranked, groups[k])
	}
	return ranked
}

func flattenCall(groups [][]callAnswer) []callAnswer {
	var out []callAnswer
	for _, group := range groups {
		out = append(out, group...)
	}
	return out
}

func sourcesOf(answers []callAnswer) []rpc.SourceRef {
	if len(answers) == 0 {
		return nil
	}
	out := make([]rpc.SourceRef, len(answers))
	for i, answer := range answers {
		out[i] = answer.source
	}
	return out
}

func withoutData(answer callAnswer) (json.RawMessage, []string) {
	var fields map[string]json.RawMessage
	_ = json.Unmarshal(answer.value, &fields)
	if _, present := fields["data"]; present {
		return json.RawMessage(`{}`), []string{"data"}
	}
	return json.RawMessage(`{}`), nil
}

func revertValue(raw json.RawMessage) json.RawMessage {
	// Core contains only adjudicated fields, never aliases or vendor context
	// that a downstream case-insensitive decoder could revive as protected data.
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) == nil {
		if data, ok := fields["data"]; ok {
			value := canonicalRevertData(data)
			out := make(json.RawMessage, 0, len(value)+len(`{"data":}`))
			out = append(out, `{"data":`...)
			out = append(out, value...)
			return append(out, '}')
		}
	}
	return json.RawMessage(`{}`)
}

// canonicalRevertData renders the accepted data projection in one spelling.
// Hex bytes are lowercased; a non-hex JSON value is re-marshaled compactly.
// This keeps Decision.Value independent of the representative source's
// spelling without changing the data comparison key (which already
// canonicalizes the same distinctions before adjudication).
func canonicalRevertData(raw json.RawMessage) json.RawMessage {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return append(json.RawMessage(nil), raw...)
	}
	if bytes.Equal(trimmed, []byte("null")) {
		return json.RawMessage("null")
	}
	var text string
	if err := json.Unmarshal(trimmed, &text); err == nil {
		if strings.EqualFold(text, "0x") {
			encoded, _ := json.Marshal("0x")
			return encoded
		}
		if len(text) >= 4 && strings.EqualFold(text[:2], "0x") && len(text[2:])%2 == 0 {
			if _, err := hex.DecodeString(text[2:]); err == nil {
				encoded, _ := json.Marshal("0x" + strings.ToLower(text[2:]))
				return encoded
			}
		}
		encoded, _ := json.Marshal(text)
		return encoded
	}
	// The comparison key already reduced non-string data through the same
	// generic decode; reuse that spelling so Value cannot follow the
	// representative's whitespace, key order, or numeric formatting.
	var value any
	if err := json.Unmarshal(trimmed, &value); err == nil {
		if encoded, err := json.Marshal(value); err == nil {
			return encoded
		}
	}
	return append(json.RawMessage(nil), trimmed...)
}

func cloneRevertContext(value *rpc.RevertContext) *rpc.RevertContext {
	if value == nil {
		return nil
	}
	clone := *value
	return &clone
}

// withheldRevertData records the data the representative withheld. Only that
// one source's data is kept; the other concrete answers stay out of the
// evidence so it cannot splice sources together.
func withheldRevertData(answers []callAnswer) json.RawMessage {
	type item struct {
		Source string          `json:"source"`
		Data   json.RawMessage `json:"data"`
	}
	body := struct {
		Withheld []item `json:"withheld_revert_data"`
	}{}
	answer := answers[0]
	var fields map[string]json.RawMessage
	if json.Unmarshal(answer.value, &fields) == nil {
		if data, ok := fields["data"]; ok {
			body.Withheld = append(body.Withheld, item{
				Source: answer.source.ID,
				Data:   append(json.RawMessage(nil), data...),
			})
		}
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return nil
	}
	return raw
}

// ProcessedCallResolver is eth_call's optional saved-input seam. Processing
// belongs to the receiving coordinator; EvaluateCall and ResolveCall never
// invoke a normalizer or encoder. Standalone Resolver entry points remain valid.
type ProcessedCallResolver interface {
	ProcessCall(rpc.Observation) CallObservation
	EvaluateCall(Corroboration, []CallObservation) (rpc.Decision, error)
	ResolveCall(Corroboration, []CallObservation) (Outcome, error)
}

// CallObservation is a temporary read-only view of one member slot. The slot
// owns source/response facts; Result contains only the saved method facts.
// A nil Result denotes an unavailable, rejected, or not-yet-processed member.
type CallObservation struct {
	Source rpc.SourceSummary
	Result *CallResult
}

// ProcessCall records ordinary source refusals in Interpretation. Internal
// contract failures remain explicitly internal, never a provider rejection.
// The compact success view may be installed only after same-source Bind ends.
func (p callRevertFunc) ProcessCall(item rpc.Observation) CallObservation {
	out := CallObservation{Source: SourceFacts(item)}
	if err := item.Response.Validate(); err != nil && !errors.Is(err, rpc.ErrNoResponse) {
		out.Source.Answer.Interpretation = rpc.Interpretation{State: rpc.InterpretationInternalFailure, Cause: fmt.Errorf("%w: invalid source response: %w", rpc.ErrInvalidOutcome, err)}
		return out
	}
	answer, cause, err := p.processCall(item)
	if err != nil {
		if errors.Is(err, rpc.ErrInvalidCanonicalResult) || errors.Is(err, rpc.ErrInvalidOutcome) {
			out.Source.Answer.Interpretation = rpc.Interpretation{State: rpc.InterpretationInternalFailure, Cause: err}
		} else {
			verdict := verdictsFromSources([]rpc.SourceSummary{SourceFacts(item)}, nil, nil, []skippedAnswer{{source: item.Source, cause: cause, err: err}})[0]
			out.Source.Answer.Interpretation = verdict.Method
		}
		return out
	}
	out.Result = &answer.CallResult
	out.Source.Answer.Interpretation = rpc.Interpretation{State: rpc.InterpretationValidated}
	return out
}

func (p callRevertFunc) EvaluateCall(c Corroboration, items []CallObservation) (rpc.Decision, error) {
	obs, admitted, skipped, err := savedCallInputs(items)
	decision, _, err := p.adjudicateSaved(c, false, obs, admitted, skipped, err, false)
	return decision, err
}

func (p callRevertFunc) ResolveCall(c Corroboration, items []CallObservation) (Outcome, error) {
	obs, admitted, skipped, err := savedCallInputs(items)
	decision, verdicts, err := p.adjudicateSaved(c, false, obs, admitted, skipped, err, true)
	return completeSourceOutcome(obs, decision, verdicts, err)
}

func savedCallInputs(items []CallObservation) ([]rpc.SourceSummary, []callAnswer, []skippedAnswer, error) {
	obs := make([]rpc.SourceSummary, len(items))
	for i, item := range items {
		obs[i] = item.Source
	}
	var admitted []callAnswer
	var skipped []skippedAnswer
	seen := make(map[string]int, len(items))
	for i, item := range items {
		source := item.Source.Source
		if source.ID == "" {
			return obs, admitted, skipped, missingIdentity("call", "observation", i)
		}
		if first, duplicate := seen[source.ID]; duplicate {
			return obs, admitted, skipped, duplicateIdentity("call", "observation", source.ID, first, i)
		}
		seen[source.ID] = i
		response := item.Source
		cause := SourceCause(response, true)
		if response.Answer.Interpretation.State == rpc.InterpretationInternalFailure {
			return obs, admitted, skipped, cause
		}
		if cause != nil {
			if item.Result != nil {
				return obs, admitted, skipped, fmt.Errorf("failed call observation %q carries processed facts: %w", source.ID, rpc.ErrInvalidCanonicalResult)
			}
			skipped = append(skipped, skippedAnswer{source: source, cause: "response", err: cause})
			continue
		}
		if item.Result == nil {
			return obs, admitted, skipped, fmt.Errorf("successful call observation %q has no processed facts: %w", source.ID, rpc.ErrInvalidCanonicalResult)
		}
		admitted = append(admitted, callAnswer{source: source, CallResult: *item.Result})
	}
	return obs, admitted, skipped, nil
}
