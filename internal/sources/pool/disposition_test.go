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

func TestDeferredLocalRejectionDoesNotRecordHealthyTransport(t *testing.T) {
	for _, cause := range []error{rpc.ErrMemoryBudget, rpc.ErrInvalidCanonicalResult, rpc.ErrInvalidOutcome} {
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
