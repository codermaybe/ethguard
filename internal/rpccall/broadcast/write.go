package broadcast

import (
	"errors"
	"fmt"
	"sort"

	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/rpc"
)

// ResolveWriteBroadcast clusters already interpreted write answers against
// the frozen basis and binds the winner to the locally submitted transaction.
// Minority dissent does not defeat a quorum; a foreign winning hash does.
func ResolveWriteBroadcast(basis int, rule adjudication.Corroboration, expectedHash string, answers []rpc.SourceAnswer, faults []error) (rpc.WriteDecision, error) {
	return ResolveWriteBroadcastWithScope(basis, rule, expectedHash, answers, faults, nil)
}

// ResolveWriteBroadcastWithScope releases only around error-contract queries.
// Cloning, clustering and the decision remain within the caller's processing
// permit. Local resource refusals retain candidates without inventing support.
func ResolveWriteBroadcastWithScope(basis int, rule adjudication.Corroboration, expectedHash string, answers []rpc.SourceAnswer, faults []error, scope *adjudication.ProcessingScope) (rpc.WriteDecision, error) {
	decision := rpc.WriteDecision{SubmittedHash: expectedHash,
		Adjudication: rpc.Adjudication{Basis: basis, Required: rule.Required(basis), Reason: rpc.ReasonNoCandidate},
	}
	if rule.Mode == rpc.CorroborationForwarded {
		decision.Adjudication.Required = 1
	}
	if err := scope.Resume(); err != nil {
		return decision, err
	}
	decision.Sources = answers
	decision = decision.Clone()
	decision.Faults = append([]error(nil), faults...)
	// A later validation hook may interrupt processing. Already scheduled
	// members remain attempted even when their slot has not been visited yet.
	for _, answer := range decision.Sources {
		if answer.Attempted {
			decision.Status = rpc.WriteUnconfirmed
			break
		}
	}
	invalid := func(message string) (rpc.WriteDecision, error) {
		decision.Adjudication.Reason = rpc.ReasonInternalFailure
		return decision, fmt.Errorf("write: %s: %w", message, rpc.ErrInvalidOutcome)
	}
	if expectedHash == "" || basis < 0 || basis != len(answers) || rule.Mode < rpc.CorroborationMajority || rule.Mode > rpc.CorroborationForwarded || rule.Floor < 0 {
		return invalid("missing submitted hash or inconsistent voting basis")
	}
	facts, invalidMsg, err := admitWriteAnswers(decision.Sources, scope)
	if err != nil {
		return decision, err
	}
	if invalidMsg != "" {
		return invalid(invalidMsg)
	}
	return decideWriteBroadcast(decision, facts)
}

type writeSourceKind uint8

const (
	writeSourceUnusable writeSourceKind = iota
	writeSourceHash
	writeSourceRejected
	writeSourceLocalResource
	writeSourceMalformed
)

type writeSourceFact struct {
	source     rpc.SourceRef
	attempted  bool
	kind       writeSourceKind
	hash       string
	localCause error
}

// admitWriteAnswers runs Phase 1: structural admission and all external
// error-contract queries (Answer.Validate, SourceResourceCause, ProtocolError)
// under scope.Outside, producing normalized per-source facts.
func admitWriteAnswers(sources []rpc.SourceAnswer, scope *adjudication.ProcessingScope) ([]writeSourceFact, string, error) {
	facts := make([]writeSourceFact, len(sources))
	seen := make(map[string]bool, len(sources))
	for i := range sources {
		fact, invalidMsg, err := admitWriteAnswer(&sources[i], seen, scope)
		if err != nil || invalidMsg != "" {
			return nil, invalidMsg, err
		}
		facts[i] = fact
	}
	return facts, "", nil
}

