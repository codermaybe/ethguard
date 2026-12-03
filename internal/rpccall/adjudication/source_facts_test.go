package adjudication

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"testing"

	"github.com/codermaybe/ethguard/rpc"
	"github.com/codermaybe/ethguard/rpctest"
)

func TestSourceCauseMatchesMaterialProjection(t *testing.T) {
	protocol := rpctest.RPCErrorWithData(3, "reverted", json.RawMessage(`"0xaa"`), true)
	for _, response := range []rpc.Response{
		{},
		{Exchange: rpc.Exchange{Progress: rpc.ExchangeStarted, Cause: context.Canceled}},
		{Exchange: rpc.Exchange{Progress: rpc.ExchangeResponded, HTTPStatus: 200, Cause: rpc.ErrMemoryBudget}},
		{Exchange: rpc.Exchange{Progress: rpc.ExchangeCompleted}, Answer: rpc.Answer{Kind: rpc.AnswerResult, Result: json.RawMessage(`null`)}},
		{Exchange: rpc.Exchange{Progress: rpc.ExchangeCompleted}, Answer: rpc.Answer{Kind: rpc.AnswerResult, Result: json.RawMessage(`null`), Interpretation: rpc.Interpretation{State: rpc.InterpretationRejected, Cause: rpc.ErrMalformedResponse}}},
		{Exchange: rpc.Exchange{Progress: rpc.ExchangeCompleted}, Answer: rpc.ProtocolAnswer(protocol)},
	} {
		facts := SourceFacts(rpc.Observation{Attempted: true, Source: rpc.SourceRef{ID: "a"}, Response: response})
		for _, includeProtocol := range []bool{false, true} {
			got, want := SourceCause(facts, includeProtocol), response.CandidateErr(includeProtocol)
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("projection differs: %+v include=%t got=%v want=%v", facts, includeProtocol, got, want)
			}
		}
		if facts.Exchange != response.Exchange {
			t.Fatal("projection changed communication progress")
		}
	}
	facts := SourceFacts(rpc.Observation{Response: rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeCompleted}, Answer: rpc.ProtocolAnswer(protocol)}})
	var retained rpc.ProtocolError
	if !errors.As(SourceCause(facts, false), &retained) || retained.ErrorCode() != 3 {
		t.Fatal("protocol capability lost")
	}
}

func TestCanonicalBoundaryRejectsReleasedResponseButAcceptsSummary(t *testing.T) {
	material := rpc.Observation{Attempted: true, Source: rpc.SourceRef{ID: "a"}, Response: rpc.Response{
		Exchange: rpc.Exchange{Progress: rpc.ExchangeCompleted, HTTPStatus: 200},
		Answer:   rpc.Answer{Kind: rpc.AnswerResult, Result: json.RawMessage(`"raw"`), Interpretation: rpc.Interpretation{State: rpc.InterpretationRejected, Cause: rpc.ErrMalformedResponse}},
	}}
	facts := SourceFacts(material)
	material.Response.Answer.Result = nil
	if _, err := NewCanonicalObservation(material, CanonicalResult{}); !errors.Is(err, rpc.ErrInvalidCanonicalResult) {
		t.Fatalf("released Response crossed raw boundary: %v", err)
	}
	paired, err := CanonicalFromSummary(facts, CanonicalResult{})
	if err != nil || !errors.Is(SourceCause(paired.Summary(), false), rpc.ErrMalformedResponse) {
		t.Fatalf("summary lost refusal: %+v %v", paired, err)
	}
}
