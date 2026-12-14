package adjudication

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/codermaybe/ethguard/internal/jsonsafe"
	"github.com/codermaybe/ethguard/internal/rpcschema/response"
	"github.com/codermaybe/ethguard/rpc"
)

// CanonicalProcessor is one method's controlled processing entry. The
// coordinator calls it at most once per available source per invocation with
// the frozen semantic request (numbers preserved as json.Number), that
// source's safety-checked immutable view, and the same-source caller the admission phase
// already binds. A processor failure is the method's own admission-class
// verdict for that source; a processor must return a zero result whenever it
// returns a non-nil error, and a non-zero result beside an error is the
// internal contract error, not a provider fault.
type CanonicalProcessor func(context.Context, rpc.Request, jsonsafe.Value, rpc.AdmissionCaller) (CanonicalResult, error)

// CanonicalResult is one source's immutable processed answer: the canonical
// JSON bytes the method would commit for that response, plus the admission
// evidence the same processing run produced. The private body is immutable
// after construction; value getters return copies. The empty
// value is the zero result — no success; a legal root null is the non-empty
// bytes "null". The result carries no key of its own: consumers cluster on
// the canonical bytes directly.
type CanonicalResult struct {
	body     *canonicalBody
	evidence string
}

// NewCanonicalResult validates one processing outcome's handoff structure:
// non-empty, well-formed JSON value bytes; evidence optional but well-formed
// when present. It does not interpret fields, reorder members, or judge
// business validity — that is the method processor's job, already done by the
// time a result reaches this constructor.
func NewCanonicalResult(value, evidence json.RawMessage) (CanonicalResult, error) {
	return newCanonicalResult(value, evidence, false)
}

// NewCanonicalResultOwned consumes exclusively owned canonical value bytes.
// The caller must relinquish all aliases on success; on failure no bytes are
// retained. Evidence is independently copied, as in NewCanonicalResult. Owned
// is an aliasing contract, not proof of safety: both JSON checks remain intact.
func NewCanonicalResultOwned(value, evidence json.RawMessage) (CanonicalResult, error) {
	return newCanonicalResult(value, evidence, true)
}

// NewCanonicalResultDocument consumes a generated writer's single-use output.
// Its provenance makes another JSON syntax scan of value unnecessary. Evidence
// is independent: it is checked before consuming the document and copied into
// the result. Malformed evidence leaves the document available to its caller. A zero or
// previously consumed document is an internal handoff error, never success.
func NewCanonicalResultDocument(document response.CanonicalDocument, evidence json.RawMessage) (CanonicalResult, error) {
	if len(evidence) > 0 && !json.Valid(evidence) {
		return CanonicalResult{}, fmt.Errorf("%w: canonical evidence is not valid JSON", rpc.ErrInvalidCanonicalResult)
	}
	savedEvidence := string(evidence)
	value, ok := document.Take()
	if !ok {
		return CanonicalResult{}, fmt.Errorf("%w: empty or consumed canonical document", rpc.ErrInvalidCanonicalResult)
	}
	return CanonicalResult{body: &canonicalBody{value: value, digest: sha256.Sum256(value)}, evidence: savedEvidence}, nil
}

func newCanonicalResult(value, evidence json.RawMessage, owned bool) (CanonicalResult, error) {
	if len(value) == 0 {
		return CanonicalResult{}, fmt.Errorf("%w: empty canonical value", rpc.ErrInvalidCanonicalResult)
	}
	if !json.Valid(value) {
		return CanonicalResult{}, fmt.Errorf("%w: canonical value is not valid JSON", rpc.ErrInvalidCanonicalResult)
	}
	if !owned {
		value = bytes.Clone(value)
	}
	result := CanonicalResult{body: &canonicalBody{value: value, digest: sha256.Sum256(value)}}
	if len(evidence) > 0 {
		if !json.Valid(evidence) {
			return CanonicalResult{}, fmt.Errorf("%w: canonical evidence is not valid JSON", rpc.ErrInvalidCanonicalResult)
		}
		result.evidence = string(evidence)
	}
	return result, nil
}

// Value returns a copy of the canonical bytes. The zero result has no value.
func (r CanonicalResult) Value() json.RawMessage {
	if r.body == nil {
		return nil
	}
	return bytes.Clone(r.body.value)
}

// Evidence returns a copy of the admission evidence, or nil when the
// processing run produced none. An explicit JSON null evidence stays "null".
func (r CanonicalResult) Evidence() json.RawMessage {
	if r.evidence == "" {
		return nil
	}
	return json.RawMessage(r.evidence)
}

// isZero reports whether the result carries no success. The zero value and a
// deliberately empty construction are the same: no processed answer.
func (r CanonicalResult) isZero() bool {
	return r.body == nil
}