func admitWriteAnswer(answer *rpc.SourceAnswer, seen map[string]bool, scope *adjudication.ProcessingScope) (writeSourceFact, string, error) {
	if answer.Source.ID == "" || seen[answer.Source.ID] {
		return writeSourceFact{}, "duplicate or missing source identity", nil
	}
	if !answer.Attempted && (answer.Exchange.Progress != rpc.ExchangeNotStarted || answer.Answer.Kind != rpc.AnswerUnassessed) {
		return writeSourceFact{}, "unattempted source carries an exchange or answer", nil
	}
	var validationErr error
	if err := scope.Outside(func() error { validationErr = answer.Answer.Validate(answer.Exchange); return nil }); err != nil {
		return writeSourceFact{}, "", err
	}
	if validationErr != nil {
		return writeSourceFact{}, "invalid source response summary", nil
	}
	if msg := validateWriteAnswerCause(answer); msg != "" {
		return writeSourceFact{}, msg, nil
	}
	seen[answer.Source.ID] = true
	if answer.Answer.Interpretation.State == rpc.InterpretationInternalFailure {
		return writeSourceFact{}, "internal write interpretation failure", nil
	}
	var localCause error
	if err := scope.Outside(func() error { localCause = adjudication.SourceResourceCause(answer.SourceSummary); return nil }); err != nil {
		return writeSourceFact{}, "", err
	}
	fact := writeSourceFact{source: answer.Source, attempted: answer.Attempted}
	switch {
	case answer.Hash != "":
		if answer.Rejection != nil || answer.Answer.Kind != rpc.AnswerResult || answer.Answer.Interpretation.State != rpc.InterpretationValidated || answer.Exchange.Progress != rpc.ExchangeCompleted || answer.Exchange.Cause != nil {
			return writeSourceFact{}, "hash without validated result", nil
		}
		fact.kind = writeSourceHash
		fact.hash = answer.Hash
	case answer.Rejection != nil:
		if answer.Answer.Kind != rpc.AnswerProtocolError || answer.Answer.Interpretation.State != rpc.InterpretationValidated || answer.Exchange.Cause != nil {
			return writeSourceFact{}, "rejection without validated protocol error", nil
		}
		var matches bool
		if err := scope.Outside(func() error {
			var protocol rpc.ProtocolError
			matches = errors.As(answer.Answer.Cause, &protocol) && protocol.ErrorCode() == answer.Rejection.Code
			return nil
		}); err != nil {
			return writeSourceFact{}, "", err
		}
		if !matches {
			return writeSourceFact{}, "rejection without validated protocol error", nil
		}
		fact.kind = writeSourceRejected
	case localCause != nil:
		// Structural checks already passed. A locally interrupted method
		// may retain a Result without having formed a hash or rejection.
		fact.kind = writeSourceLocalResource
		fact.localCause = localCause
	case answer.Exchange.Cause != nil:
		// A communication termination retains any answer already observed.
	case answer.Answer.Kind == rpc.AnswerProtocolError:
		return writeSourceFact{}, "protocol answer without write rejection", nil
	case answer.Answer.Kind == rpc.AnswerResult && answer.Answer.Interpretation.State != rpc.InterpretationRejected:
		return writeSourceFact{}, "result without a write method judgment", nil
	case answer.Answer.Kind == rpc.AnswerInvalid || (answer.Answer.Kind == rpc.AnswerResult && answer.Answer.Interpretation.State == rpc.InterpretationRejected):
		fact.kind = writeSourceMalformed
	}
	return fact, "", nil
}

func validateWriteAnswerCause(answer *rpc.SourceAnswer) string {
	switch answer.Answer.Kind {
	case rpc.AnswerUnassessed:
		if answer.Answer.Cause != nil || (answer.Attempted && answer.Exchange.Cause == nil) {
			return "unassessed answer without termination"
		}
	case rpc.AnswerResult:
		if answer.Answer.Cause != nil {
			return "result with protocol cause"
		}
	case rpc.AnswerMissing, rpc.AnswerInvalid, rpc.AnswerProtocolError:
		if answer.Answer.Cause == nil {
			return "missing answer cause"
		}
	}
	return ""
}

