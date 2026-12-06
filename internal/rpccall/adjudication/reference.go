package adjudication

import (
	"encoding/hex"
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

// ApplyReferenceDefault consumes the pipeline's owned JSON semantics. Null in
// any Go representation has already become nil. It is idempotent and does not
// modify the input parameter slice.
func (p ReadPlan) ApplyReferenceDefault(req rpc.Request) rpc.Request {
	if !p.ReferenceDefaultNeeded(req) {
		return req
	}
	pos := p.Reference.Positions[0]
	params := append([]any(nil), req.Params...)
	if pos == len(params) {
		params = append(params, p.Reference.DefaultTag)
	} else {
		params[pos] = p.Reference.DefaultTag
	}
	return rpc.Request{Method: req.Method, Params: params}
}

// ReferenceDefaultNeeded reports an actual default insertion on owned JSON,
// allowing the pipeline to retain an unchanged snapshot without comparing trees.
func (p ReadPlan) ReferenceDefaultNeeded(req rpc.Request) bool {
	if p.Reference.DefaultTag == "" || len(p.Reference.Positions) != 1 || (p.Reference.Kind != ReferenceShapeHashAt && p.Reference.Kind != ReferenceShapeHeightAt) {
		return false
	}
	pos := p.Reference.Positions[0]
	return pos >= 0 && pos <= len(req.Params) && (pos == len(req.Params) || req.Params[pos] == nil)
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
		return "", fmt.Errorf("reference: missing established evidence: %w", rpc.ErrReferenceRequired)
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
		return "", fmt.Errorf("reference: missing established evidence: %w", rpc.ErrReferenceRequired)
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

// movingTags is the anchor-rewrite set: latest, safe, and finalized. It is
// not the spelling authority for every block reference in the repo. The
// other spellings stay local on purpose:
//
//   - methods.validateEIP1898Object / isMovingTag: same three tags are
//     anchored; pending remains local, earliest selects fixed height zero.
//   - methods.pendingTag: pending only, including case, JSON, and
//     {blockNumber: pending}. RejectPending uses rpc.IsPendingReference,
//     which recognizes that same pending shape.
//   - the facade's toBlockNumArg (and the typed BlockReceipts reference
//     prep): Geth negative numbers (-1 pending, -2 latest, -3 finalized,
//     -4 safe, -5 earliest as 0x0). Typed BlockByNumber(-1) is rejected in
//     blockByNegativeNumber and never reaches this set.
//
// Do not fold these into one cross-package table: pending is not a moving
// tag, and earliest is an explicit height for some entry points.
var movingTags = map[string]bool{
	"latest":    true,
	"safe":      true,
	"finalized": true,
}

func anchorRule(kind string, positions []int) string {
	if len(positions) == 0 {
		return kind
	}
	parts := make([]string, len(positions))
	for i, pos := range positions {
		parts[i] = strconv.Itoa(pos)
	}
	return kind + "@" + strings.Join(parts, ",")
}

func anchorFieldsRule(pos int, fields []string) string {
	return "height@" + strconv.Itoa(pos) + "." + strings.Join(fields, ",")
}

// ReferencePurpose distinguishes a business pin from a standalone query that
// promises a corroborated anchor. Both consume the same establishment round.
type ReferencePurpose uint8

const (
	ReferencePurposeBusiness ReferencePurpose = iota
	ReferencePurposeStandaloneAnchor
)

// ValidateReferenceEvidence is the shared admissibility rule for established
// references. A business pin may use Forwarded evidence only on the invocation's
// frozen singleton basis; standalone anchors always require corroboration.
// Height has already been decoded by establishment, where a missing or invalid
// number is rejected. Zero is a valid genesis height, not an absence marker.
func ValidateReferenceEvidence(purpose ReferencePurpose, basis Basis, tag string, ref rpc.ReferenceEvidence) error {
	if !EvidenceServesTag(ref, tag) {
		return fmt.Errorf("anchor: %w", rpc.ErrReferenceRequired)
	}
	switch purpose {
	case ReferencePurposeStandaloneAnchor:
		if ref.Status == rpc.Corroborated {
			return nil
		}
	case ReferencePurposeBusiness:
		switch basis.Corroboration.Mode {
		case rpc.CorroborationMajority, rpc.CorroborationUnanimity:
			if ref.Status == rpc.Corroborated {
				return nil
			}
		case rpc.CorroborationForwarded:
			if ref.Status != rpc.Forwarded || basis.Corroboration.Floor != 0 || basis.Size() != 1 {
				break
			}
			member := basis.Members[0]
			if member.ID == "" || ref.Adjudication.Basis != 1 || ref.Adjudication.Required != 1 || ref.Adjudication.Reason != rpc.ReasonAccepted ||
				len(ref.Participants) != 1 || ref.Participants[0] != member ||
				len(ref.Support) != 1 || ref.Support[0] != member || len(ref.Reject) != 0 {
				return fmt.Errorf("anchor: forwarded reference does not match the frozen source: %w", rpc.ErrGuaranteeNotMet)
			}
			if len(ref.Hash) != 66 || !strings.HasPrefix(ref.Hash, "0x") {
				return fmt.Errorf("anchor: invalid forwarded reference hash: %w", rpc.ErrMalformedResponse)
			}
			var decoded [32]byte
			if _, err := hex.Decode(decoded[:], []byte(ref.Hash[2:])); err != nil {
				return fmt.Errorf("anchor: invalid forwarded reference hash: %w", rpc.ErrMalformedResponse)
			}
			return nil
		}
	default:
		return fmt.Errorf("anchor: unknown reference purpose: %w", rpc.ErrInvalidRequest)
	}
	return fmt.Errorf("anchor: reference does not meet the required guarantee: %w", rpc.ErrGuaranteeNotMet)
}
