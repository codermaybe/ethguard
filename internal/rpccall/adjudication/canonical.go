package adjudication

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"

	"github.com/codermaybe/ethguard/internal/jsonsafe"
	"github.com/codermaybe/ethguard/internal/rpcschema/response"
	"github.com/codermaybe/ethguard/rpc"
)

// The canonical single-source processing seam uses one method-owned processor
// to turn one source's raw response into an immutable canonical result, and the
// strict resolver consumes those results directly: the canonical bytes are
// the comparison key, so the resolver never re-runs the method's raw
// normalizer or encoder. The seam is a method-processing entry point, not a
// registry: every processor is installed by its method's spec at assembly,
// and the coordinator selects the route once per invocation.
//
// The design contract lives in docs/design/codebase-topology.md
// and the return-value design: the result carries no source
// identity, request, or invocation token; the coordinator places one result
// back into the one source slot it came from; results are used only inside
// the current invocation, and nothing here interprets Ethereum fields.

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

// CanonicalObservation pairs payload-free source facts with one immutable
// processed result. Raw material is validated before crossing this boundary;
// no Response with a released result body is retained or reconstructed.
type CanonicalObservation struct {
	source rpc.SourceSummary
	result CanonicalResult
}

// NewCanonicalObservation checks the material-bearing handoff before dropping
// the raw body. No response payload is retained by the returned observation.
func NewCanonicalObservation(observation rpc.Observation, result CanonicalResult) (CanonicalObservation, error) {
	if err := observation.Response.Validate(); err != nil && err != rpc.ErrNoResponse { //nolint:errorlint // Validate returns structural sentinels directly; only its exact no-response state is accepted here.
		return CanonicalObservation{}, fmt.Errorf("%w: invalid material-bearing observation: %w", rpc.ErrInvalidCanonicalResult, err)
	}
	return CanonicalFromSummary(SourceFacts(observation), result)
}

// CanonicalFromSummary pairs already-validated source facts with a saved result.
func CanonicalFromSummary(source rpc.SourceSummary, result CanonicalResult) (CanonicalObservation, error) {
	if err := source.Answer.Validate(source.Exchange); err != nil {
		return CanonicalObservation{}, fmt.Errorf("%w: invalid source facts: %w", rpc.ErrInvalidCanonicalResult, err)
	}
	if source.Source.ID == "" {
		return CanonicalObservation{}, fmt.Errorf("%w: canonical observation has no source identity", rpc.ErrInvalidCanonicalResult)
	}
	cause := SourceCause(source, false)
	if cause != nil && !result.isZero() {
		return CanonicalObservation{}, fmt.Errorf("%w: failed observation %q carries a result", rpc.ErrInvalidCanonicalResult, source.Source.ID)
	}
	if cause == nil && result.isZero() {
		return CanonicalObservation{}, fmt.Errorf("%w: successful observation %q carries no result", rpc.ErrInvalidCanonicalResult, source.Source.ID)
	}
	return CanonicalObservation{source: source, result: result}, nil
}

// Summary returns the bound payload-free source facts.
func (c CanonicalObservation) Summary() rpc.SourceSummary { return c.source }

// Result returns the processed result.
func (c CanonicalObservation) Result() CanonicalResult { return c.result }

// CanonicalOutcomeResolver consumes processed observations under an explicit
// construction rule. It shares clustering, adjudication, verdict and commit
// with the raw resolver.
// Resolution consumes stored results once without re-running their processors.
// Incremental support queries use CanonicalEvaluator instead.
type CanonicalOutcomeResolver interface {
	ResolveCanonicalCorroborated(Corroboration, []CanonicalObservation) (Outcome, error)
}

// CanonicalStrict resolves processed values without a raw normalizer, encoder
// or Resolve entry. It shares ranking, adjudication and commit with Strict.
func CanonicalStrict(compareKind string) CanonicalOutcomeResolver {
	return canonicalStrict{compareKind: compareKind}
}

type canonicalStrict struct{ compareKind string }

func (f canonicalStrict) MethodRule() MethodRule {
	return MethodRule{Resolver: RuleResolverStrict, CompareKind: f.compareKind, KeySource: RuleKeyCanonicalBytes, Result: RuleResultCanonical}
}

func (f canonicalStrict) ResolveCanonicalCorroborated(c Corroboration, obs []CanonicalObservation) (Outcome, error) {
	return f.canonicalCore(c, obs)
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
func (t *CandidateTable) Retain(paired CanonicalObservation) (CanonicalObservation, error) {
	if _, err := CanonicalFromSummary(paired.source, paired.result); err != nil {
		return CanonicalObservation{}, err
	}
	result := paired.result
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
	paired.result.body = body
	return paired, nil
}

// CanonicalEvaluator checks support without committing a body or provenance.
// It reads saved candidates only. Read owns when collection may stop; a final
// Resolve still constructs the full outcome once after cleanup has joined.
type CanonicalEvaluator interface {
	EvaluateCanonical(Corroboration, []CanonicalObservation) (rpc.Decision, error)
}

// CanonicalEncoder checks one admitted payload and returns its canonical JSON
// bytes. Quantity and successful DATA use this shape. A nil encoder means the
// method still returns the representative source's original payload. There is
// no encoder registry; the method file passes the function at assembly.
type CanonicalEncoder func(json.RawMessage) (json.RawMessage, error)

// CanonicalValue is the optional scalar encoder attached at method assembly.
// Policies that do not implement it, and policies whose encoder is nil,
// preserve the selected raw payload. Request handling does not consult the
// method-rule index to find an encoder.
type CanonicalValue interface {
	CanonicalValue(json.RawMessage) (json.RawMessage, error)
}

// CanonicalOf encodes one payload through the resolver's direct capability.
// A missing encoder returns ErrNotCanonicalScalar. An encode failure is
// returned as-is so the caller can record a Fault without shrinking the basis.
func CanonicalOf(policy Resolver, raw json.RawMessage) (json.RawMessage, error) {
	if canonical, ok := policy.(CanonicalValue); ok {
		return canonical.CanonicalValue(raw)
	}
	return nil, rpc.ErrNotCanonicalScalar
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

func resultRule(encode CanonicalEncoder) string {
	if encode != nil {
		return RuleResultCanonical
	}
	return RuleResultRaw
}

// encodeCanonicalValue is the shared canonical-value shell of the resolvers
// that carry one optional encoder: without one the value is not a canonical
// scalar; with one, the encoder speaks.
func encodeCanonicalValue(encode CanonicalEncoder, raw json.RawMessage) (json.RawMessage, error) {
	if encode == nil {
		return nil, rpc.ErrNotCanonicalScalar
	}
	return encode(raw)
}
