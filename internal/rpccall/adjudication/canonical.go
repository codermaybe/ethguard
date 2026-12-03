package adjudication

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"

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
// source's raw response, and the same-source caller the admission phase
// already binds. A processor failure is the method's own admission-class
// verdict for that source; a processor must return a zero result whenever it
// returns a non-nil error, and a non-zero result beside an error is the
// internal contract error, not a provider fault.
type CanonicalProcessor func(context.Context, rpc.Request, json.RawMessage, rpc.AdmissionCaller) (CanonicalResult, error)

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
	if len(value) == 0 {
		return CanonicalResult{}, fmt.Errorf("%w: empty canonical value", rpc.ErrInvalidCanonicalResult)
	}
	if !json.Valid(value) {
		return CanonicalResult{}, fmt.Errorf("%w: canonical value is not valid JSON", rpc.ErrInvalidCanonicalResult)
	}
	result := CanonicalResult{body: &canonicalBody{value: bytes.Clone(value), digest: sha256.Sum256(value)}}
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

// CanonicalObservation pairs source facts with an immutable processed result.
// NewCanonicalObservation preserves the supplied material. CompactCanonicalObservation
// and CandidateTable.Retain replace its result body with a borrowed view after raw
// capture/binding/extraction finish. Source provenance stays on CanonicalResult,
// independently for each member. Failed slots retain facts without a result.
type CanonicalObservation struct {
	observation rpc.Observation
	result      CanonicalResult
}

// NewCanonicalObservation validates the slot pairing: a failed observation
// carries no result, a successful one must. The source identity must be
// present — the resolver clusters and classifies by it — and the result's
// bytes are not written back into the observation.
func NewCanonicalObservation(observation rpc.Observation, result CanonicalResult) (CanonicalObservation, error) {
	if observation.Source.ID == "" {
		return CanonicalObservation{}, fmt.Errorf("%w: canonical observation has no source identity", rpc.ErrInvalidCanonicalResult)
	}
	cause := canonicalObservationCause(observation.Response)
	if cause != nil && !result.isZero() {
		return CanonicalObservation{}, fmt.Errorf("%w: failed observation %q carries a result", rpc.ErrInvalidCanonicalResult, observation.Source.ID)
	}
	if cause == nil && result.isZero() {
		return CanonicalObservation{}, fmt.Errorf("%w: successful observation %q carries no result", rpc.ErrInvalidCanonicalResult, observation.Source.ID)
	}
	if !result.isZero() && observation.Response.Validate() != nil {
		return CanonicalObservation{}, fmt.Errorf("%w: successful observation %q has invalid response facts", rpc.ErrInvalidCanonicalResult, observation.Source.ID)
	}
	return CanonicalObservation{observation: observation, result: result}, nil
}

// Failed compact observations retain validated facts after their body is
// released. Pairing must not reinterpret missing payload as a new failure.
func canonicalObservationCause(response rpc.Response) error {
	answer := response.Answer
	if err := (rpc.AnswerSummary{Kind: answer.Kind, Cause: answer.Cause, Interpretation: answer.Interpretation}).Validate(response.Exchange); err != nil {
		return err
	}
	if response.Exchange.Cause != nil {
		return response.Exchange.Cause
	}
	if answer.Interpretation.Cause != nil {
		return answer.Interpretation.Cause
	}
	if answer.Cause != nil {
		return answer.Cause
	}
	if answer.Kind != rpc.AnswerResult {
		return rpc.ErrNoResponse
	}
	return nil
}

// Observation returns the bound read-only view. Its payload may be raw or
// interned canonical material, depending on which constructor created it.
func (c CanonicalObservation) Observation() rpc.Observation { return c.observation }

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

// CompactCanonicalObservation replaces an admitted raw body with its borrowed
// immutable canonical value, without candidate indexing or deduplication.
// Binding, capture and field extraction must finish before installing this view.
// Forward and source-local pending use it directly; corroborating Retain adds body sharing.
func CompactCanonicalObservation(observation rpc.Observation, result CanonicalResult) (CanonicalObservation, error) {
	paired, err := NewCanonicalObservation(observation, result)
	if err != nil {
		return CanonicalObservation{}, err
	}
	paired.observation.Evidence = nil
	if result.isZero() {
		paired.observation.Response.Answer.Result = nil
	} else {
		paired.observation.Response.Answer.Result = result.body.value
	}
	return paired, nil
}

// Retain replaces a fully processed source's raw result with a read-only view
// of the interned canonical body. The caller must finish binding, capture and
// extension extraction first. The returned observation is internal material,
// not a raw provider capture; consumers must not mutate its borrowed bytes.
func (t *CandidateTable) Retain(observation rpc.Observation, result CanonicalResult) (CanonicalObservation, error) {
	paired, err := CompactCanonicalObservation(observation, result)
	if err != nil {
		return CanonicalObservation{}, err
	}
	if result.isZero() {
		paired.observation.Response.Answer.Result = nil
		paired.observation.Evidence = nil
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
	paired.observation.Response.Answer.Result = body.value
	paired.observation.Evidence = nil
	return paired, nil
}

// CanonicalEvaluator checks support without committing a body or provenance.
// It reads saved candidates only. Read owns when collection may stop; a final
// Resolve still constructs the full outcome once after cleanup has joined.
type CanonicalEvaluator interface {
	EvaluateCanonical(Corroboration, []CanonicalObservation) (rpc.Decision, error)
}
