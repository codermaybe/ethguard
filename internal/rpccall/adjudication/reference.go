package adjudication

import (
	"encoding/hex"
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
// reference stage on the invocation's frozen basis, and the frozen request
// rewrites from the established evidence. A zero spec means the method never
// needs a reference. See docs/design/method-contracts.md.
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

// ReferenceRequirement returns a zero request only when no establishment is
// needed. An unsupported selector is a local error, not a pass-through pin.
func (p ReadPlan) ReferenceRequirement(req rpc.Request) (rpc.ReferenceRequest, error) {
	s := p.Reference
	if s.ImplicitTag != "" {
		return MinedReference(s.ImplicitTag)
	}
	switch s.Kind {
	case ReferenceShapeHashAt, ReferenceShapeHeightAt:
		var selected rpc.ReferenceRequest
		for _, pos := range s.Positions {
			if pos < 0 || pos >= len(req.Params) {
				return rpc.ReferenceRequest{}, fmt.Errorf("rpc: %s missing block reference at %d: %w", req.Method, pos, rpc.ErrInvalidRequest)
			}
			need, err := s.positionRequirement(req.Method, req.Params[pos])
			if err != nil {
				return rpc.ReferenceRequest{}, err
			}
			if need.Kind == "" {
				continue
			}
			if selected.Kind != "" && selected != need {
				return rpc.ReferenceRequest{}, fmt.Errorf("rpc: %s mixes block references %q and %q: %w", req.Method, selected.Spelling(), need.Spelling(), rpc.ErrInvalidRequest)
			}
			selected = need
		}
		return selected, nil
	case ReferenceShapeHeightFieldsAt:
		return s.fieldsRequirement(req)
	}
	return rpc.ReferenceRequest{}, nil
}

func (s ReferenceSpec) positionRequirement(method string, value any) (rpc.ReferenceRequest, error) {
	if s.Kind == ReferenceShapeHeightAt {
		return HeightReference(value)
	}
	if obj, ok := value.(map[string]any); ok && s.EIP1898 {
		if _, _, _, err := rpc.ValidateEIP1898Object(method, obj); err != nil {
			return rpc.ReferenceRequest{}, err
		}
		if _, pinned := obj["blockHash"]; pinned {
			return rpc.ReferenceRequest{}, nil
		}
		value = obj["blockNumber"]
	} else if text, ok := value.(string); ok && s.HashMethod == "" && validReferenceHash(text) {
		// A by-number method switches to HashMethod only after establishment.
		return rpc.ReferenceRequest{}, nil
	}
	if text, ok := value.(string); ok && rpc.IsPendingReference(text) {
		return rpc.ReferenceRequest{}, nil
	}
	return MinedReference(value)
}

// HeightReference is the positional height grammar used by fee history. Only
// this shape admits frozen JSON integers. Never round them through float64.
func HeightReference(value any) (rpc.ReferenceRequest, error) {
	switch v := value.(type) {
	case json.Number:
		height, err := strconv.ParseUint(string(v), 10, 64)
		if err != nil {
			return rpc.ReferenceRequest{}, fmt.Errorf("invalid block height: %w", rpc.ErrInvalidRequest)
		}
		return rpc.ReferenceRequest{Kind: rpc.ReferenceHeight, Height: height}, nil
	case string:
		if strings.EqualFold(v, "pending") {
			return rpc.ReferenceRequest{}, nil
		}
		if strings.HasPrefix(v, "0X") {
			return rpc.ReferenceRequest{}, fmt.Errorf("invalid block height prefix: %w", rpc.ErrInvalidRequest)
		}
	}
	return MinedReference(value)
}

// MinedReference parses only selectors that require establishment. A hash is
// not a height, even when enough leading zeroes make its value fit in uint64.
func MinedReference(value any) (rpc.ReferenceRequest, error) {
	text, ok := value.(string)
	if ok && len(text) != 66 {
		if strings.HasPrefix(text, "0x") || strings.HasPrefix(text, "0X") {
			if height, err := rpc.ParseHexQuantity(text); err == nil {
				return rpc.ReferenceRequest{Kind: rpc.ReferenceHeight, Height: height}, nil
			}
		} else {
			switch tag := strings.ToLower(text); tag {
			case "latest", "safe", "finalized":
				return rpc.ReferenceRequest{Kind: rpc.ReferenceKind(tag)}, nil
			case "earliest":
				return rpc.ReferenceRequest{Kind: rpc.ReferenceHeight}, nil
			}
		}
	}
	return rpc.ReferenceRequest{}, fmt.Errorf("expected a mined block tag or height: %w", rpc.ErrInvalidRequest)
}

func validReferenceHash(text string) bool {
	if len(text) != 66 || !strings.HasPrefix(text, "0x") {
		return false
	}
	var decoded [32]byte
	_, err := hex.Decode(decoded[:], []byte(text[2:]))
	return err == nil
}

// A missing raw bound inherits the other moving level, otherwise latest.
// Typed filters already supply both bounds. The lower fixed height is reached
// along the upper endpoint's path; only a distinct moving start needs two pins.
func (s ReferenceSpec) fieldsRequirement(req rpc.Request) (rpc.ReferenceRequest, error) {
	if s.ParamPos < 0 || s.ParamPos >= len(req.Params) || len(s.Fields) == 0 {
		return rpc.ReferenceRequest{}, fmt.Errorf("missing range selector: %w", rpc.ErrInvalidRequest)
	}
	obj, ok := req.Params[s.ParamPos].(map[string]any)
	if !ok {
		return rpc.ReferenceRequest{}, fmt.Errorf("expected range object: %w", rpc.ErrInvalidRequest)
	}
	if _, pinned := obj["blockHash"]; pinned {
		for _, field := range s.Fields {
			if _, present := obj[field]; present {
				return rpc.ReferenceRequest{}, fmt.Errorf("rpc: %s mixes blockHash with %q: %w", req.Method, field, rpc.ErrInvalidRequest)
			}
		}
		return rpc.ReferenceRequest{}, nil
	}
	var start, end rpc.ReferenceRequest
	fallback := rpc.ReferenceRequest{Kind: rpc.ReferenceLatest}
	for i, field := range s.Fields {
		value, present := obj[field]
		if !present {
			continue
		}
		bound, err := MinedReference(value)
		if err != nil {
			return rpc.ReferenceRequest{}, fmt.Errorf("%s: %w", field, err)
		}
		if bound.Kind != rpc.ReferenceHeight {
			fallback = bound
		}
		if i == 0 {
			start = bound
		}
		if i == len(s.Fields)-1 {
			end = bound
		}
	}
	if start.Kind == "" {
		start = fallback
	}
	if end.Kind == "" {
		end = fallback
	}
	if start.Kind != rpc.ReferenceHeight && start != end {
		start.RangeEnd = &end
		return start, nil
	}
	return end, nil
}

// rewriteReference updates only declared slots through the owning frozen request.
// Independently invoked rewrites enforce the same selector and evidence checks.
func (p ReadPlan) rewriteReference(req rpc.Request, ref rpc.ReferenceEvidence, refOK bool, basis Basis, set func(int, any) error) (string, error) {
	s := p.Reference
	if s.Kind == ReferenceShapeNone {
		return "", nil
	}
	need, err := p.ReferenceRequirement(req)
	if err != nil || need.Kind == "" {
		return "", err
	}
	spell, err := servingReferenceSpelling(s.Kind, ref, refOK, need.Spelling(), basis)
	if err != nil {
		return "", err
	}
	if s.Kind == ReferenceShapeHeightFieldsAt {
		return s.rewriteHeightFields(req, need, ref, spell, basis, set)
	}
	for _, pos := range s.Positions {
		if len(s.Positions) > 1 {
			position, err := s.positionRequirement(req.Method, req.Params[pos])
			if err != nil {
				return "", err
			}
			if position.Kind == "" {
				continue
			}
		}
		var value any = spell
		if s.EIP1898 {
			obj, _ := req.Params[pos].(map[string]any)
			pin := rpc.EIP1898Rewrite(spell, false)
			if flag, present := obj["requireCanonical"]; present {
				pin["requireCanonical"] = flag
			}
			value = pin
		}
		if err := set(pos, value); err != nil {
			return "", err
		}
	}
	return spell, nil
}

func (s ReferenceSpec) rewriteHeightFields(req rpc.Request, need rpc.ReferenceRequest, ref rpc.ReferenceEvidence, spell string, basis Basis, set func(int, any) error) (string, error) {
	end := spell
	if need.RangeEnd != nil {
		if ref.RangeEnd == nil {
			return "", rpc.ErrReferenceRequired
		}
		if err := ValidateReferenceEvidence(ReferencePurposeBusiness, basis, need.RangeEnd.Spelling(), *ref.RangeEnd); err != nil {
			return "", err
		}
		if ref.Height > ref.RangeEnd.Height {
			return "", fmt.Errorf("%w: range begins after its frozen upper endpoint", rpc.ErrInvalidRequest)
		}
		end = "0x" + strconv.FormatUint(ref.RangeEnd.Height, 16)
	}
	obj := req.Params[s.ParamPos].(map[string]any)
	var filtered map[string]any
	for i, field := range s.Fields {
		if value, present := obj[field]; present {
			bound, err := MinedReference(value)
			if err != nil {
				return "", err
			}
			if bound.Kind == rpc.ReferenceHeight {
				if i == 0 && bound.Height > ref.Height {
					return "", fmt.Errorf("%w: fromBlock is greater than toBlock", rpc.ErrInvalidRequest)
				}
				continue
			}
		}
		if filtered == nil {
			filtered = make(map[string]any, len(obj)+len(s.Fields))
			for key, value := range obj {
				filtered[key] = value
			}
		}
		if i == len(s.Fields)-1 {
			filtered[field] = end
		} else {
			filtered[field] = spell
		}
	}
	if filtered == nil {
		return "", nil
	}
	return spell, set(s.ParamPos, filtered)
}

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
			member := basis.members[0]
			if member.ID == "" || ref.Adjudication.Basis != 1 || ref.Adjudication.Required != 1 || ref.Adjudication.Reason != rpc.ReasonAccepted ||
				len(ref.Participants) != 1 || ref.Participants[0] != member ||
				len(ref.Support) != 1 || ref.Support[0] != member || len(ref.Reject) != 0 {
				return fmt.Errorf("anchor: forwarded reference does not match the frozen source: %w", rpc.ErrGuaranteeNotMet)
			}
			if !validReferenceHash(ref.Hash) {
				return fmt.Errorf("anchor: invalid forwarded reference hash: %w", rpc.ErrMalformedResponse)
			}
			return nil
		}
	default:
		return fmt.Errorf("anchor: unknown reference purpose: %w", rpc.ErrInvalidRequest)
	}
	return fmt.Errorf("anchor: reference does not meet the required guarantee: %w", rpc.ErrGuaranteeNotMet)
}
