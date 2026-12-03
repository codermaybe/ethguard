package adjudication

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/codermaybe/ethguard/rpc"
)

// ReferenceShape names the request shape that carries a block reference.
type ReferenceShape string

const (
	ReferenceShapeNone           ReferenceShape = ""
	ReferenceShapeHashAt         ReferenceShape = "hash-at"
	ReferenceShapeHeightAt       ReferenceShape = "height-at"
	ReferenceShapeHeightFieldsAt ReferenceShape = "height-fields-at"
)

// ReferenceSpec declares where a request needs a shared block identity. Declaring is
// all a method does: the aggregator establishes the reference through the
// reference stage on the invocation's frozen basis, and PrepareWithReference
// rewrites from the established evidence. A zero spec means the method never
// needs a reference. See docs/design/codebase-topology.md.
type ReferenceSpec struct {
	// ImplicitTag binds inclusion/presence reads whose wire request has no
	// block selector. HashMethod selects an equivalent immutable wire method.
	ImplicitTag string
	HashMethod  string
	Kind        ReferenceShape
	Positions   []int
	ParamPos    int
	Fields      []string
	// EIP1898 marks the object form {blockNumber: tag} accepted at the
	// single anchored position, rewritten to {blockHash}.
	EIP1898 bool
	// DefaultTag supplies a declared optional reference before validation and
	// establishment. It applies only to one positional reference, when absent
	// or nil; other methods retain their existing parameter behavior.
	DefaultTag string
}

// PendingMode declares a method's pending handling at one position.
type PendingMode string

const (
	PendingNone    PendingMode = ""
	PendingObserve PendingMode = "local-observation"
	PendingRefuse  PendingMode = "local-reject"
)

// PendingSpec is one method's pending declaration.
type PendingSpec struct {
	Mode PendingMode
	Pos  int
}

// WorkloadClass describes a method's owned work shape. It declares neither
// admission nor a byte amount; runtime derives those from its private policy.
type WorkloadClass uint8

const (
	WorkloadUnspecified WorkloadClass = iota
	// WorkloadQuantityNoParams declares a strict canonical quantity with no
	// parameters, reference, dependencies, custom preparation or projection.
	WorkloadQuantityNoParams
	WorkloadSmall
	WorkloadDynamic
	WorkloadHeavy
)

// ReadPlan is the explicit execution plan of one read method: the facts the
// fixed phase pipeline reads, and the resolver value those facts select. The
// plan carries method-owned preparation, processing and binding hooks and the declared
// reference and pending shapes; the generic rewrite, requirement, and rule
// projections below are the only code that executes them, so the declared
// facts and the executed behavior cannot drift apart.
//
// While collecting, pure Evaluate may inspect saved per-source processing
// facts repeatedly. Final resolution consumes those facts once after the
// observation cutoff; evaluation never reruns method processing or commits
// delivery material.
type ReadPlan struct {
	Method string
	// Workload is the method-owned shape used for internal resource admission.
	Workload     WorkloadClass
	RequestFacts func(rpc.Request) (WorkloadFacts, error)

	// Normalize is the method's standalone comparison-key function. Diagnostics
	// and public helpers use it independently of the execution route.
	Normalize func(json.RawMessage) (string, error)

	// Resolver declares raw execution and may expose a saved-processing seam.
	// Canonical declares processed-input execution. Exactly one is executable.
	Resolver  Resolver
	Canonical *CanonicalRead

	// Reference declares where the request needs a shared block identity. A zero
	// value means the read never needs a reference.
	Reference ReferenceSpec
	// Pending declares the pending column the method-rule index records.
	Pending PendingSpec
	// PendingReject, when non-nil, is the local rejection the pipeline runs
	// in the Validate / Prepare phase: a pending spelling at the declared
	// position fails the read before any establishment or upstream contact.
	// A method whose own validate hook owns its pending rejection leaves
	// this nil; the Pending column still records the declared semantics.
	PendingReject func(rpc.Request) error

	// Prepare validates and prepares an owned request before establishment.
	// It must preserve Method and must not mutate the caller's request.
	// Later phases consume the returned request, including any frozen inputs.
	Prepare        func(context.Context, rpc.Request) (rpc.Request, error)
	PrepareBounded func(context.Context, rpc.Request, RequestLimits, *ProcessingScope) (rpc.Request, error)
	// Read performs a source-local composite read at an established reference.
	// Bind checks path-dependent result facts after ordinary object admission.
	Read             func(context.Context, rpc.Request, *rpc.ReferenceEvidence, rpc.AdmissionCaller) (json.RawMessage, error)
	Bind             func(context.Context, rpc.Request, *rpc.ReferenceEvidence, json.RawMessage, rpc.AdmissionCaller) error
	ProjectReference func(rpc.ReferenceEvidence) (json.RawMessage, error)

	// ProjectorID names the runtime-bound observation projector. The plan
	// never carries a factory; the runtime binds the projector by method.
	ProjectorID string
}