// decideWriteBroadcast runs Phase 2: pure in-memory clustering, sorting,
// relation marking, and quorum/conflict/resource-limit decision.
func decideWriteBroadcast(decision rpc.WriteDecision, facts []writeSourceFact) (rpc.WriteDecision, error) {
	clusters := make(map[string][]rpc.SourceRef)
	rejected, malformed := 0, 0
	var localCauses []error
	for _, fact := range facts {
		switch fact.kind {
		case writeSourceHash:
			clusters[fact.hash] = append(clusters[fact.hash], fact.source)
		case writeSourceRejected:
			rejected++
		case writeSourceLocalResource:
			localCauses = append(localCauses, fact.localCause)
		case writeSourceMalformed:
			malformed++
		}
	}
	hashes := make([]string, 0, len(clusters))
	for hash := range clusters {
		hashes = append(hashes, hash)
	}
	sort.Slice(hashes, func(i, j int) bool {
		if len(clusters[hashes[i]]) != len(clusters[hashes[j]]) {
			return len(clusters[hashes[i]]) > len(clusters[hashes[j]])
		}
		return hashes[i] < hashes[j]
	})
	for _, hash := range hashes {
		decision.Adjudication.Candidates = append(decision.Adjudication.Candidates, rpc.CandidateGroup{Sources: clusters[hash]})
	}
	agreement := 0
	if len(hashes) > 0 {
		decision.Hash = hashes[0]
		agreement = len(clusters[decision.Hash])
	}
	for i, fact := range facts {
		answer := &decision.Sources[i]
		switch {
		case !fact.attempted:
			answer.Relation = rpc.VerdictAbsent
		case fact.kind == writeSourceHash && fact.hash == decision.Hash:
			answer.Relation = rpc.VerdictSupported
		case fact.kind == writeSourceHash:
			answer.Relation = rpc.VerdictDissented
		default:
			answer.Relation = rpc.VerdictUnusable
		}
	}
	if len(localCauses) > 0 && agreement < decision.Adjudication.Required &&
		!(len(hashes) > 1 && agreement+len(localCauses) < decision.Adjudication.Required) {
		decision.Adjudication.Reason = rpc.ReasonResourceLimit
		// Joining keeps the original capabilities without rendering arbitrary
		// Error text or retaining an unbounded formatting buffer in this call.
		return decision, errors.Join(errors.New("write: locally unavailable answers may change the result"), errors.Join(localCauses...))
	}
	if len(hashes) > 1 && agreement < decision.Adjudication.Required {
		decision.Adjudication.Reason = rpc.ReasonConflictingCandidates
		return decision, fmt.Errorf("write: %d hash groups below required support %d: %w", len(hashes), decision.Adjudication.Required, rpc.ErrConflict)
	}
	if decision.Hash != "" && decision.Hash != decision.SubmittedHash {
		decision.Adjudication.Reason = rpc.ReasonHashMismatch
		return decision, fmt.Errorf("write: reported hash %s differs from submitted hash %s: %w", decision.Hash, decision.SubmittedHash, rpc.ErrHashMismatch)
	}
	if agreement >= decision.Adjudication.Required {
		decision.Status, decision.Adjudication.Reason = rpc.WriteAccepted, rpc.ReasonAccepted
		return decision, nil
	}
	if len(hashes) == 1 {
		decision.Adjudication.Reason = rpc.ReasonInsufficientSupport
		return decision, fmt.Errorf("write: hash agreement %d below required %d: %w", agreement, decision.Adjudication.Required, rpc.ErrInsufficientSupport)
	}
	if malformed > 0 {
		return decision, fmt.Errorf("write: no method-valid hash: %w", rpc.ErrMalformedResponse)
	}
	if rejected > 0 {
		decision.Adjudication.Reason = rpc.ReasonRejected
		return decision, fmt.Errorf("write: answering sources rejected: %w", rpc.ErrNoValidResponse)
	}
	decision.Adjudication.Reason = rpc.ReasonUnassessed
	return decision, fmt.Errorf("write: no protocol answer evaluated: %w", rpc.ErrNoValidResponse)
}
