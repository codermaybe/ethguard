package broadcast

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/internal/sources/transport"
	"github.com/codermaybe/ethguard/rpc"
)

func writeResourceSource(id string) rpc.SourceAnswer {
	return rpc.SourceAnswer{SourceSummary: rpc.SourceSummary{
		Source: writeSource(id), Attempted: true,
		Exchange: rpc.Exchange{Progress: rpc.ExchangeResponded, HTTPStatus: 200,
			Cause: &transport.BodyLimitError{Source: transport.LocalMethodCap, Limit: 128}},
	}}
}

func writeResourceAnswers(pattern string) []rpc.SourceAnswer {
	answers := make([]rpc.SourceAnswer, len(pattern))
	for i, kind := range pattern {
		id := string(rune('a' + i))
		switch kind {
		case 'S':
			answers[i] = writeHash(id, "0xaaa")
		case 'F':
			answers[i] = writeHash(id, "0xbbb")
		case 'X':
			answers[i] = writeResourceSource(id)
		case 'R':
			answers[i] = writeReject(id)
		case 'A':
			answers[i] = rpc.SourceAnswer{SourceSummary: rpc.SourceSummary{Source: writeSource(id)}}
		default:
			panic("unknown write resource fixture")
		}
	}
	return answers
}

func TestWriteResourceConclusionMatrix(t *testing.T) {
	for _, tc := range []struct {
		name, pattern, hash string
		mode                rpc.CorroborationMode
		floor, required     int
		groups, support     int
		status              rpc.WriteStatus
		reason              rpc.DecisionReason
		want                error
	}{
		{name: "all local", pattern: "XX", required: 2, status: rpc.WriteUnconfirmed, reason: rpc.ReasonResourceLimit, want: rpc.ErrMemoryBudget},
		{name: "one submitted and local", pattern: "SX", hash: "0xaaa", required: 2, groups: 1, support: 1, status: rpc.WriteUnconfirmed, reason: rpc.ReasonResourceLimit, want: rpc.ErrMemoryBudget},
		{name: "quorum survives local", pattern: "SSX", hash: "0xaaa", required: 2, groups: 1, support: 2, status: rpc.WriteAccepted, reason: rpc.ReasonAccepted},
		{name: "foreign quorum survives local", pattern: "FFX", hash: "0xbbb", required: 2, groups: 1, support: 2, status: rpc.WriteUnconfirmed, reason: rpc.ReasonHashMismatch, want: rpc.ErrHashMismatch},
		{name: "foreign candidate may change", pattern: "FX", hash: "0xbbb", required: 2, groups: 1, support: 1, status: rpc.WriteUnconfirmed, reason: rpc.ReasonResourceLimit, want: rpc.ErrMemoryBudget},
		{name: "split may reach quorum", pattern: "SFX", hash: "0xaaa", required: 2, groups: 2, support: 1, status: rpc.WriteUnconfirmed, reason: rpc.ReasonResourceLimit, want: rpc.ErrMemoryBudget},
		{name: "split cannot reach floor", pattern: "SSFXR", hash: "0xaaa", floor: 4, required: 4, groups: 2, support: 2, status: rpc.WriteUnconfirmed, reason: rpc.ReasonConflictingCandidates, want: rpc.ErrConflict},
		{name: "unanimity known split at full floor", pattern: "SFX", hash: "0xaaa", mode: rpc.CorroborationUnanimity, floor: 3, required: 3, groups: 2, support: 1, status: rpc.WriteUnconfirmed, reason: rpc.ReasonConflictingCandidates, want: rpc.ErrConflict},
		{name: "unanimity keeps original majority bound", pattern: "SFX", hash: "0xaaa", mode: rpc.CorroborationUnanimity, required: 2, groups: 2, support: 1, status: rpc.WriteUnconfirmed, reason: rpc.ReasonResourceLimit, want: rpc.ErrMemoryBudget},
		{name: "unanimity sufficient winner keeps original write behavior", pattern: "SSSFX", hash: "0xaaa", mode: rpc.CorroborationUnanimity, required: 3, groups: 2, support: 3, status: rpc.WriteAccepted, reason: rpc.ReasonAccepted},
		{name: "rejections with unknown", pattern: "RRX", required: 2, status: rpc.WriteUnconfirmed, reason: rpc.ReasonResourceLimit, want: rpc.ErrMemoryBudget},
		{name: "forward local retains absence", pattern: "XAA", mode: rpc.CorroborationForwarded, floor: 3, required: 1, status: rpc.WriteUnconfirmed, reason: rpc.ReasonResourceLimit, want: rpc.ErrMemoryBudget},
		{name: "forward accepted", pattern: "SAA", hash: "0xaaa", mode: rpc.CorroborationForwarded, floor: 3, required: 1, groups: 1, support: 1, status: rpc.WriteAccepted, reason: rpc.ReasonAccepted},
		{name: "ordinary foreign below quorum", pattern: "FR", hash: "0xbbb", required: 2, groups: 1, support: 1, status: rpc.WriteUnconfirmed, reason: rpc.ReasonHashMismatch, want: rpc.ErrHashMismatch},
		{name: "ordinary insufficient", pattern: "SR", hash: "0xaaa", required: 2, groups: 1, support: 1, status: rpc.WriteUnconfirmed, reason: rpc.ReasonInsufficientSupport, want: rpc.ErrInsufficientSupport},
		{name: "ordinary rejected", pattern: "RR", required: 2, status: rpc.WriteUnconfirmed, reason: rpc.ReasonRejected, want: rpc.ErrNoValidResponse},
	} {
		t.Run(tc.name, func(t *testing.T) {
			answers := writeResourceAnswers(tc.pattern)
			before := (rpc.WriteDecision{Sources: answers}).Clone()
			fault := errors.New("saved collection fault")
			decision, err := ResolveWriteBroadcast(len(answers), adjudication.Corroboration{Mode: tc.mode, Floor: tc.floor}, "0xaaa", answers, []error{fault})
			if !errors.Is(err, tc.want) || decision.Status != tc.status || decision.Adjudication.Reason != tc.reason {
				t.Fatalf("status=%s reason=%v error=%v", decision.Status, decision.Adjudication.Reason, err)
			}
			if !errors.Is(tc.want, rpc.ErrMemoryBudget) && errors.Is(err, rpc.ErrMemoryBudget) {
				t.Fatal("a stable conclusion joined a local resource cause")
			}
			if decision.SubmittedHash != "0xaaa" || decision.Hash != tc.hash || decision.Adjudication.Basis != len(answers) || decision.Adjudication.Required != tc.required || len(decision.Adjudication.Candidates) != tc.groups || len(writeRelations(decision.Sources, rpc.VerdictSupported)) != tc.support {
				t.Fatalf("candidate facts changed: %+v", decision)
			}
			if len(decision.Faults) != 1 || decision.Faults[0] != fault || !reflect.DeepEqual(before.Sources, answers) { //nolint:errorlint // Decision/source copies must retain the exact original immutable cause or fault instance.
				t.Fatal("faults lost or resolver changed its input")
			}
			for i, answer := range decision.Sources {
				original := answers[i]
				if answer.Attempted != original.Attempted || answer.Exchange != original.Exchange || answer.Answer != original.Answer || answer.Source != original.Source {
					t.Fatalf("source %d changed authoritative facts", i)
				}
				wantRelation := rpc.VerdictUnusable
				if !answer.Attempted {
					wantRelation = rpc.VerdictAbsent
				} else if answer.Hash != "" {
					wantRelation = rpc.VerdictDissented
					if answer.Hash == decision.Hash {
						wantRelation = rpc.VerdictSupported
					}
				}
				if answer.Relation != wantRelation {
					t.Fatalf("source %d relation=%v want %v", i, answer.Relation, wantRelation)
				}
				if errors.Is(tc.want, rpc.ErrMemoryBudget) && tc.pattern[i] == 'X' && !errors.Is(err, original.Exchange.Cause) {
					t.Fatal("resource error dropped an original cause")
				}
			}
		})
	}
}

