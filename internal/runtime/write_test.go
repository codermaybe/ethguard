package runtime

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/codermaybe/ethguard/rpc"
)

func TestReceiptObservationRequiresFormedMethodMeaning(t *testing.T) {
	result := rpc.SourceSummary{Exchange: rpc.Exchange{Progress: rpc.ExchangeCompleted}, Answer: rpc.AnswerSummary{Kind: rpc.AnswerResult}}
	rejected := result
	rejected.Answer.Interpretation = rpc.Interpretation{State: rpc.InterpretationRejected, Cause: rpc.ErrMalformedResponse}
	validated := result
	validated.Answer.Interpretation.State = rpc.InterpretationValidated
	admitted := result
	admitted.Answer.Interpretation.State = rpc.InterpretationAdmitted
	protocol := rpc.SourceSummary{Answer: rpc.AnswerSummary{Kind: rpc.AnswerProtocolError,
		Interpretation: rpc.Interpretation{State: rpc.InterpretationExcluded, Cause: rpc.ErrNoValidResponse}}}
	for _, tc := range []struct {
		name     string
		decision *rpc.Decision
		want     bool
	}{
		{"no decision", nil, false},
		{"null accepted", &rpc.Decision{Status: rpc.Corroborated, Value: json.RawMessage(`null`), Adjudication: rpc.Adjudication{Reason: rpc.ReasonAccepted}}, true},
		{"conflict remains unknown", &rpc.Decision{Status: rpc.Unknown, Adjudication: rpc.Adjudication{Reason: rpc.ReasonConflictingCandidates}}, true},
		{"single group below support", &rpc.Decision{Adjudication: rpc.Adjudication{Reason: rpc.ReasonInsufficientSupport}}, true},
		{"selected guarantee unmet", &rpc.Decision{Status: rpc.Selected, Adjudication: rpc.Adjudication{Reason: rpc.ReasonGuaranteeNotMet}}, true},
		{"method rejected before resolver", &rpc.Decision{Sources: []rpc.SourceSummary{rejected}}, true},
		{"validated before cancellation", &rpc.Decision{Sources: []rpc.SourceSummary{validated}}, true},
		{"admission alone", &rpc.Decision{Sources: []rpc.SourceSummary{admitted}}, false},
		{"protocol outside method domain", &rpc.Decision{Adjudication: rpc.Adjudication{Reason: rpc.ReasonNoCandidate}, Sources: []rpc.SourceSummary{protocol}}, false},
		{"communication alone", &rpc.Decision{Sources: []rpc.SourceSummary{{Exchange: rpc.Exchange{Progress: rpc.ExchangeStarted, Cause: context.Canceled}}}}, false},
		{"internal abort after processing", &rpc.Decision{Adjudication: rpc.Adjudication{Reason: rpc.ReasonInternalFailure}, Sources: []rpc.SourceSummary{validated, rejected}}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := formedReceiptObservation(tc.decision); got != tc.want {
				t.Fatalf("observation=%v, want %v: %+v", got, tc.want, tc.decision)
			}
		})
	}
}
