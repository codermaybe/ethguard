package rpc

import (
	"encoding/json"
	"errors"
)

// SourceRef is immutable source identity carried in observations and decision
// evidence. Keeping this value type in rpc prevents the policy layer from
// depending on pool's connection and health implementation.
// Strict resolution requires a nonempty, unique ID for every observation.
type SourceRef struct {
	// Name is the configured display label (config.Upstream.ID).
	Name string
	URL  string
	// ID is the canonical endpoint identity used to distinguish voting members;
	// it is not the configured display label.
	ID string
}

// SourceFault attributes one collection-phase error to the source that
// produced it. It is diagnostic evidence, not an adjudication input: Faults
// stays the human-readable list, while SourceFaults lets report generators
// attribute failures without parsing error strings.
type SourceFault struct {
	Source SourceRef
	Err    error
}

// Observation is one source's raw response to a request.
type Observation struct {
	// Attempted is scheduling evidence, independent of wire progress.
	Attempted bool
	Source    SourceRef
	Response  Response
	// Evidence remains same-source admission evidence, never a second raw answer.
	Evidence json.RawMessage
}

// VerdictKind records the relation to this resolution, independently of the
// protocol answer and method interpretation. Zero makes no support claim.
type VerdictKind uint8

const (
	VerdictUnassessed VerdictKind = iota
	VerdictSupported
	VerdictDissented
	VerdictUnusable
	VerdictAbsent
	VerdictExcluded
)

func (k VerdictKind) String() string {
	switch k {
	case VerdictUnassessed:
		return "unassessed"
	case VerdictSupported:
		return "supported"
	case VerdictDissented:
		return "dissented"
	case VerdictUnusable:
		return "unusable"
	case VerdictAbsent:
		return "absent"
	case VerdictExcluded:
		return "excluded"
	default:
		return "invalid"
	}
}

// AnswerSummary carries protocol and interpretation facts without a result
// payload. Errors are immutable, as in Response.
type AnswerSummary struct {
	Kind           AnswerKind
	Cause          error
	Interpretation Interpretation
}

// Validate checks communication and interpretation states without requiring
// a result payload. Response and its summary share the same fact invariants.
func (a AnswerSummary) Validate(exchange Exchange) error {
	if err := validateResponseFacts(exchange, a.Kind, a.Interpretation); err != nil {
		return err
	}
	switch a.Kind {
	case AnswerUnassessed, AnswerResult:
		if a.Cause != nil {
			return ErrInvalidResponseState
		}
	case AnswerMissing, AnswerInvalid:
		if a.Cause == nil {
			return ErrInvalidResponseState
		}
	case AnswerProtocolError:
		var protocol ProtocolError
		if !errors.As(a.Cause, &protocol) {
			return ErrInvalidResponseState
		}
	}
	return nil
}

// SourceSummary is the default public evidence for one source. Protocol error
// payloads needed for a write rejection are retained by the write decision.
type SourceSummary struct {
	Attempted bool
	Source    SourceRef
	Exchange  Exchange
	Answer    AnswerSummary
	Relation  VerdictKind
}

func cloneSourceRefs(refs []SourceRef) []SourceRef {
	if refs == nil {
		return nil
	}
	out := make([]SourceRef, len(refs))
	copy(out, refs)
	return out
}

func cloneSourceFaults(faults []SourceFault) []SourceFault {
	if faults == nil {
		return nil
	}
	out := make([]SourceFault, len(faults))
	copy(out, faults)
	return out
}
