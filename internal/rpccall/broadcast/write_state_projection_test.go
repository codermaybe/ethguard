package broadcast

import (
	"errors"
	"testing"

	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/rpc"
)

type broadcastTestProtocolErr struct {
	code int
	msg  string
}

func (e broadcastTestProtocolErr) Error() string  { return e.msg }
func (e broadcastTestProtocolErr) ErrorCode() int { return e.code }

func TestWriteBroadcastStateProjection800Combinations(t *testing.T) {
	attemptedVals := []bool{false, true}
	progressVals := []rpc.ExchangeProgress{
		rpc.ExchangeNotStarted,
		rpc.ExchangeStarted,
		rpc.ExchangeResponded,
		rpc.ExchangeCompleted,
	}
	kindVals := []rpc.AnswerKind{
		rpc.AnswerUnassessed,
		rpc.AnswerMissing,
		rpc.AnswerInvalid,
		rpc.AnswerProtocolError,
		rpc.AnswerResult,
	}
	interpVals := []rpc.InterpretationState{
		rpc.InterpretationUnassessed,
		rpc.InterpretationExcluded,
		rpc.InterpretationRejected,
		rpc.InterpretationInternalFailure,
		rpc.InterpretationValidated,
	}
	causeVals := []error{nil, broadcastTestProtocolErr{code: -32000, msg: "cause"}}

	count := 0
	for _, attempted := range attemptedVals {
		for _, progress := range progressVals {
			for _, kind := range kindVals {
				for _, interpState := range interpVals {
					for _, ansCause := range causeVals {
						for _, exCause := range causeVals {
							count++
							var interpCause error
							if interpState == rpc.InterpretationExcluded || interpState == rpc.InterpretationRejected || interpState == rpc.InterpretationInternalFailure {
								interpCause = errors.New("interp")
							}
							ans := rpc.SourceAnswer{
								SourceSummary: rpc.SourceSummary{
									Source:    rpc.SourceRef{ID: "s1"},
									Attempted: attempted,
									Exchange: rpc.Exchange{
										Progress: progress,
										Cause:    exCause,
									},
									Answer: rpc.AnswerSummary{
										Kind:           kind,
										Cause:          ansCause,
										Interpretation: rpc.Interpretation{State: interpState, Cause: interpCause},
									},
								},
							}
							if progress == rpc.ExchangeResponded {
								ans.Exchange.HTTPStatus = 502
							}
							if kind == rpc.AnswerResult && interpState == rpc.InterpretationValidated && progress == rpc.ExchangeCompleted && exCause == nil {
								ans.Hash = "0xaaa"
							}
							if kind == rpc.AnswerProtocolError && interpState == rpc.InterpretationValidated && exCause == nil && ansCause != nil {
								ans.Rejection = &rpc.RPCError{Code: -32000, Message: "cause"}
							}

							decision, err := ResolveWriteBroadcast(1, adjudication.Corroboration{Mode: rpc.CorroborationMajority, Floor: 1}, "0xaaa", []rpc.SourceAnswer{ans}, nil)
							if err == nil {
								if decision.Status != rpc.WriteAccepted || decision.Adjudication.Reason != rpc.ReasonAccepted {
									t.Fatalf("combo %d: nil err but status=%v reason=%v", count, decision.Status, decision.Adjudication.Reason)
								}
								if decision.Sources[0].Relation != rpc.VerdictSupported {
									t.Fatalf("combo %d: accepted source relation=%v want VerdictSupported", count, decision.Sources[0].Relation)
								}
								continue
							}
							if errors.Is(err, rpc.ErrInvalidOutcome) {
								if decision.Adjudication.Reason != rpc.ReasonInternalFailure {
									t.Fatalf("combo %d: ErrInvalidOutcome but reason=%v", count, decision.Adjudication.Reason)
								}
								continue
							}
							if !attempted && decision.Sources[0].Relation != rpc.VerdictAbsent {
								t.Fatalf("combo %d: unattempted relation=%v want VerdictAbsent", count, decision.Sources[0].Relation)
							}
							if attempted && decision.Sources[0].Relation != rpc.VerdictUnusable {
								t.Fatalf("combo %d: attempted non-hash relation=%v want VerdictUnusable", count, decision.Sources[0].Relation)
							}
						}
					}
				}
			}
		}
	}
	if count != 800 {
		t.Fatalf("expected 800 combinations, ran %d", count)
	}
}

func TestWriteBroadcastProtocolErrorCodeBoundaries(t *testing.T) {
	for _, tc := range []struct {
		name      string
		errCode   int
		rejCode   int
		wantInval bool
	}{
		{"matching_negative", -32000, -32000, false},
		{"matching_zero", 0, 0, false},
		{"mismatch_code", -32000, -32603, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ans := rpc.SourceAnswer{
				SourceSummary: rpc.SourceSummary{
					Source:    rpc.SourceRef{ID: "s1"},
					Attempted: true,
					Exchange:  rpc.Exchange{Progress: rpc.ExchangeCompleted},
					Answer: rpc.AnswerSummary{
						Kind:           rpc.AnswerProtocolError,
						Cause:          broadcastTestProtocolErr{code: tc.errCode, msg: "rejected"},
						Interpretation: rpc.Interpretation{State: rpc.InterpretationValidated},
					},
				},
				Rejection: &rpc.RPCError{Code: tc.rejCode, Message: "rejected"},
			}
			decision, err := ResolveWriteBroadcast(1, adjudication.Corroboration{Mode: rpc.CorroborationMajority, Floor: 1}, "0xaaa", []rpc.SourceAnswer{ans}, nil)
			if tc.wantInval {
				if !errors.Is(err, rpc.ErrInvalidOutcome) || decision.Adjudication.Reason != rpc.ReasonInternalFailure {
					t.Fatalf("expected ErrInvalidOutcome, got err=%v reason=%v", err, decision.Adjudication.Reason)
				}
			} else {
				if !errors.Is(err, rpc.ErrNoValidResponse) || decision.Adjudication.Reason != rpc.ReasonRejected {
					t.Fatalf("expected ErrNoValidResponse/ReasonRejected, got err=%v reason=%v", err, decision.Adjudication.Reason)
				}
			}
		})
	}
}
