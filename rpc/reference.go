package rpc

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// ReferenceKind names the tag or fixed height a read's reference is established at.
// Each kind keeps its level: safe is anchored at the safe reference,
// finalized at the finalized reference, never silently latest.
type ReferenceKind string

const (
	ReferenceLatest    ReferenceKind = "latest"
	ReferenceSafe      ReferenceKind = "safe"
	ReferenceFinalized ReferenceKind = "finalized"
	ReferenceHeight    ReferenceKind = "height"
)

// ReferenceRequest is a method's declared need for an established reference:
// which moving tag or fixed height the request rides on. Declaring the need is all a method
// does — the reference stage performs the network rounds and attaches the
// evidence to the invocation.
type ReferenceRequest struct {
	Kind ReferenceKind
	// Height is meaningful only for ReferenceHeight. Zero denotes genesis.
	Height uint64
	// RangeEnd is a separately declared upper endpoint when the lower bound
	// carries a different moving reference. Both use the same frozen basis.
	RangeEnd *ReferenceRequest
}

// Spelling preserves the requested level or exact height for acquisition.
func (r ReferenceRequest) Spelling() string {
	if r.Kind == ReferenceHeight {
		return "0x" + strconv.FormatUint(r.Height, 16)
	}
	return string(r.Kind)
}

// IsValid reports whether the kind names a known establishment level.
func (r ReferenceRequest) IsValid() bool {
	if r.RangeEnd != nil && (r.RangeEnd.RangeEnd != nil || !r.RangeEnd.IsValid()) {
		return false
	}
	switch r.Kind {
	case ReferenceLatest, ReferenceSafe, ReferenceFinalized, ReferenceHeight:
		return true
	}
	return false
}

// ReferenceKindForTag maps a wire moving tag to its reference kind; the
// empty tag and unknown spellings map to the default reference.
func ReferenceKindForTag(tag string) ReferenceKind {
	switch strings.ToLower(tag) {
	case string(ReferenceSafe):
		return ReferenceSafe
	case string(ReferenceFinalized):
		return ReferenceFinalized
	default:
		return ReferenceLatest
	}
}

// IsPendingReference reports pending spellings at one block-reference
// position: case-insensitive strings (with surrounding space), JSON strings,
// and EIP-1898 objects whose blockNumber is pending. A blockHash object is
// not pending. This is the single pending-grammar authority — the refuse
// path (PendingRejectAt), the observe path (the aggregator's local-shape
// check), and the methods package's request validation all route through it,
// so one spelling cannot be pending in one mode and remote in another.
func IsPendingReference(value any) bool {
	switch typed := value.(type) {
	case string:
		return strings.EqualFold(strings.TrimSpace(typed), "pending")
	case json.RawMessage:
		var decoded any
		if err := json.Unmarshal(bytes.TrimSpace(typed), &decoded); err != nil {
			return false
		}
		return IsPendingReference(decoded)
	case map[string]any:
		number, ok := typed["blockNumber"]
		return ok && IsPendingReference(number)
	default:
		return false
	}
}

// ValidateEIP1898Object checks one EIP-1898 BlockNumberOrHash object at an
// anchored position. It returns whether requireCanonical was set, whether
// the object carries a moving tag that still needs its reference, and the
// tag itself. Unknown fields, contradictory objects, malformed hashes,
// non-string blockNumber/blockHash, non-boolean requireCanonical, and
// missing both fields are rejected locally with ErrInvalidRequest.
func ValidateEIP1898Object(method string, obj map[string]any) (pinned, needAnchor bool, tag string, err error) {
	invalid := func(format string, args ...any) (bool, bool, string, error) {
		return false, false, "", fmt.Errorf("rpc: %s: %s: %w", method, fmt.Sprintf(format, args...), ErrInvalidRequest)
	}
	var (
		hash, hasHash     = obj["blockHash"]
		number, hasNumber = obj["blockNumber"]
		canon, hasCanon   = obj["requireCanonical"]
	)
	for key := range obj {
		switch key {
		case "blockHash", "blockNumber", "requireCanonical":
		default:
			return invalid("unknown field %q", key)
		}
	}
	if hasHash && hasNumber {
		return invalid("mixes blockHash with blockNumber")
	}
	if !hasHash && !hasNumber {
		return invalid("requires blockHash or blockNumber")
	}
	if hasCanon {
		canonBool, ok := canon.(bool)
		if !ok {
			return invalid("requireCanonical must be a boolean")
		}
		pinned = canonBool
	}
	if hasHash {
		hashStr, ok := hash.(string)
		if !ok || !isBlockHash(hashStr) {
			return invalid("blockHash must be a 32-byte hash")
		}
		return pinned, false, "", nil
	}
	numberStr, ok := number.(string)
	if !ok {
		return invalid("blockNumber must be a tag or hex quantity string")
	}
	lowered := strings.ToLower(numberStr)
	switch lowered {
	case "latest", "safe", "finalized":
		return pinned, true, lowered, nil
	case "pending", "earliest":
		return pinned, false, "", nil
	}
	if _, err := ParseHexQuantity(numberStr); err != nil {
		return invalid("blockNumber %q is not a tag or hex quantity", numberStr)
	}
	return pinned, false, "", nil
}