// CanonicalRead pairs a method processor with a resolver that consumes only
// processed observations. It carries no raw admission or encoding fallback.
type CanonicalRead struct {
	Process  CanonicalProcessor
	Resolver CanonicalOutcomeResolver
}

// ResolvePending selects the first usable processed result in frozen member
// order. Pending answers describe independent source-local states, so even
// matching values remain Selected. No raw normalizer, processor or encoder is
// invoked, and later sources retain their unassessed verdicts.
func (c CanonicalRead) ResolvePending(cobs []CanonicalObservation) (Outcome, error) {
	obs := make([]rpc.SourceSummary, len(cobs))
	for i, item := range cobs {
		obs[i] = item.Summary()
	}
	verdicts := initialSourceVerdicts(obs)
	decision := rpc.Decision{Adjudication: rpc.Adjudication{Basis: len(obs), Required: 1, Reason: rpc.ReasonNoCandidate}}
	// Pairing defects are internal even when they occur after the first
	// usable slot. Checking the handoff does not assess provider payloads.
	for _, item := range cobs {
		if _, err := CanonicalFromSummary(item.Summary(), item.Result()); err != nil {
			return completeSourceOutcome(obs, decision, verdicts, err)
		}
		if _, internal := sourceLocalRefusal(item.Summary()); internal != nil {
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
		verdicts[i].Kind = rpc.VerdictSupported
		verdicts[i].Method = rpc.Interpretation{State: rpc.InterpretationValidated}
		decision.Status = rpc.Selected
		decision.Value = item.Result().Value()
		decision.Provenance = item.Result().Evidence()
		decision.Support = []rpc.SourceRef{obs[i].Source}
		decision.Adjudication.Reason = rpc.ReasonAccepted
		decision.Adjudication.Candidates = []rpc.CandidateGroup{{Sources: decision.Support}}
		return completeSourceOutcome(obs, decision, verdicts, nil)
	}
	return completeSourceOutcome(obs, decision, verdicts, noValidResponse("pending canonical", len(obs)))
}

// ValidateExecution rejects missing or mixed contracts before network work.
func (p ReadPlan) ValidateExecution() error {
	if err := p.validateWorkload(); err != nil {
		return err
	}
	if p.Canonical != nil {
		if p.Resolver != nil || p.Canonical.Process == nil || p.Canonical.Resolver == nil {
			return fmt.Errorf("rpc: invalid canonical execution for %q: %w", p.Method, rpc.ErrInvalidReadPlan)
		}
		return nil
	}
	if p.Resolver == nil {
		return fmt.Errorf("rpc: read plan for %q has no resolver: %w", p.Method, rpc.ErrInvalidReadPlan)
	}
	if p.Pending.Mode == PendingObserve && p.Normalize == nil {
		return fmt.Errorf("rpc: pending read %q has no normalizer: %w", p.Method, rpc.ErrInvalidReadPlan)
	}
	return nil
}

// validateWorkload checks the original compiled plan, before the invocation
// derives a canonical processing route from its strict resolver. This first
// workload excludes arbitrary hooks that could allocate or issue dependencies.
func (p ReadPlan) validateWorkload() error {
	switch p.Workload {
	case WorkloadUnspecified:
		return nil
	case WorkloadSmall, WorkloadDynamic, WorkloadHeavy:
		if p.RequestFacts == nil || p.Prepare != nil && p.PrepareBounded == nil {
			return fmt.Errorf("rpc: workload lacks bounded request facts/preparation for %q: %w", p.Method, rpc.ErrInvalidReadPlan)
		}
		return nil
	case WorkloadQuantityNoParams:
		ref := p.Reference
		if ref.Kind != ReferenceShapeNone || ref.ImplicitTag != "" || ref.HashMethod != "" ||
			len(ref.Positions) != 0 || ref.ParamPos != 0 || len(ref.Fields) != 0 || ref.EIP1898 || ref.DefaultTag != "" ||
			p.Pending != (PendingSpec{}) || p.PendingReject != nil || p.Prepare != nil || p.PrepareBounded != nil || p.Read != nil ||
			p.Bind != nil || p.ProjectReference != nil || p.ProjectorID != "" || p.Canonical != nil || p.Normalize == nil {
			return fmt.Errorf("rpc: quantity workload has unsupported hooks or reference for %q: %w", p.Method, rpc.ErrInvalidReadPlan)
		}
		rules, ok := p.Resolver.(MethodRuleSource)
		if !ok {
			return fmt.Errorf("rpc: quantity workload has no resolver rule for %q: %w", p.Method, rpc.ErrInvalidReadPlan)
		}
		rule := rules.MethodRule()
		if rule.Resolver != RuleResolverStrict || rule.CompareKind != RuleCompareQuantity ||
			rule.KeySource != RuleKeyCanonicalBytes || rule.Result != RuleResultCanonical {
			return fmt.Errorf("rpc: quantity workload requires strict canonical quantities for %q: %w", p.Method, rpc.ErrInvalidReadPlan)
		}
		return nil
	default:
		return fmt.Errorf("rpc: unknown workload class for %q: %w", p.Method, rpc.ErrInvalidReadPlan)
	}
}

// Corroborating reports the execution contract's fixed-basis capability.
// Canonical execution always corroborates; raw execution uses the resolver's
// corroborated entry point as its only capability declaration.
func (p ReadPlan) Corroborating() bool {
	if p.Canonical != nil {
		return true
	}
	_, ok := p.Resolver.(CorroboratingResolver)
	return ok
}

// ApplyReferenceDefault materializes an optional positional reference without
// changing the caller's parameter slice. It is idempotent and method-agnostic.
func (p ReadPlan) ApplyReferenceDefault(req rpc.Request) rpc.Request {
	if p.Reference.DefaultTag == "" || len(p.Reference.Positions) != 1 || (p.Reference.Kind != ReferenceShapeHashAt && p.Reference.Kind != ReferenceShapeHeightAt) {
		return req
	}
	pos := p.Reference.Positions[0]
	if pos < 0 || pos > len(req.Params) || (pos < len(req.Params) && req.Params[pos] != nil) {
		return req
	}
	params := append([]any(nil), req.Params...)
	if pos == len(params) {
		params = append(params, p.Reference.DefaultTag)
	} else {
		params[pos] = p.Reference.DefaultTag
	}
	return rpc.Request{Method: req.Method, Params: params}
}

// ReferenceRequirement reports the moving tag or fixed height this request
// needs, and whether establishment is needed at all. The
// derivation and the rewrite in PrepareWithReference read the same
// declaration, so a position either declares and rewrites or does neither.
// Distinct moving range endpoints carry separate requirements on the same basis.
func (p ReadPlan) ReferenceRequirement(req rpc.Request) (rpc.ReferenceRequest, bool) {
	req = p.ApplyReferenceDefault(req)
	if p.Reference.ImplicitTag != "" {
		return referenceValue(p.Reference.ImplicitTag)
	}
	if p.Reference.EIP1898 {
		// A hand-assembled plan can declare EIP1898 without a position: the
		// compiled-plan validator rejects that combination, but this seam
		// owns the runtime half of the guard. With no position to carry the
		// object, no request can need an anchor here.
		if len(p.Reference.Positions) == 0 {
			return rpc.ReferenceRequest{}, false
		}
		pos := p.Reference.Positions[0]
		if pos < 0 || pos >= len(req.Params) {
			return rpc.ReferenceRequest{}, false
		}
		if obj, ok := req.Params[pos].(map[string]any); ok {
			// The object must compose before its tag can declare a need: an
			// invalid object is the rewrite's local rejection, and a read
			// that would reject locally never establishes. Explicit hashes and
			// pending need no reference; numeric heights and earliest do.
			_, _, _, err := rpc.ValidateEIP1898Object(req.Method, obj)
			if err != nil {
				return rpc.ReferenceRequest{}, false
			}
			return referenceValue(obj["blockNumber"])
		}
		// A string at the position belongs to the anchored layer below.
	}
	switch p.Reference.Kind {
	case ReferenceShapeHashAt, ReferenceShapeHeightAt:
		var selected rpc.ReferenceRequest
		needed := false
		for _, pos := range p.Reference.Positions {
			if pos < 0 || pos >= len(req.Params) {
				continue
			}
			request, ok := referenceValue(req.Params[pos])
			if ok && needed && request != selected {
				return rpc.ReferenceRequest{}, false
			}
			if ok {
				selected, needed = request, true
			}
		}
		return selected, needed
	case ReferenceShapeHeightFieldsAt:
		return p.fieldsRequirement(req)
	}
	return rpc.ReferenceRequest{}, false
}

func referenceValue(value any) (rpc.ReferenceRequest, bool) {
	spelling, ok := value.(string)
	if !ok {
		return rpc.ReferenceRequest{}, false
	}
	lower := strings.ToLower(spelling)
	if movingTags[lower] {
		return rpc.ReferenceRequest{Kind: rpc.ReferenceKindForTag(lower)}, true
	}
	if lower == "earliest" {
		return rpc.ReferenceRequest{Kind: rpc.ReferenceHeight}, true
	}
	if len(spelling) == 66 {
		return rpc.ReferenceRequest{}, false // an explicit block hash
	}
	if height, err := rpc.ParseHexQuantity(spelling); err == nil {
		return rpc.ReferenceRequest{Kind: rpc.ReferenceHeight, Height: height}, true
	}
	return rpc.ReferenceRequest{}, false
}

// fieldsRequirement mirrors the field-anchoring declaration: a missing bound
// inherits an explicit moving tag or defaults to latest. A blockHash pin needs
// no establishment; different moving range bounds retain separate evidence.
func (p ReadPlan) fieldsRequirement(req rpc.Request) (rpc.ReferenceRequest, bool) {
	if p.Reference.ParamPos < 0 || p.Reference.ParamPos >= len(req.Params) {
		return rpc.ReferenceRequest{}, false
	}
	obj, ok := req.Params[p.Reference.ParamPos].(map[string]any)
	if !ok {
		return rpc.ReferenceRequest{}, false
	}
	if _, pinned := obj["blockHash"]; pinned {
		return rpc.ReferenceRequest{}, false
	}
	if len(p.Reference.Fields) == 0 {
		return rpc.ReferenceRequest{}, false
	}
	// Missing bounds inherit the other explicit moving level, otherwise
	// latest. An explicit lower height needs no independent reference; its
	// identity is established by walking the frozen upper endpoint's path.
	values := make([]any, len(p.Reference.Fields))
	defaultTag := "latest"
	for _, field := range p.Reference.Fields {
		if tag, ok := obj[field].(string); ok && movingTags[strings.ToLower(tag)] {
			defaultTag = strings.ToLower(tag)
			break
		}
	}
	for i, field := range p.Reference.Fields {
		values[i] = obj[field]
		if _, ok := obj[field]; !ok {
			values[i] = defaultTag
		}
	}
	end, ok := referenceValue(values[len(values)-1])
	if !ok {
		return rpc.ReferenceRequest{}, false
	}
	start, hasStart := referenceValue(values[0])
	if hasStart && start.Kind != rpc.ReferenceHeight && start != end {
		start.RangeEnd = &end
		return start, true
	}
	return end, true
}

// PrepareWithReference rewrites one request for fan-out. The established
// reference evidence arrives as a value — the plan never establishes, reads
// no context, and holds no network callback. Basis carries the invocation's
// frozen members and corroboration rule; refOK is false when the
// read declared no establishment. The returned pin is the block reference the
// rewrite introduced (empty for reads that rewrote nothing, including
// pending shapes), so projection records the security-relevant pin.
//
// The EIP-1898 object form is validated and rewritten before string positions are
// considered, invalid objects fail locally with ErrInvalidRequest before any
// upstream contact, and established evidence that does not serve the
// request's tag fails the read the way a missing reference would.
func (p ReadPlan) PrepareWithReference(req rpc.Request, ref rpc.ReferenceEvidence, refOK bool, basis Basis) (rpc.Request, string, error) {
	req = p.ApplyReferenceDefault(req)
	// The copy preserves the parameter list's shape in both directions: nil
	// stays nil (no params member on the wire), and an empty list stays
	// empty (and marshals as [] on the wire), never collapsing to nil.
	var params []any
	if req.Params != nil {
		params = make([]any, len(req.Params))
		copy(params, req.Params)
	}
	if p.Reference.EIP1898 {
		// Same empty-declaration guard as ReferenceRequirement: a
		// hand-assembled EIP1898 plan without positions carries no object,
		// so the anchored layer below sees the same absence.
		if len(p.Reference.Positions) == 0 {
			return rpc.Request{Method: req.Method, Params: params}, "", nil
		}
		pos := p.Reference.Positions[0]
		if pos >= 0 && pos < len(params) {
			if obj, ok := params[pos].(map[string]any); ok {
				return p.prepareEIP1898Object(req.Method, params, pos, obj, ref, refOK, basis)
			}
			// Strings and anything else belong to the anchored layer below.
		}
		// An out-of-range position cannot carry an object; the anchored layer
		// below sees the same absence.
	}
	switch p.Reference.Kind {
	case ReferenceShapeHashAt, ReferenceShapeHeightAt:
		return p.prepareStringPositions(req, params, ref, refOK, basis)
	case ReferenceShapeHeightFieldsAt:
		return p.prepareHeightFields(req, params, ref, refOK, basis)
	}
	return rpc.Request{Method: req.Method, Params: params}, "", nil
}

// prepareEIP1898Object validates one EIP-1898 object at pos and rewrites it
// when it carries a moving or numeric blockNumber. An explicit hash and pending
// pass through untouched; contradictory or malformed objects
// fail locally before any upstream contact.
func (p ReadPlan) prepareEIP1898Object(method string, params []any, pos int, obj map[string]any, ref rpc.ReferenceEvidence, refOK bool, basis Basis) (rpc.Request, string, error) {
	pinned, _, _, err := rpc.ValidateEIP1898Object(method, obj)
	if err != nil {
		return rpc.Request{}, "", err
	}
	requirement, needAnchor := referenceValue(obj["blockNumber"])
	if !needAnchor {
		// Explicit or pending pin: complete, untouched.
		return rpc.Request{Method: method, Params: params}, "", nil
	}
	hash, err := servingReferenceHash(ref, refOK, requirement.Spelling(), basis)
	if err != nil {
		return rpc.Request{}, "", err
	}
	params[pos] = rpc.EIP1898Rewrite(hash, pinned)
	return rpc.Request{Method: method, Params: params}, hash, nil
}

// prepareStringPositions rewrites moving tags and fixed heights at declared string
// positions: hash methods rewrite to the anchor hash, height methods to the
// anchor height spelled as a hex quantity. Explicit hashes and pending pass
// through untouched; contradictory single-reference positions fail locally.
func (p ReadPlan) prepareStringPositions(req rpc.Request, params []any, ref rpc.ReferenceEvidence, refOK bool, basis Basis) (rpc.Request, string, error) {
	_, err := singleAnchorTag(req.Method, params, p.Reference.Positions)
	if err != nil {
		return rpc.Request{}, "", err
	}
	need, needed := p.ReferenceRequirement(req)
	if !needed {
		return rpc.Request{Method: req.Method, Params: params}, "", nil
	}
	anchorTag := need.Spelling()
	spell, err := servingReferenceSpelling(p.Reference.Kind, ref, refOK, anchorTag, basis)
	if err != nil {
		return rpc.Request{}, "", err
	}
	for _, pos := range p.Reference.Positions {
		if pos < 0 || pos >= len(params) {
			continue
		}
		if _, ok := referenceValue(params[pos]); ok {
			if p.Reference.EIP1898 && p.Reference.Kind == ReferenceShapeHashAt {
				params[pos] = rpc.EIP1898Rewrite(spell, false)
			} else {
				params[pos] = spell
			}
		}
	}
	return rpc.Request{Method: req.Method, Params: params}, spell, nil
}

// prepareHeightFields rewrites named string fields of the object parameter at
// paramPos to the established height — and defaults them to it when absent,
// since a provider's implicit default is a moving tag in field clothing. A
// blockHash pin excludes the range fields: coexisting bounds are
// contradictory input and fail locally; a pin without range fields is
// complete and passes untouched.
func (p ReadPlan) prepareHeightFields(req rpc.Request, params []any, ref rpc.ReferenceEvidence, refOK bool, basis Basis) (rpc.Request, string, error) {
	pos := p.Reference.ParamPos
	if pos < 0 || pos >= len(params) {
		return rpc.Request{Method: req.Method, Params: params}, "", nil
	}
	obj, ok := params[pos].(map[string]any)
	if !ok {
		// Not an object (hash-pin form, malformed): upstream judges.
		return rpc.Request{Method: req.Method, Params: params}, "", nil
	}
	if _, pinned := obj["blockHash"]; pinned {
		for _, field := range p.Reference.Fields {
			if _, present := obj[field]; present {
				return rpc.Request{}, "", fmt.Errorf("rpc: %s mixes blockHash with %q: %w", req.Method, field, rpc.ErrInvalidRequest)
			}
		}
		return rpc.Request{Method: req.Method, Params: params}, "", nil
	}
	requirement, needed := p.fieldsRequirement(req)
	if !needed {
		return rpc.Request{Method: req.Method, Params: params}, "", nil
	}
	if !refOK {
		return rpc.Request{}, "", rpc.ErrReferenceRequired
	}
	if err := ValidateReferenceEvidence(ReferencePurposeBusiness, basis, requirement.Spelling(), ref); err != nil {
		return rpc.Request{}, "", err
	}
	if requirement.RangeEnd != nil {
		if ref.RangeEnd == nil {
			return rpc.Request{}, "", rpc.ErrReferenceRequired
		}
		if err := ValidateReferenceEvidence(ReferencePurposeBusiness, basis, requirement.RangeEnd.Spelling(), *ref.RangeEnd); err != nil {
			return rpc.Request{}, "", err
		}
		if ref.Height > ref.RangeEnd.Height {
			return rpc.Request{}, "", fmt.Errorf("%w: range begins after its frozen upper endpoint", rpc.ErrInvalidRequest)
		}
	}
	filtered := make(map[string]any, len(obj))
	for key, value := range obj {
		filtered[key] = value
	}
	rewritten := false
	for i, field := range p.Reference.Fields {
		value, present := filtered[field]
		tag, isString := value.(string)
		if !present || (isString && movingTags[strings.ToLower(tag)]) {
			selected := ref
			if requirement.RangeEnd != nil && i == len(p.Reference.Fields)-1 {
				selected = *ref.RangeEnd
			}
			filtered[field] = "0x" + strconv.FormatUint(selected.Height, 16)
			rewritten = true
		}
	}
	// Numeric lower bounds keep their exact spelling, but cannot exceed the
	// resolved moving upper endpoint.
	lower, lowerOK := referenceValue(filtered[p.Reference.Fields[0]])
	upper, upperOK := referenceValue(filtered[p.Reference.Fields[len(p.Reference.Fields)-1]])
	if lowerOK && upperOK && lower.Kind == rpc.ReferenceHeight && upper.Kind == rpc.ReferenceHeight && lower.Height > upper.Height {
		return rpc.Request{}, "", fmt.Errorf("%w: fromBlock is greater than toBlock", rpc.ErrInvalidRequest)
	}
	params[pos] = filtered
	if !rewritten {
		return rpc.Request{Method: req.Method, Params: params}, "", nil
	}
	return rpc.Request{Method: req.Method, Params: params}, "0x" + strconv.FormatUint(ref.Height, 16), nil
}

// servingReferenceHash is the hash spelling of the establishment contract:
// the established evidence must serve the tag on the frozen invocation basis.
func servingReferenceHash(ref rpc.ReferenceEvidence, refOK bool, tag string, basis Basis) (string, error) {
	if !refOK {
		return "", fmt.Errorf("anchor: missing anchor function")
	}
	if err := ValidateReferenceEvidence(ReferencePurposeBusiness, basis, tag, ref); err != nil {
		return "", err
	}
	return ref.Hash, nil
}

// servingReferenceSpelling is the same contract in the shape the declared
// reference kind rewrites with: hash kinds take the hash, height kinds take
// the height spelled as a hex quantity.
func servingReferenceSpelling(kind ReferenceShape, ref rpc.ReferenceEvidence, refOK bool, tag string, basis Basis) (string, error) {
	if !refOK {
		return "", fmt.Errorf("anchor: missing anchor function")
	}
	if err := ValidateReferenceEvidence(ReferencePurposeBusiness, basis, tag, ref); err != nil {
		return "", err
	}
	if kind == ReferenceShapeHeightAt || kind == ReferenceShapeHeightFieldsAt {
		return "0x" + strconv.FormatUint(ref.Height, 16), nil
	}
	return ref.Hash, nil
}

// EvidenceServesTag reports whether established reference evidence serves a
// read that rides tag: each level keeps its meaning, so safe never reuses
// latest's evidence and vice versa. latest rides as the default reference
// and records no tag.
func EvidenceServesTag(ref rpc.ReferenceEvidence, tag string) bool {
	if height, err := rpc.ParseHexQuantity(tag); err == nil {
		return ref.Height == height && strings.EqualFold(ref.Tag, tag)
	}
	kind := rpc.ReferenceKindForTag(tag)
	if kind == rpc.ReferenceLatest {
		return ref.Tag == "" || strings.EqualFold(ref.Tag, string(rpc.ReferenceLatest))
	}
	return strings.EqualFold(ref.Tag, string(kind))
}

// singleAnchorTag names the one moving tag present at the positions, or
// rejects two different tags: mixed moving tags are a request error, never
// an interchange.
func singleAnchorTag(method string, params []any, positions []int) (string, error) {
	anchorTag := ""
	for _, pos := range positions {
		if pos < 0 || pos >= len(params) {
			continue
		}
		if tag, ok := params[pos].(string); ok && movingTags[strings.ToLower(tag)] {
			lowered := strings.ToLower(tag)
			if anchorTag != "" && anchorTag != lowered {
				return "", fmt.Errorf("rpc: %s mixes moving tags %q and %q: %w", method, anchorTag, lowered, rpc.ErrInvalidRequest)
			}
			anchorTag = lowered
		}
	}
	return anchorTag, nil
}

// PendingRejectAt returns the standard local pending rejection for one
// parameter position, failing the read before reference establishment or
// an upstream call. Methods that observe pending instead never install it.
func PendingRejectAt(pos int, method string) func(rpc.Request) error {
	return func(req rpc.Request) error {
		if pos < 0 || pos >= len(req.Params) {
			return nil
		}
		if rpc.IsPendingReference(req.Params[pos]) {
			return fmt.Errorf("rpc: pending is not supported for %s: %w", method, rpc.ErrInvalidRequest)
		}
		return nil
	}
}

// MethodRule projects the method-rule index row from the plan's declared
// facts and the resolver's own rule. The resolver fills Resolver,
// CompareKind, KeySource, and Result; the plan fills Anchor, BlockRef, and
// Pending from its declarations.
func (p ReadPlan) MethodRule() MethodRule {
	rule := MethodRule{}
	if p.Canonical != nil {
		if source, ok := p.Canonical.Resolver.(MethodRuleSource); ok {
			rule = source.MethodRule()
		}
	} else if source, ok := p.Resolver.(MethodRuleSource); ok {
		rule = source.MethodRule()
	}
	switch p.Reference.Kind {
	case ReferenceShapeHashAt:
		rule.Anchor = anchorRule("hash", p.Reference.Positions)
	case ReferenceShapeHeightAt:
		rule.Anchor = anchorRule("height", p.Reference.Positions)
	case ReferenceShapeHeightFieldsAt:
		rule.Anchor = anchorFieldsRule(p.Reference.ParamPos, p.Reference.Fields)
	}
	if p.Reference.EIP1898 {
		rule.BlockRef = RuleBlockRefEIP1898
	}
	switch p.Pending.Mode {
	case PendingObserve:
		rule.Pending = RulePendingLocalObservation
	case PendingRefuse:
		rule.Pending = RulePendingLocalReject
	}
	return rule
}
