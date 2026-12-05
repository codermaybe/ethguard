package rpc

import (
	"encoding/json"
	"fmt"
)

// Status describes the confidence class a decision's aggregation reached.
// Unknown is the zero value and carries no claim: the invocation formed no
// adjudicated value (local rejection before any verdict, a failed
// establishment or collection, a policy resolution failure), and such a
// decision always travels with a non-nil error on the call. Corroborated,
// Selected, and Forwarded are set explicitly by the resolving policy. A
// failed call may still carry a non-Unknown Status: when the aggregation
// itself succeeded and the business failure happened after it — a typed
// binding failure, a corroborated receipt-null answered as NotFound, a
// corroborated revert answered as RevertError — the decision keeps the
// facts it formed and the error carries the business conclusion. No layer
// rewrites a formed Status to Unknown just because an error exists.
// Corroborated is provider-backed cross-source evidence: independent
// sources agreeing under the declared support rule. It is not Ethereum
// consensus, a canonical proof, cryptographic finality, or light-client
// verification.
type Status int

const (
	Unknown Status = iota
	Corroborated
	Selected
	Forwarded
)

// String names the confidence class for observability sinks.
func (s Status) String() string {
	switch s {
	case Unknown:
		return "unknown"
	case Corroborated:
		return "corroborated"
	case Selected:
		return "selected"
	case Forwarded:
		return "forwarded"
	default:
		return "unknown"
	}
}

// Decision carries the selected result and its adjudication. Sources exposes
// communication, protocol and method facts without copying every raw payload.
// Support/Reject and fault views derive from the same resolver judgments;
// collection and internal diagnostics remain independent of source blame.
type Decision struct {
	Sources      []SourceSummary
	Adjudication Adjudication
	Reference    *ReferenceEvidence
	Participants []SourceRef
	Status       Status
	// Value is the payload returned for this decision. A method with a
	// canonical processor or an explicit result encoder returns the canonical
	// bytes that contract produces; their spelling need not match the
	// representative source. The method declares whether its comparison key
	// is those same bytes or a separate key. A raw resolver without a result
	// encoder preserves its selected source value; a clustering resolver uses
	// the first supporter of the winning cluster. Fields from different
	// sources are never spliced into Value.
	// A successful eth_call value is canonical DATA. An eth_call revert may
	// apply a reductive projection (decision 0039 rule 4e, option (i)): it
	// may delete a field that lacks corroboration, and it may not add,
	// replace, or splice fields from another source. Revert code/message are
	// carried in RevertContext; the protected Value keeps only accepted data.
	Value json.RawMessage
	// Revert carries provider error context for a corroborated eth_call
	// revert. Code and Message are diagnostics, not protected result fields;
	// the canonical Value keeps only the accepted data dimension.
	Revert *RevertContext
	// Extensions contains accepted non-core fields projected by an optional
	// method semantic projector and bound to Value's core fingerprint.
	Extensions *ExtensionSet
	// Diagnostics contains source-backed observations that did not enter the
	// accepted field set. It carries no Ethereum semantic claim and does not
	// alter the core decision.
	Diagnostics *FieldDiagnostics
	BlockRef    string
	Support     []SourceRef
	Reject      []SourceRef
	Faults      []error
	// Prepared is the frozen request fact observed at the policy boundary
	// after moving-tag rewriting: the method and the parameter JSON that
	// actually went out, owned independently of the caller's objects. It is
	// nil when Prepare failed before producing a request. Diagnostic callers
	// must record this value rather than reconstructing it.
	Prepared *PreparedRequest
	// SourceFaults attributes each Fault that belongs to one source;
	// CollectionFaults holds pool-level failures. Faults is the human-readable
	// attempted-source, collection and internal diagnostic view.
	SourceFaults     []SourceFault
	CollectionFaults []error
	// Provenance belongs to the selected value and is supplied by method
	// admission or canonical processing. Generic callers treat it as opaque.
	// For full eth_getBlockByHash/eth_getBlockByNumber results (full=true),
	// nonempty Provenance is a JSON array of same-source, admitted uncle
	// header responses in Value.uncles order. Each element can retain extra
	// block-shaped source fields. An empty uncle list may have no Provenance.
	// Consumers reconstructing a block must revalidate every header hash,
	// match its corresponding Value.uncles hash, and verify the aggregate
	// uncle root; this carrier never waives target representation checks.
	// eth_call instead stores withheld revert-data bytes here when rule 4e
	// removes them from Value; those bytes are audit material, not a
	// corroborated field. Interpret Provenance only for its owning method.
	Provenance json.RawMessage
	// Representative is the first supporter of the winning cluster in this
	// call's captured member order. A raw resolver without a result encoder
	// keeps that source's admitted payload in Value. With a canonical processor
	// or explicit result encoder, Value follows the encoding contract and this
	// field records source identity, not a promise of identical wire spelling.
	// It is set wherever that cluster is
	// carried out, including decisions that fail with the Value attached. It
	// stays zero when there is no valid response, and on Local, Forward, and
	// ResolveLocal. It carries no ordinal; the ordinal is the source's
	// position in the captured order, which the caller already has.
	Representative SourceRef
	// Dimensions is method-specific evidence. Generic Strict leaves it nil.
	// eth_call records execution and revert-data Support, Reject, and Abstain.
	Dimensions []DimensionEvidence
	// DeletedFields lists top-level fields a reductive projection removed
	// from Value. Nil means this resolver did not delete anything.
	DeletedFields []string
}

