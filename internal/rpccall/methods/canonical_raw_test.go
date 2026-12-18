package methods

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/codermaybe/ethguard/internal/jsonsafe"
	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/rpc"
)

// processCanonicalRawForTest prepares caller input and the checked response view
// for independent processor tests. Keep the response safety gate first, including
// when both the request and the response are invalid.
func processCanonicalRawForTest(ctx context.Context, process adjudication.CanonicalProcessor, req rpc.Request, raw json.RawMessage, call rpc.AdmissionCaller) (adjudication.CanonicalResult, error) {
	view, err := jsonsafe.Parse(raw)
	if err != nil {
		return adjudication.CanonicalResult{}, fmt.Errorf("%w: %w", rpc.ErrMalformedResponse, err)
	}
	frozen, err := freezeRequestForTest(req)
	if err != nil {
		return adjudication.CanonicalResult{}, err
	}
	return process(ctx, frozen.Request(), view, call)
}

// processPlanRawForTest drives a ReadPlan's Engine through the same
// jsonsafe boundary as production and returns its canonical result or refusal.
func processPlanRawForTest(ctx context.Context, plan adjudication.ReadPlan, req rpc.Request, raw json.RawMessage, call rpc.AdmissionCaller) (adjudication.CanonicalResult, error) {
	view, err := jsonsafe.Parse(raw)
	if err != nil {
		return adjudication.CanonicalResult{}, fmt.Errorf("%w: %w", rpc.ErrMalformedResponse, err)
	}
	frozen, err := freezeRequestForTest(req)
	if err != nil {
		return adjudication.CanonicalResult{}, err
	}
	obs := rpc.Observation{
		Attempted: true,
		Source:    rpc.SourceRef{ID: "test", Name: "test"},
		Response: rpc.Response{
			Exchange: rpc.Exchange{Progress: rpc.ExchangeCompleted},
			Answer:   rpc.Answer{Kind: rpc.AnswerResult, Result: raw},
		},
	}
	slot := plan.Engine.Process(ctx, frozen.Request(), obs, view, call)
	if slot.Value == nil {
		return adjudication.CanonicalResult{}, slot.Source.Answer.Interpretation.Cause
	}
	outcome, err := adjudication.Resolve(plan.Engine, &adjudication.Corroboration{Floor: 1}, false, []adjudication.SlotObservation{slot})
	if err != nil {
		return adjudication.CanonicalResult{}, err
	}
	return adjudication.NewCanonicalResult(outcome.Decision.Value, outcome.Decision.Provenance)
}
