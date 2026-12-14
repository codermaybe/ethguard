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
// reference stage on the invocation's frozen basis, and the frozen request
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

func (p ReadPlan) referenceDefaultNeeded(req rpc.Request) bool {
	if p.Reference.DefaultTag == "" || len(p.Reference.Positions) != 1 || (p.Reference.Kind != ReferenceShapeHashAt && p.Reference.Kind != ReferenceShapeHeightAt) {
		return false
	}
	pos := p.Reference.Positions[0]
	return pos >= 0 && pos <= len(req.Params) && (pos == len(req.Params) || req.Params[pos] == nil)
}

// ReferenceRequirement reports the moving tag or fixed height this request
// needs, and whether establishment is needed at all. The
// derivation and the rewrite in the frozen request read the same
// declaration, so a position either declares and rewrites or does neither.
// Distinct moving range endpoints carry separate requirements on the same basis.
func (p ReadPlan) ReferenceRequirement(req rpc.Request) (rpc.ReferenceRequest, bool) {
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

// rewriteReference updates only declared slots through the owning frozen request.
// The established evidence is a value; rewriting never performs network I/O.
func (p ReadPlan) rewriteReference(req rpc.Request, ref rpc.ReferenceEvidence, refOK bool, basis Basis, set func(int, any) error) (string, error) {
	if p.Reference.EIP1898 {
		if len(p.Reference.Positions) == 0 {
			return "", nil
		}
		pos := p.Reference.Positions[0]
		if pos >= 0 && pos < len(req.Params) {
			if obj, ok := req.Params[pos].(map[string]any); ok {
				return p.rewriteEIP1898Object(req.Method, pos, obj, ref, refOK, basis, set)
			}
		}
	}
	switch p.Reference.Kind {
	case ReferenceShapeHashAt, ReferenceShapeHeightAt:
		return p.rewriteStringPositions(req, ref, refOK, basis, set)
	case ReferenceShapeHeightFieldsAt:
		return p.rewriteHeightFields(req, ref, refOK, basis, set)
	}
	return "", nil
}

func (p ReadPlan) rewriteEIP1898Object(method string, pos int, obj map[string]any, ref rpc.ReferenceEvidence, refOK bool, basis Basis, set func(int, any) error) (string, error) {
	pinned, _, _, err := rpc.ValidateEIP1898Object(method, obj)
	if err != nil {
		return "", err
	}
	requirement, needed := referenceValue(obj["blockNumber"])
	if !needed {
		return "", nil
	}
	hash, err := servingReferenceHash(ref, refOK, requirement.Spelling(), basis)
	if err != nil {
		return "", err
	}
	return hash, set(pos, rpc.EIP1898Rewrite(hash, pinned))
}

func (p ReadPlan) rewriteStringPositions(req rpc.Request, ref rpc.ReferenceEvidence, refOK bool, basis Basis, set func(int, any) error) (string, error) {
	if _, err := singleAnchorTag(req.Method, req.Params, p.Reference.Positions); err != nil {
		return "", err
	}
	need, needed := p.ReferenceRequirement(req)
	if !needed {
		return "", nil
	}
	spell, err := servingReferenceSpelling(p.Reference.Kind, ref, refOK, need.Spelling(), basis)
	if err != nil {
		return "", err
	}
	for _, pos := range p.Reference.Positions {
		if pos < 0 || pos >= len(req.Params) {
			continue
		}
		if _, ok := referenceValue(req.Params[pos]); !ok {
			continue
		}
		var value any = spell
		if p.Reference.EIP1898 && p.Reference.Kind == ReferenceShapeHashAt {
			value = rpc.EIP1898Rewrite(spell, false)
		}
		if err := set(pos, value); err != nil {
			return "", err
		}
	}
	return spell, nil
}

func (p ReadPlan) rewriteHeightFields(req rpc.Request, ref rpc.ReferenceEvidence, refOK bool, basis Basis, set func(int, any) error) (string, error) {
	pos := p.Reference.ParamPos
	if pos < 0 || pos >= len(req.Params) {
		return "", nil
	}
	obj, ok := req.Params[pos].(map[string]any)
	if !ok {
		return "", nil
	}
	if _, pinned := obj["blockHash"]; pinned {
		for _, field := range p.Reference.Fields {
			if _, present := obj[field]; present {
				return "", fmt.Errorf("rpc: %s mixes blockHash with %q: %w", req.Method, field, rpc.ErrInvalidRequest)
			}
		}
		return "", nil
	}
	requirement, needed := p.fieldsRequirement(req)
	if !needed {
		return "", nil
	}
	if !refOK {
		return "", rpc.ErrReferenceRequired
	}
	if err := ValidateReferenceEvidence(ReferencePurposeBusiness, basis, requirement.Spelling(), ref); err != nil {
		return "", err
	}
	if requirement.RangeEnd != nil {
		if ref.RangeEnd == nil {
			return "", rpc.ErrReferenceRequired
		}
		if err := ValidateReferenceEvidence(ReferencePurposeBusiness, basis, requirement.RangeEnd.Spelling(), *ref.RangeEnd); err != nil {
			return "", err
		}
		if ref.Height > ref.RangeEnd.Height {
			return "", fmt.Errorf("%w: range begins after its frozen upper endpoint", rpc.ErrInvalidRequest)
		}
	}
	var filtered map[string]any
	for i, field := range p.Reference.Fields {
		value, present := obj[field]
		tag, isString := value.(string)
		if !present || isString && movingTags[strings.ToLower(tag)] {
			if filtered == nil {
				filtered = make(map[string]any, len(obj)+len(p.Reference.Fields))
				for key, value := range obj {
					filtered[key] = value
				}
			}
			selected := ref
			if requirement.RangeEnd != nil && i == len(p.Reference.Fields)-1 {
				selected = *ref.RangeEnd
			}
			filtered[field] = "0x" + strconv.FormatUint(selected.Height, 16)
		}
	}
	checked := obj
	if filtered != nil {
		checked = filtered
	}
	lower, lowerOK := referenceValue(checked[p.Reference.Fields[0]])
	upper, upperOK := referenceValue(checked[p.Reference.Fields[len(p.Reference.Fields)-1]])
	if lowerOK && upperOK && lower.Kind == rpc.ReferenceHeight && upper.Kind == rpc.ReferenceHeight && lower.Height > upper.Height {
		return "", fmt.Errorf("%w: fromBlock is greater than toBlock", rpc.ErrInvalidRequest)
	}
	if filtered == nil {
		return "", nil
	}
	return "0x" + strconv.FormatUint(ref.Height, 16), set(pos, filtered)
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