// Clone returns an independent copy of the decision: reference evidence,
// value and provenance bytes, extensions, diagnostics, dimensions, the
// prepared-request snapshot, and every source list. Faults keep their error
// values (errors are immutable once published) but get their own slices.
func (d Decision) Clone() Decision {
	d.Sources = append([]SourceSummary(nil), d.Sources...)
	d.Adjudication = d.Adjudication.Clone()
	if d.Reference != nil {
		ref := d.Reference.Clone()
		d.Reference = &ref
	}
	d.Participants = cloneSourceRefs(d.Participants)
	d.Value = cloneRaw(d.Value)
	d.Revert = d.Revert.Clone()
	if d.Extensions != nil {
		ext := d.Extensions.Clone()
		d.Extensions = &ext
	}
	if d.Diagnostics != nil {
		diag := d.Diagnostics.Clone()
		d.Diagnostics = &diag
	}
	d.Support = cloneSourceRefs(d.Support)
	d.Reject = cloneSourceRefs(d.Reject)
	d.Faults = cloneErrors(d.Faults)
	d.Prepared = d.Prepared.Clone()
	d.SourceFaults = cloneSourceFaults(d.SourceFaults)
	d.CollectionFaults = cloneErrors(d.CollectionFaults)
	d.Provenance = cloneRaw(d.Provenance)
	d.Dimensions = cloneDimensions(d.Dimensions)
	if d.DeletedFields != nil {
		d.DeletedFields = append([]string(nil), d.DeletedFields...)
	}
	return d
}

// RevertContext is the source-selected context of an eth_call execution
// revert. It is kept separate from Decision.Value because JSON-RPC error code
// and message are provider dialect, not execution-apis result fields.
type RevertContext struct {
	Code    int
	Message string
}

// Clone isolates the revert context. It carries only scalars today; the
// method exists so producers and consumers own one isolation seam.
func (r *RevertContext) Clone() *RevertContext {
	if r == nil {
		return nil
	}
	out := *r
	return &out
}

// DimensionEvidence is one method-declared dimension of a decision.
// Returned is false when the dimension was withheld. Abstain is sources
// that asserted the parent outcome but not this dimension; they are not
// Reject.
type DimensionEvidence struct {
	Name     string
	Support  []SourceRef
	Reject   []SourceRef
	Abstain  []SourceRef
	Returned bool
}

// Clone isolates one dimension's supporter lists.
func (d DimensionEvidence) Clone() DimensionEvidence {
	d.Support = cloneSourceRefs(d.Support)
	d.Reject = cloneSourceRefs(d.Reject)
	d.Abstain = cloneSourceRefs(d.Abstain)
	return d
}

// DecisionReason is the conclusion formed at adjudication, independent of
// transport errors and of whether minority disagreement was observed.
type DecisionReason uint8

const (
	ReasonUnassessed DecisionReason = iota
	ReasonAccepted
	ReasonNoCandidate
	ReasonInsufficientSupport
	ReasonConflictingCandidates
	ReasonGuaranteeNotMet
	ReasonHashMismatch
	ReasonInternalFailure
	ReasonRejected
	// ReasonResourceLimit records a conclusion withheld by a local resource
	// limit. It does not classify the provider as unhealthy.
	ReasonResourceLimit
)

// CandidateGroup records membership without retaining another raw payload.
type CandidateGroup struct{ Sources []SourceRef }

// Adjudication records the fixed denominator and the groups actually observed.
// Multiple groups can coexist with ReasonAccepted under a majority policy.
type Adjudication struct {
	Basis      int
	Required   int
	Candidates []CandidateGroup
	Reason     DecisionReason
}

func (a Adjudication) Clone() Adjudication {
	if a.Candidates != nil {
		groups := make([]CandidateGroup, len(a.Candidates))
		for i, group := range a.Candidates {
			groups[i].Sources = cloneSourceRefs(group.Sources)
		}
		a.Candidates = groups
	}
	return a
}

// CorroborationMode selects how clustered admissible answers are adjudicated
// against the invocation's fixed voting basis (decision 0028).
type CorroborationMode int

const (
	// CorroborationMajority is the default mode: the winning cluster must
	// hold a strict majority of the voting basis and the support floor; a
	// minority of dissenting admissible answers does not fail the call.
	CorroborationMajority CorroborationMode = iota
	// CorroborationUnanimity additionally requires every admissible answer
	// to agree. It applies the same support floor and majority bound, so a
	// smaller surviving set cannot succeed solely because survivors agree.
	CorroborationUnanimity
	// CorroborationForwarded is intentional single-source mode. The selected
	// source is still subject to the method policy's local normalization and
	// binding checks, but no corroboration claim is made.
	CorroborationForwarded
)

// String names the mode for diagnostics.
func (m CorroborationMode) String() string {
	switch m {
	case CorroborationMajority:
		return "majority"
	case CorroborationUnanimity:
		return "unanimity"
	case CorroborationForwarded:
		return "forwarded"
	default:
		return fmt.Sprintf("corroboration(%d)", int(m))
	}
}

func cloneDimensions(dims []DimensionEvidence) []DimensionEvidence {
	if dims == nil {
		return nil
	}
	out := make([]DimensionEvidence, len(dims))
	for i, dim := range dims {
		out[i] = dim.Clone()
	}
	return out
}