// NewCanonicalSlot validates a material-bearing observation before retaining only
// its source facts and immutable canonical result.
func NewCanonicalSlot(observation rpc.Observation, result CanonicalResult) (SlotObservation, error) {
	if err := observation.Response.Validate(); err != nil && !errors.Is(err, rpc.ErrNoResponse) {
		return SlotObservation{}, fmt.Errorf("%w: invalid material-bearing observation: %w", rpc.ErrInvalidCanonicalResult, err)
	}
	return CanonicalSlotFromSummary(SourceFacts(observation), result)
}

// CanonicalSlotFromSummary joins validated source facts and an owned result using
// the same slot contract as checked and call processing.
func CanonicalSlotFromSummary(source rpc.SourceSummary, result CanonicalResult) (SlotObservation, error) {
	slot := SlotObservation{Source: source}
	if !result.isZero() {
		slot.Value = canonicalSlot{result: result}
	}
	if err := validateCanonicalSlot(slot); err != nil {
		return SlotObservation{}, err
	}
	return slot, nil
}

func validateCanonicalSlot(slot SlotObservation) error {
	source := slot.Source
	value, canonical := slot.Value.(canonicalSlot)
	if slot.Value != nil && (!canonical || value.result.isZero()) {
		return fmt.Errorf("%w: unexpected canonical slot %T", rpc.ErrInvalidCanonicalResult, slot.Value)
	}
	if err := source.Answer.Validate(source.Exchange); err != nil {
		return fmt.Errorf("%w: invalid source facts: %w", rpc.ErrInvalidCanonicalResult, err)
	}
	if source.Source.ID == "" {
		return fmt.Errorf("%w: canonical observation has no source identity", rpc.ErrInvalidCanonicalResult)
	}
	cause := SourceCause(source, false)
	if cause != nil && slot.Value != nil {
		return fmt.Errorf("%w: failed observation %q carries a result", rpc.ErrInvalidCanonicalResult, source.Source.ID)
	}
	if cause == nil && slot.Value == nil {
		return fmt.Errorf("%w: successful observation %q carries no result", rpc.ErrInvalidCanonicalResult, source.Source.ID)
	}
	return nil
}

func canonicalSlotValue(slot SlotObservation) CanonicalResult {
	if value, ok := slot.Value.(canonicalSlot); ok {
		return value.result
	}
	return CanonicalResult{}
}

// canonicalBody is owned by a processed result and may be shared by candidates. Only the constructor
// writes value. Compact observations borrow it for read-only internal evidence;
// delivered values and the public getter always receive their own copy.
type canonicalBody struct {
	value  json.RawMessage
	digest [32]byte
}

// IsZero distinguishes an absent result without allocating its payload.
func (r CanonicalResult) IsZero() bool { return r.isZero() }

type candidateKey struct {
	digest [32]byte
	length int
}

// CandidateTable retains one immutable body per distinct canonical value.
// Evidence stays on the member's result: equal bodies never merge provenance.
// Digests only select a bucket; byte equality decides identity. The table has
// no source state, resolver, transport, or evaluation side effects.
type CandidateTable struct {
	bodies map[candidateKey][]*canonicalBody
}

// Retain pairs source facts with an interned canonical body after binding,
// capture and extension extraction. Equal bodies never merge source provenance.
func (t *CandidateTable) Retain(paired SlotObservation) (SlotObservation, error) {
	if err := validateCanonicalSlot(paired); err != nil {
		return SlotObservation{}, err
	}
	result := canonicalSlotValue(paired)
	if result.isZero() {
		return paired, nil
	}
	if t.bodies == nil {
		t.bodies = make(map[candidateKey][]*canonicalBody)
	}
	body := result.body
	key := candidateKey{digest: body.digest, length: len(body.value)}
	found := false
	for _, existing := range t.bodies[key] {
		if bytes.Equal(existing.value, body.value) {
			body = existing
			found = true
			break
		}
	}
	if !found {
		t.bodies[key] = append(t.bodies[key], body)
	}
	result.body = body
	paired.Value = canonicalSlot{result: result}
	return paired, nil
}

// CommitCanonical writes the canonical bytes when every supporter in the
// winning cluster encoded the same bytes. A disagreement is a code defect:
// Unknown, ErrInvalidCanonicalResult, and no second vote. The caller must not
// substitute another source's original payload.
func CommitCanonical(parts []json.RawMessage) (json.RawMessage, error) {
	if err := checkCanonical(parts); err != nil {
		return nil, err
	}
	return append(json.RawMessage(nil), parts[0]...), nil
}

// checkCanonical also diagnoses rejected clusters without copying a value
// that will never be returned.
func checkCanonical(parts []json.RawMessage) error {
	if len(parts) == 0 {
		return fmt.Errorf("result encoding disagrees within cluster: %w", rpc.ErrInvalidCanonicalResult)
	}
	first := parts[0]
	for _, part := range parts[1:] {
		if !bytes.Equal(part, first) {
			return fmt.Errorf("result encoding disagrees within cluster: %w", rpc.ErrInvalidCanonicalResult)
		}
	}
	return nil
}

func resultRule(canonical bool) string {
	if canonical {
		return RuleResultCanonical
	}
	return RuleResultRaw
}