func isBlockHash(s string) bool {
	if len(s) != 2+64 || !strings.HasPrefix(s, "0x") {
		return false
	}
	for _, c := range s[2:] {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F') {
			return false
		}
	}
	return true
}

// EIP1898Rewrite returns the rewritten object for a moving blockNumber at an
// anchored position: {blockHash: hash[, requireCanonical]}. The tag is never
// downgraded and requireCanonical is never dropped.
func EIP1898Rewrite(hash string, requireCanonical bool) map[string]any {
	out := map[string]any{"blockHash": hash}
	if requireCanonical {
		out["requireCanonical"] = true
	}
	return out
}

// ReferenceEvidence describes the prerequisite used for a moving-state read.
// Reported finality is provider evidence, not an Ethereum consensus proof.
// Status follows Decision: a formed status survives a later guarantee failure.
//
// Freshness is this call only (decision 0026). The reference is established
// inside the invocation that needs it and held only for that invocation's
// dependent reads. There is no cross-call reuse and no TTL: a cache would
// present another call's head as this call's evidence. ObservedAt is the
// establishment time for this call, including when establishment fails.
//
// Failure is a Prepare-phase error wrapping the anchor cause. The business
// method is not fanned out. Any formed Status and the failed establishment
// evidence remain available; Reason records an unmet guarantee separately.
// Before final resolution, Adjudication.Candidates may record decoded head
// groups compared by reference selection. Sources then remain Admitted and
// unassessed as votes; a fork at that height prevents final resolution.
type ReferenceEvidence struct {
	Sources      []SourceSummary
	Adjudication Adjudication
	Tag          string
	Hash         string
	Height       uint64
	Status       Status
	Origin       string
	ObservedAt   time.Time
	Participants []SourceRef
	Support      []SourceRef
	Reject       []SourceRef
	Faults       []error
	// SourceFaults is the structured attribution of Faults that belong to a
	// single source. CollectionFaults holds pool-level failures that cannot
	// be attributed to one source.
	SourceFaults     []SourceFault
	CollectionFaults []error
	// Paths records current source observations supporting the selected block
	// through verified ancestry. Object suppliers do not gain support votes.
	// Raw provider material remains in the optional per-call source capture.
	Paths []ReferencePath
	// RangeEnd is the independently frozen upper endpoint of a mixed range.
	// Its voting basis is identical; it is not an additional business vote.
	RangeEnd *ReferenceEvidence
}

// Clone returns an independent copy of the evidence. Owned errors stay
// shared by the error-immutability contract; every slice and payload is
// copied.
func (r ReferenceEvidence) Clone() ReferenceEvidence {
	r.Sources = append([]SourceSummary(nil), r.Sources...)
	r.Adjudication = r.Adjudication.Clone()
	r.Participants = cloneSourceRefs(r.Participants)
	r.Support = cloneSourceRefs(r.Support)
	r.Reject = cloneSourceRefs(r.Reject)
	r.Faults = cloneErrors(r.Faults)
	r.SourceFaults = cloneSourceFaults(r.SourceFaults)
	r.CollectionFaults = cloneErrors(r.CollectionFaults)
	if r.Paths != nil {
		paths := make([]ReferencePath, len(r.Paths))
		for i, path := range r.Paths {
			paths[i] = path
			paths[i].Hashes = append([]string(nil), path.Hashes...)
		}
		r.Paths = paths
	}
	if r.RangeEnd != nil {
		end := r.RangeEnd.Clone()
		r.RangeEnd = &end
	}
	return r
}

// ReferencePath is a bounded, payload-free witness for one source's support.
// Hashes runs from the observed tip to the selected reference, inclusive.
type ReferencePath struct {
	Source    SourceRef
	TipHeight uint64
	Hashes    []string
}
