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
			if tc.cancel {
				state.collectErr = tc.cause
			}
			if tc.cancel {
				ctx, cancel := context.WithCancel(state.ctx)
				cancel()
				state.ctx = ctx
			}
			exit := a.resolvePhase(state, time.Now())
			var decision rpc.Decision
			var err error
			if exit != nil {
				decision, err = exit.decision, exit.err
			} else {
				decision, err = state.resolveValue()
				decision, err = a.projectPhase(state, time.Now(), decision, err)
			}
			if !errors.Is(err, tc.cause) || decision.Adjudication.Reason != tc.reason || decision.Value != nil || decision.Adjudication.Basis != 3 || decision.Adjudication.Required != 2 || decision.Prepared == nil || string(decision.Prepared.Params) != `[]` || decision.Reference == nil || decision.Reference.Tag != "latest" || len(decision.Sources) != 3 {
				t.Fatalf("recorded failure lost facts: %+v / %v", decision, err)
			}
		})
	}
}

func TestResourceTerminalLocalDoesNotBlockRepresentative(t *testing.T) {
	a, state := slotFixture(t)
	local := &transport.BodyLimitError{Limit: 64, Source: transport.LocalMethodCap}
	state.slots[0].Response = rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeResponded, HTTPStatus: 200, Cause: local}}
	a.admitBatch(state)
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