type writeResourceProtocol struct{ cause error }

func (writeResourceProtocol) Error() string   { return "memory budget exceeded upstream" }
func (writeResourceProtocol) ErrorCode() int  { return -32010 }
func (e writeResourceProtocol) Unwrap() error { return e.cause }

func TestWriteResourceExcludesProtocolHTTPAndControlCauses(t *testing.T) {
	for name, cause := range map[string]error{
		"text only":         errors.New("memory budget exceeded"),
		"canceled":          errors.Join(rpc.ErrMemoryBudget, context.Canceled),
		"deadline":          errors.Join(rpc.ErrMemoryBudget, context.DeadlineExceeded),
		"decision complete": errors.Join(rpc.ErrMemoryBudget, rpc.ErrDecisionComplete),
		"capability":        errors.Join(rpc.ErrMemoryBudget, transport.ErrBoundedReadUnsupported),
		"invalid outcome":   errors.Join(rpc.ErrMemoryBudget, rpc.ErrInvalidOutcome),
		"invalid canonical": errors.Join(rpc.ErrMemoryBudget, rpc.ErrInvalidCanonicalResult),
	} {
		t.Run(name, func(t *testing.T) {
			answer := writeResourceSource("a")
			answer.Exchange.Cause = cause
			decision, err := ResolveWriteBroadcast(1, adjudication.Corroboration{}, "0xaaa", []rpc.SourceAnswer{answer}, nil)
			if !errors.Is(err, rpc.ErrNoValidResponse) || errors.Is(err, rpc.ErrMemoryBudget) || decision.Adjudication.Reason != rpc.ReasonUnassessed || decision.Status != rpc.WriteUnconfirmed || decision.Sources[0].Exchange.Cause != cause { //nolint:errorlint // Decision/source copies must retain the exact original immutable cause or fault instance.
				t.Fatalf("control cause became a local vote: %+v error=%v", decision, err)
			}
		})
	}
	t.Run("HTTP error", func(t *testing.T) {
		answer := writeResourceSource("a")
		answer.Exchange.HTTPStatus = 503
		decision, err := ResolveWriteBroadcast(1, adjudication.Corroboration{}, "0xaaa", []rpc.SourceAnswer{answer}, nil)
		if errors.Is(err, rpc.ErrMemoryBudget) || decision.Adjudication.Reason != rpc.ReasonUnassessed {
			t.Fatalf("HTTP failure became local: %+v error=%v", decision, err)
		}
	})
	t.Run("protocol wrapping memory", func(t *testing.T) {
		answer := writeReject("a")
		answer.Answer.Cause = writeResourceProtocol{cause: rpc.ErrMemoryBudget}
		decision, err := ResolveWriteBroadcast(1, adjudication.Corroboration{}, "0xaaa", []rpc.SourceAnswer{answer}, nil)
		if !errors.Is(err, rpc.ErrNoValidResponse) || errors.Is(err, rpc.ErrMemoryBudget) || decision.Adjudication.Reason != rpc.ReasonRejected || decision.Sources[0].Rejection == nil {
			t.Fatalf("protocol failure became local: %+v error=%v", decision, err)
		}
	})
}

