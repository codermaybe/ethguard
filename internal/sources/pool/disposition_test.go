package pool

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/codermaybe/ethguard/rpc"
	"github.com/codermaybe/ethguard/rpctest"
)

func TestSourceDispositionPreservesFactsAndLocalNeutrality(t *testing.T) {
	ok := rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeCompleted}, Answer: rpc.Answer{Kind: rpc.AnswerResult, Result: []byte(`"0x1"`)}}
	revert := ok
	revert.Answer = rpc.ProtocolAnswer(rpctest.RPCError(3, "execution reverted"))
	server := ok
	server.Answer = rpc.ProtocolAnswer(rpctest.RPCError(-32603, "internal error"))
	excludedRevert := revert
	excludedRevert.Answer.Interpretation = rpc.Interpretation{State: rpc.InterpretationExcluded, Cause: rpc.ErrNoValidResponse}
	excludedResult := ok
	excludedResult.Answer.Interpretation = rpc.Interpretation{State: rpc.InterpretationExcluded, Cause: rpc.ErrNoValidResponse}
	malformed := ok
	malformed.Answer.Interpretation = rpc.Interpretation{State: rpc.InterpretationRejected, Cause: rpc.ErrMalformedResponse}
	internal := ok
	internal.Answer.Interpretation = rpc.Interpretation{State: rpc.InterpretationInternalFailure, Cause: rpc.ErrInvalidCanonicalResult}
	local := rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeStarted, Cause: rpc.ErrMemoryBudget}}
	wire := rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeResponded, HTTPStatus: 503, Cause: errors.New("unavailable")}}
	cases := []struct {
		name         string
		response     rpc.Response
		caller, task error
		want         SourceDisposition
	}{
		{"result", ok, nil, nil, SourceDisposition{HealthDelta: 1, VoteEligible: true}},
		{"revert", revert, nil, nil, SourceDisposition{HealthDelta: 1, VoteEligible: true}},
		{"server", server, nil, nil, SourceDisposition{HealthDelta: -1, VoteEligible: true}},
		{"excluded business error", excludedRevert, nil, nil, SourceDisposition{HealthDelta: 1}},
		{"excluded result", excludedResult, nil, nil, SourceDisposition{HealthDelta: 1}},
		{"malformed method body", malformed, nil, nil, SourceDisposition{HealthDelta: -1}},
		{"internal", internal, nil, nil, SourceDisposition{}},
		{"local", local, nil, nil, SourceDisposition{LocalExcluded: true}},
		{"wire", wire, nil, nil, SourceDisposition{HealthDelta: -1, Retryable: true}},
		{"already healthy then canceled", ok, context.Canceled, context.Canceled, SourceDisposition{HealthDelta: 1, VoteEligible: true}},
		{"caller canceled", rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeStarted, Cause: context.Canceled}}, context.Canceled, context.Canceled, SourceDisposition{}},
		{"early completion", rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeStarted, Cause: rpc.ErrDecisionComplete}}, nil, context.Canceled, SourceDisposition{LocalExcluded: true}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			progress := tc.response.Exchange.Progress
			got := Disposition(tc.response, tc.caller, tc.task)
			if got != tc.want {
				t.Fatalf("disposition=%+v want=%+v", got, tc.want)
			}
			if tc.response.Exchange.Progress != progress {
				t.Fatal("projection changed exchange facts")
			}
		})
	}
}

func TestTransportHandoffCorruptionRetainsCauseWithoutProviderBlame(t *testing.T) {
	original := errors.New("original adapter cause")
	bad := rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeCompleted, HTTPStatus: 200, Cause: original}, Answer: rpc.Answer{Kind: rpc.AnswerResult, Result: []byte(`null`), RPCError: &rpc.RPCError{Code: -32000}}}
	failed := checkedTransportResponse(bad)
	if failed.Validate() != nil || !errors.Is(failed.Err(), rpc.ErrInvalidOutcome) || !errors.Is(failed.Err(), rpc.ErrInvalidResponseState) || !errors.Is(failed.Err(), original) || failed.Exchange.Progress != rpc.ExchangeCompleted || failed.Exchange.HTTPStatus != 200 || failed.Answer.Kind != rpc.AnswerUnassessed {
		t.Fatalf("internal handoff lost valid exchange or cause: %+v / %v", failed, failed.Err())
	}
	if got := Disposition(failed, nil, nil); got.Retryable || got.HealthDelta != 0 || got.VoteEligible {
		t.Fatalf("internal failure became provider failure: %+v", got)
	}
	malformed := rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeCompleted}, Answer: rpc.Answer{Kind: rpc.AnswerInvalid, Cause: rpc.ErrMalformedResponse}}
	kept := checkedTransportResponse(malformed)
	if !errors.Is(kept.Err(), rpc.ErrMalformedResponse) || errors.Is(kept.Err(), rpc.ErrInvalidOutcome) || Disposition(kept, nil, nil).HealthDelta != -1 {
		t.Fatalf("upstream malformed upgraded to internal: %+v", kept)
	}
}

