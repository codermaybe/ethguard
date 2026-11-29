package rpc

import (
	"strconv"
	"strings"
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
