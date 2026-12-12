package adjudication

import (
	"errors"
	"fmt"
	"testing"

	"github.com/codermaybe/ethguard/rpc"
)

type testProtocolErr struct {
	code int
	msg  string
}

func (e testProtocolErr) Error() string  { return e.msg }
func (e testProtocolErr) ErrorCode() int { return e.code }

func TestStateProjection800Combinations(t *testing.T) {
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
	causeVals := []error{nil, testProtocolErr{code: -32000, msg: "cause"}}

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
							summary := rpc.SourceSummary{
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
							}
							if progress == rpc.ExchangeResponded {
								summary.Exchange.HTTPStatus = 502
							}

							resp := rpc.Response{
								Exchange: summary.Exchange,
								Answer: rpc.Answer{
									Kind:           summary.Answer.Kind,
									Cause:          summary.Answer.Cause,
									Interpretation: summary.Answer.Interpretation,
								},
							}
							if kind == rpc.AnswerResult {
								resp.Answer.Result = []byte(`"0x1"`)
							}
							if kind == rpc.AnswerProtocolError && ansCause != nil {
								resp.Answer.RPCError = &rpc.RPCError{Code: -32000, Message: "cause"}
							}
							sumErr := summary.Answer.Validate(summary.Exchange)
							respErr := resp.Validate()
							if errors.Is(respErr, rpc.ErrNoResponse) {
								respErr = nil
							}
							if (sumErr == nil) != (respErr == nil) {
								t.Fatalf("combo %d: AnswerSummary.Validate=%v != Response.Validate=%v", count, sumErr, respErr)
							}

							if SourceCause(summary, true) != nil && SourceCause(summary, false) == nil {
								t.Fatalf("combo %d: SourceCause(true) non-nil while SourceCause(false) is nil", count)
							}

							unattemptedInvalid := !attempted && (progress != rpc.ExchangeNotStarted || kind != rpc.AnswerUnassessed)
							out := UnassessedSources([]rpc.SourceSummary{summary})
							valErr := out.ValidateSources([]rpc.SourceSummary{summary})
							if unattemptedInvalid {
								if !errors.Is(valErr, rpc.ErrInvalidOutcome) {
									t.Fatalf("combo %d: expected ErrInvalidOutcome for unattempted with progress/kind, got %v", count, valErr)
								}
							} else if valErr != nil {
								t.Fatalf("combo %d: UnassessedSources produced invalid outcome: %v", count, valErr)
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

func TestStateProjectionBoundaries(t *testing.T) {
	t.Run("interpretation_cause_boundaries", func(t *testing.T) {
		ex := rpc.Exchange{Progress: rpc.ExchangeCompleted}
		for _, state := range []rpc.InterpretationState{
			rpc.InterpretationUnassessed,
			rpc.InterpretationExcluded,
			rpc.InterpretationRejected,
			rpc.InterpretationInternalFailure,
			rpc.InterpretationValidated,
		} {
			for _, hasCause := range []bool{false, true} {
				var cause error
				if hasCause {
					cause = errors.New("interp cause")
				}
				ans := rpc.AnswerSummary{
					Kind:           rpc.AnswerResult,
					Interpretation: rpc.Interpretation{State: state, Cause: cause},
				}
				err := ans.Validate(ex)
				wantValid := state == rpc.InterpretationUnassessed ||
					(state == rpc.InterpretationValidated && !hasCause) ||
					((state == rpc.InterpretationExcluded || state == rpc.InterpretationRejected || state == rpc.InterpretationInternalFailure) && hasCause)
				if (err == nil) != wantValid {
					t.Errorf("state=%v hasCause=%v: err=%v wantValid=%v", state, hasCause, err, wantValid)
				}
			}
		}
	})

	t.Run("http_status_boundaries", func(t *testing.T) {
		for _, status := range []int{0, 200, 429, 500, 502} {
			s := rpc.SourceSummary{
				Source:    rpc.SourceRef{ID: "s1"},
				Attempted: true,
				Exchange:  rpc.Exchange{Progress: rpc.ExchangeResponded, HTTPStatus: status, Cause: rpc.ErrMemoryBudget},
				Answer:    rpc.AnswerSummary{Kind: rpc.AnswerUnassessed},
			}
			if status >= 400 {
				if cause := SourceResourceCause(s); cause != nil {
					t.Errorf("HTTPStatus=%d: expected nil SourceResourceCause, got %v", status, cause)
				}
			}
		}
	})

	t.Run("payload_presence_boundaries", func(t *testing.T) {
		ex := rpc.Exchange{Progress: rpc.ExchangeCompleted}
		noPayload := rpc.Response{Exchange: ex, Answer: rpc.Answer{Kind: rpc.AnswerResult}}
		if err := noPayload.Validate(); err == nil {
			t.Fatalf("expected error for AnswerResult with nil Result")
		}
		withPayload := rpc.Response{
			Exchange: ex,
			Answer:   rpc.Answer{Kind: rpc.AnswerProtocolError, Cause: testProtocolErr{code: -32000, msg: "err"}, Result: []byte(`"0x1"`)},
		}
		if err := withPayload.Validate(); err == nil {
			t.Fatalf("expected error for AnswerProtocolError with non-empty Result")
		}
	})

	t.Run("protocol_error_code_boundaries", func(t *testing.T) {
		for _, code := range []int{-32603, -32000, 0, 1} {
			s := rpc.SourceSummary{
				Source:    rpc.SourceRef{ID: "s1"},
				Attempted: true,
				Exchange:  rpc.Exchange{Progress: rpc.ExchangeCompleted},
				Answer: rpc.AnswerSummary{
					Kind:  rpc.AnswerProtocolError,
					Cause: testProtocolErr{code: code, msg: fmt.Sprintf("code %d", code)},
				},
			}
			if SourceCause(s, true) != nil {
				t.Errorf("code=%d: expected nil SourceCause(true) for protocol error", code)
			}
			if SourceCause(s, false) == nil {
				t.Errorf("code=%d: expected non-nil SourceCause(false) for protocol error", code)
			}
			if SourceResourceCause(s) != nil {
				t.Errorf("code=%d: expected nil SourceResourceCause for protocol error", code)
			}
		}
	})
}
