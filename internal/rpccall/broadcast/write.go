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
	clusters := make(map[string][]rpc.SourceRef)
	seen := make(map[string]bool, len(answers))
	rejected, malformed := 0, 0
	var localCauses []error
	for i := range decision.Sources {
		answer := &decision.Sources[i]
		if answer.Source.ID == "" || seen[answer.Source.ID] {
			return invalid("duplicate or missing source identity")
		}
		if !answer.Attempted && (answer.Exchange.Progress != rpc.ExchangeNotStarted || answer.Answer.Kind != rpc.AnswerUnassessed) {
			return invalid("unattempted source carries an exchange or answer")
		}
		var validationErr error
		if err := scope.Outside(func() error { validationErr = answer.Answer.Validate(answer.Exchange); return nil }); err != nil {
			return decision, err
		}
		if validationErr != nil {
			return invalid("invalid source response summary")
		}
		switch answer.Answer.Kind {
		case rpc.AnswerUnassessed:
			if answer.Answer.Cause != nil || (answer.Attempted && answer.Exchange.Cause == nil) {
				return invalid("unassessed answer without termination")
			}
		case rpc.AnswerResult:
			if answer.Answer.Cause != nil {
				return invalid("result with protocol cause")
			}
		case rpc.AnswerMissing, rpc.AnswerInvalid, rpc.AnswerProtocolError:
			if answer.Answer.Cause == nil {
				return invalid("missing answer cause")
			}
		}
		seen[answer.Source.ID] = true
		answer.Relation = rpc.VerdictUnusable
		if !answer.Attempted {
			answer.Relation = rpc.VerdictAbsent
		}
		if answer.Answer.Interpretation.State == rpc.InterpretationInternalFailure {
			return invalid("internal write interpretation failure")
		}
		var localCause error
		if err := scope.Outside(func() error { localCause = adjudication.SourceResourceCause(answer.SourceSummary); return nil }); err != nil {
			return decision, err
		}
		switch {
		case answer.Hash != "":
			if answer.Rejection != nil || answer.Answer.Kind != rpc.AnswerResult || answer.Answer.Interpretation.State != rpc.InterpretationValidated || answer.Exchange.Progress != rpc.ExchangeCompleted || answer.Exchange.Cause != nil {
				return invalid("hash without validated result")
			}
			clusters[answer.Hash] = append(clusters[answer.Hash], answer.Source)
		case answer.Rejection != nil:
			if answer.Answer.Kind != rpc.AnswerProtocolError || answer.Answer.Interpretation.State != rpc.InterpretationValidated || answer.Exchange.Cause != nil {
				return invalid("rejection without validated protocol error")
			}
			var matches bool
			if err := scope.Outside(func() error {
				var protocol rpc.ProtocolError
				matches = errors.As(answer.Answer.Cause, &protocol) && protocol.ErrorCode() == answer.Rejection.Code
				return nil
			}); err != nil {
				return decision, err
			}
			if !matches {
				return invalid("rejection without validated protocol error")
			}
			rejected++
		case localCause != nil:
			// Structural checks already passed. A locally interrupted method
			// may retain a Result without having formed a hash or rejection.
			localCauses = append(localCauses, localCause)
		case answer.Exchange.Cause != nil:
			// A communication termination retains any answer already observed.
		case answer.Answer.Kind == rpc.AnswerProtocolError:
			return invalid("protocol answer without write rejection")
		case answer.Answer.Kind == rpc.AnswerResult && answer.Answer.Interpretation.State != rpc.InterpretationRejected:
			return invalid("result without a write method judgment")
		case answer.Answer.Kind == rpc.AnswerInvalid || (answer.Answer.Kind == rpc.AnswerResult && answer.Answer.Interpretation.State == rpc.InterpretationRejected):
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
	for i := range decision.Sources {
		answer := &decision.Sources[i]
		if answer.Hash != "" {
			answer.Relation = rpc.VerdictDissented
			if answer.Hash == decision.Hash {
				answer.Relation = rpc.VerdictSupported
			}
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