func TestWriteResourceInterpretationRequiresConsistentFacts(t *testing.T) {
	local := writeHash("a", "")
	local.Answer.Interpretation = rpc.Interpretation{Cause: &transport.BodyLimitError{Source: transport.LocalMethodCap, Limit: 128}}
	decision, err := ResolveWriteBroadcast(1, adjudication.Corroboration{}, "0xaaa", []rpc.SourceAnswer{local}, nil)
	if !errors.Is(err, rpc.ErrMemoryBudget) || decision.Adjudication.Reason != rpc.ReasonResourceLimit || decision.Sources[0].Relation != rpc.VerdictUnusable || decision.Sources[0].Answer.Kind != rpc.AnswerResult {
		t.Fatalf("local interpretation lost completed result: %+v error=%v", decision, err)
	}
	for name, mutate := range map[string]func(*rpc.SourceAnswer){
		"forged hash":      func(a *rpc.SourceAnswer) { a.Hash = "0xaaa" },
		"forged rejection": func(a *rpc.SourceAnswer) { a.Rejection = &rpc.RPCError{Code: -32010} },
		"internal failure": func(a *rpc.SourceAnswer) { a.Answer.Interpretation.State = rpc.InterpretationInternalFailure },
		"internal with exchange local": func(a *rpc.SourceAnswer) {
			a.Answer.Interpretation.State = rpc.InterpretationInternalFailure
			a.Exchange.Cause = rpc.ErrMemoryBudget
		},
		"validated with cause": func(a *rpc.SourceAnswer) { a.Answer.Interpretation.State = rpc.InterpretationValidated },
		"not attempted":        func(a *rpc.SourceAnswer) { a.Attempted = false },
		"missing identity":     func(a *rpc.SourceAnswer) { a.Source.ID = "" },
		"incomplete exchange":  func(a *rpc.SourceAnswer) { a.Exchange.Progress = rpc.ExchangeStarted },
	} {
		t.Run(name, func(t *testing.T) {
			answer := local
			mutate(&answer)
			decision, err := ResolveWriteBroadcast(1, adjudication.Corroboration{}, "0xaaa", []rpc.SourceAnswer{answer}, nil)
			if !errors.Is(err, rpc.ErrInvalidOutcome) || errors.Is(err, rpc.ErrMemoryBudget) || decision.Adjudication.Reason != rpc.ReasonInternalFailure {
				t.Fatalf("local cause laundered invalid facts: %+v error=%v", decision, err)
			}
		})
	}
	t.Run("later invalid source defeats earlier local", func(t *testing.T) {
		invalid := writeHash("a", "0xaaa")
		decision, err := ResolveWriteBroadcast(2, adjudication.Corroboration{}, "0xaaa", []rpc.SourceAnswer{local, invalid}, nil)
		if !errors.Is(err, rpc.ErrInvalidOutcome) || decision.Adjudication.Reason != rpc.ReasonInternalFailure {
			t.Fatalf("local terminated before checking every source: %+v error=%v", decision, err)
		}
	})
}