func TestDeferredLocalRejectionDoesNotRecordHealthyTransport(t *testing.T) {
	for _, cause := range []error{rpc.ErrMemoryBudget, rpc.ErrInvalidCanonicalResult, rpc.ErrInvalidOutcome, rpc.ErrInvalidResponseState} {
		t.Run(cause.Error(), func(t *testing.T) {
			source := &Source{}
			emission := Emission{Src: source, Attempted: true, RTT: time.Millisecond, Response: rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeCompleted}, Answer: rpc.Answer{Kind: rpc.AnswerResult, Result: []byte(`null`)}}}
			accountEmission(context.Background(), context.Background(), &emission, true)
			emission.FinalizeHealth(cause)
			emission.FinalizeHealth(nil)
			health := source.Health()
			if health.Successes != 0 || health.Failures != 0 {
				t.Fatalf("local error charged provider: %+v", health)
			}
		})
	}
}

func TestProcessingCancellationPreservesCompletedSourceFactsAndHealth(t *testing.T) {
	for _, kind := range []string{"result", "waiting-result", "rpc", "http", "validated", "validated-before-accounting"} {
		t.Run(kind, func(t *testing.T) {
			source := &Source{}
			response := rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeCompleted}, Answer: rpc.Answer{Kind: rpc.AnswerResult, Result: []byte(`"0x7"`)}}
			wantSuccess, wantFailure := uint64(1), uint64(0)
			switch kind {
			case "waiting-result":
				wantSuccess = 0
			case "rpc":
				response.Answer = rpc.ProtocolAnswer(rpctest.RPCError(-32602, "invalid params"))
				wantSuccess = 1
			case "http":
				response.Exchange.HTTPStatus = 503
				response.Exchange.Cause = errors.New("HTTP unavailable")
				response.Answer = rpc.Answer{}
				wantSuccess, wantFailure = 0, 1
			case "validated", "validated-before-accounting":
				response.Answer.Interpretation = rpc.Interpretation{State: rpc.InterpretationValidated}
				wantSuccess = 1
			}
			emission := Emission{Src: source, Attempted: true, RTT: time.Millisecond, Response: response}
			accountEmission(context.Background(), context.Background(), &emission, true)
			if kind == "validated" {
				emission.FinalizeHealth(nil)
			}
			cause := context.Canceled
			if kind != "result" {
				cause = ProcessingWaitCanceled(cause)
			}
			emission.FinalizeHealth(cause)
			health := source.Health()
			if health.Successes != wantSuccess || health.Failures != wantFailure {
				t.Fatalf("cancel rewrote %s health: %+v", kind, health)
			}
			if emission.Response.Exchange != response.Exchange || emission.Response.Answer.Kind != response.Answer.Kind {
				t.Fatal("deferred health rewrote original facts")
			}
			if kind == "rpc" {
				var got, original rpc.ProtocolError
				if !errors.As(emission.Response.Answer.Cause, &got) || !errors.As(response.Answer.Cause, &original) || got.ErrorCode() != original.ErrorCode() || got.Error() != original.Error() {
					t.Fatal("deferred health rewrote original protocol error")
				}
			}
		})
	}
	canceledResult := rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeCompleted}, Answer: rpc.Answer{Kind: rpc.AnswerResult, Result: []byte(`null`), Interpretation: rpc.Interpretation{State: rpc.InterpretationUnassessed, Cause: ProcessingWaitCanceled(context.Canceled)}}}
	if got := Disposition(canceledResult, context.Canceled, context.Canceled); got.HealthDelta != 0 || got.LocalExcluded || got.VoteEligible {
		t.Fatalf("unprocessed canceled result disposition: %+v", got)
	}
}

func TestProcessingWaitCancellationMarkerPreservesOrdinaryDisposition(t *testing.T) {
	original := errors.New("ordinary failure")
	if ProcessingWaitCanceled(original) != original || ProcessingWaitCanceled(nil) != nil { //nolint:errorlint // Non-context errors must be returned unchanged, without adding a processing marker.
		t.Fatal("non-context error marked as processing wait")
	}
	for _, cause := range []error{context.Canceled, context.DeadlineExceeded} {
		marked := ProcessingWaitCanceled(cause)
		if !errors.Is(marked, cause) {
			t.Fatal("processing marker lost original context cause")
		}
		response := rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeCompleted}, Answer: rpc.Answer{Kind: rpc.AnswerResult, Result: []byte(`null`), Interpretation: rpc.Interpretation{State: rpc.InterpretationUnassessed, Cause: cause}}}
		if got := Disposition(response, cause, cause); got.HealthDelta != 1 {
			t.Fatalf("ordinary cancellation rewrote healthy transport: %+v", got)
		}
		response.Answer.Interpretation.Cause = marked
		if got := Disposition(response, cause, cause); got.HealthDelta != 0 || got.LocalExcluded {
			t.Fatalf("real D wait charged source: %+v", got)
		}
	}
}
