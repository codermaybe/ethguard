package read

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/codermaybe/ethguard/internal/jsonsafe"
	"github.com/codermaybe/ethguard/rpc"
)

func TestBindingInternalFailureCannotHideBehindMajority(t *testing.T) {
	for _, order := range [][3]int{{0, 1, 2}, {1, 2, 0}} {
		t.Run(fmt.Sprint(order), func(t *testing.T) {
			a, state := slotFixture(t)
			state.reference = &rpc.ReferenceEvidence{}
			cause := fmt.Errorf("%w: %w", rpc.ErrInvalidOutcome, rpc.ErrInvalidResponseState)
			state.plan.Bind = func(_ context.Context, _ rpc.Request, _ *rpc.ReferenceEvidence, view jsonsafe.Value, _ rpc.AdmissionCaller) error {
				if string(view.Raw()) == string(state.slots[0].Response.Answer.Result) {
					return cause
				}
				return nil
			}
			// Use distinct source content so only A's same-source binding fails.
			state.slots[0].Response = slotResult(`{"startingBlock":"0x0","currentBlock":"0x1","highestBlock":"0x2","vendor":0}`)
			for _, i := range order {
				a.admitSlot(state, i)
			}
			exit := a.resolvePhase(state, time.Now())
			if exit == nil || !errors.Is(exit.err, rpc.ErrInvalidResponseState) || exit.decision.Status != rpc.Unknown || exit.decision.Adjudication.Reason != rpc.ReasonInternalFailure || exit.decision.Value != nil {
				t.Fatalf("binding corruption hidden: %+v", exit)
			}
			for _, fault := range exit.decision.SourceFaults {
				if fault.Source == state.slots[0].Src.Ref() {
					t.Fatalf("internal bind blamed source: %+v", fault)
				}
			}
		})
	}
}