func TestWriteResourceDecisionOwnsCandidatesAndKeepsNotStartedFacts(t *testing.T) {
	answers := writeResourceAnswers("SXR")
	answers[2].Rejection.Data = []byte(`{"original":true}`)
	fault := errors.New("original fault")
	faults := []error{fault}
	decision, err := ResolveWriteBroadcast(3, adjudication.Corroboration{}, "0xaaa", answers, faults)
	if !errors.Is(err, rpc.ErrMemoryBudget) || len(decision.Adjudication.Candidates) != 1 || decision.Sources[2].Rejection == nil {
		t.Fatalf("fixture did not form the expected resource decision: %v", err)
	}
	decision.Adjudication.Candidates[0].Sources[0].ID = "changed candidate"
	decision.Sources[0].Source.ID = "changed source"
	decision.Sources[2].Rejection.Data[0] = '!'
	decision.Faults[0] = nil
	if answers[0].Source.ID != "a" || string(answers[2].Rejection.Data) != `{"original":true}` || faults[0] != fault { //nolint:errorlint // Decision/source copies must retain the exact original immutable cause or fault instance.
		t.Fatal("write decision shared candidate/source/rejection/fault storage")
	}
	local := writeResourceSource("a")
	local.Attempted = false
	local.Exchange.Progress, local.Exchange.HTTPStatus = rpc.ExchangeNotStarted, 0
	decision, err = ResolveWriteBroadcast(1, adjudication.Corroboration{}, "0xaaa", []rpc.SourceAnswer{local}, nil)
	if !errors.Is(err, rpc.ErrMemoryBudget) || decision.Status != rpc.WriteUnknown || decision.Sources[0].Attempted || decision.Sources[0].Exchange.Progress != rpc.ExchangeNotStarted || decision.Sources[0].Relation != rpc.VerdictAbsent || decision.SubmittedHash != "0xaaa" {
		t.Fatal("a source refused before scheduling became an attempted submission")
	}
}
