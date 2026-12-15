package read

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/internal/sources/pool"
	"github.com/codermaybe/ethguard/rpc"
)

func TestAttemptClassifierAppliesVerdictToPayloadFreeFacts(t *testing.T) {
	source := namedSources(t, "facts")[0]
	rejected := rpc.Interpretation{State: rpc.InterpretationRejected, Cause: errors.New("outside method value domain")}
	validated := rpc.Interpretation{State: rpc.InterpretationValidated}
	// Inputs are complete wire responses; compaction moves only their facts.
	result := rpc.Response{
		Exchange: rpc.Exchange{Progress: rpc.ExchangeCompleted},
		Answer:   rpc.Answer{Kind: rpc.AnswerResult, Result: json.RawMessage(`null`), Interpretation: validated},
	}
	protocol := rpc.Response{
		Exchange: rpc.Exchange{Progress: rpc.ExchangeCompleted},
		Answer:   rpc.ProtocolAnswer(fakeRPCError{-32000, "server error"}),
	}
	for _, tc := range []struct {
		name     string
		response rpc.Response
		method   rpc.Interpretation
		failed   bool
	}{
		{name: "released result rejected without sentinel", response: result, method: rejected, failed: true},
		{name: "protocol rejected without sentinel", response: protocol, method: rejected, failed: true},
		{name: "released result validated", response: result, method: validated},
		{name: "protocol answer remains observable", response: protocol, method: validated},
		{name: "protocol excluded from method domain", response: protocol, method: rpc.Interpretation{State: rpc.InterpretationExcluded, Cause: errors.New("method excludes protocol answers")}},
		{name: "internal failure stays neutral", response: result, method: rpc.Interpretation{State: rpc.InterpretationInternalFailure, Cause: errors.New("processor contract failure")}},
		{name: "local budget exclusion stays neutral", response: result, method: rpc.Interpretation{State: rpc.InterpretationExcluded, Cause: rpc.ErrMemoryBudget}},
		{name: "decision completion stays neutral", response: result, method: rpc.Interpretation{Cause: rpc.ErrDecisionComplete}},
		{name: "transport timeout fails", response: rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeStarted, Cause: context.DeadlineExceeded}}, failed: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			emission := pool.Emission{Src: source, Attempted: true, Response: tc.response}
			before := emission.Response.Answer.Interpretation
			rec := &captureRecorder{}
			slots := slotsFromEmissions([]pool.Emission{emission})
			slots[0].compactResponse()
			state := invocationState{slots: slots}
			state.recordVerdicts([]adjudication.SourceVerdict{{Source: source.Ref(), Method: tc.method}})
			recordSlots(rec, time.Now(), "m", rpc.Decision{}, nil, state.slots)
			if len(rec.events) != 1 || len(rec.events[0].Attempts) != 1 {
				t.Fatalf("missing attempt event: %+v", rec.events)
			}
			if got := rec.events[0].Attempts[0].Failed; got != tc.failed {
				t.Fatalf("Failed = %v, want %v", got, tc.failed)
			}
			if emission.Response.Answer.Interpretation != before {
				t.Fatal("event classification mutated retained response facts")
			}
		})
	}
}
