package read

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/internal/sources/transport"
	"github.com/codermaybe/ethguard/rpc"
)

func TestResourceUnknownExitKeepsClassificationAndFrozenFacts(t *testing.T) {
	local := &transport.BodyLimitError{Limit: 64, Source: transport.LocalMethodCap}
	for _, tc := range []struct {
		name   string
		cause  error
		cancel bool
		reason rpc.DecisionReason
	}{
		{"local", local, false, rpc.ReasonResourceLimit},
		{"internal", errors.Join(local, rpc.ErrInvalidOutcome), false, rpc.ReasonInternalFailure},
		{"caller", context.Canceled, true, rpc.ReasonUnassessed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, state := slotFixture(t)
			state.reference = &rpc.ReferenceEvidence{Tag: "latest"}
			state.preparedJSON = json.RawMessage(`[]`)
			for i := range state.slots {
				state.slots[i].Response = rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeResponded, HTTPStatus: 200, Cause: tc.cause}}
			}
			state.collectErr = tc.cause
			if tc.cancel {
				ctx, cancel := context.WithCancel(state.ctx)
				cancel()
				state.ctx = ctx
			}
			exit := a.resolvePhase(state, time.Now())
			if exit == nil || exit.err != tc.cause || exit.decision.Adjudication.Reason != tc.reason || exit.decision.Value != nil || exit.decision.Adjudication.Basis != 3 || exit.decision.Adjudication.Required != 2 || (exit.decision.Prepared == nil || string(exit.decision.Prepared.Params) != `[]`) || exit.decision.Reference == nil || exit.decision.Reference.Tag != "latest" || len(exit.decision.Sources) != 3 { //nolint:errorlint // Unknown exit must return the original cause instance alongside its frozen source facts.
				t.Fatalf("unknown exit lost facts: %+v", exit)
			}
		})
	}
}

func TestResourceTerminalLocalDoesNotBlockRepresentative(t *testing.T) {
	a, state := slotFixture(t)
	local := &transport.BodyLimitError{Limit: 64, Source: transport.LocalMethodCap}
	state.slots[0].Response = rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeResponded, HTTPStatus: 200, Cause: local}}
	a.admitPhase(state)
	if !state.canStop() {
		t.Fatal("terminal local has no material and cannot replace real representative")
	}
	d, err := state.resolveValue()
	if err != nil || d.Status != rpc.Corroborated || d.Representative != state.slots[1].Src.Ref() || d.Adjudication.Reason != rpc.ReasonAccepted || len(d.Support) != 2 || adjudication.SourceResourceCause(d.Sources[0]) == nil {
		t.Fatalf("stable material lost: %+v %v", d, err)
	}
	state.slots[0].complete = false
	if state.canStop() {
		t.Fatal("pending predecessor may still become representative")
	}
}
