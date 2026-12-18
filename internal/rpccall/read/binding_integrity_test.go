package read

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/codermaybe/ethguard/internal/jsonsafe"
	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/internal/sources/pool"
	"github.com/codermaybe/ethguard/rpc"
)

type integrityProtocolCause struct{ code int }

func (e integrityProtocolCause) Error() string  { return "dependency protocol cause" }
func (e integrityProtocolCause) ErrorCode() int { return e.code }

func TestDependencyStructuralFailureDuringBindRetainsOwnership(t *testing.T) {
	protocol := integrityProtocolCause{code: -32000}
	var dependencyCalls atomic.Int32
	dialer := slotScriptDialer{"https://dependency.example": func(context.Context, string) rpc.Response {
		dependencyCalls.Add(1)
		return rpc.Response{
			Exchange: rpc.Exchange{Progress: rpc.ExchangeCompleted, HTTPStatus: 200},
			Answer:   rpc.Answer{Kind: rpc.AnswerProtocolError, Result: json.RawMessage(`"invalid mixed answer"`), RPCError: &rpc.RPCError{Code: -32000}, Cause: protocol},
		}
	}}
	p := fixedPoolWith(t, 1, []pool.PoolOption{pool.WithDialer(dialer)}, pool.Member{Name: "dependency", URL: "https://dependency.example"})
	members := p.VotingMembers()
	snap := adjudication.Corroboration{Floor: 1}
	engine := adjudication.NewCanonicalEngine(func(context.Context, rpc.Request, jsonsafe.Value, rpc.AdmissionCaller) (adjudication.CanonicalResult, error) {
		return adjudication.NewCanonicalResult(json.RawMessage(`{"core":1}`), nil)
	}, "binding-integrity")
	a := New(p, snap)
	state := &invocationState{ctx: t.Context(), plan: &adjudication.ReadPlan{Method: "eth_syncing", Engine: engine}, preparedMethod: "eth_syncing", reference: &rpc.ReferenceEvidence{}, basis: testInvocation(snap, members)}
	state.slots = []memberSlot{{Emission: pool.Emission{Src: members[0], Attempted: true, Response: slotResult(`{"startingBlock":"0x0","currentBlock":"0x1","highestBlock":"0x2"}`)}}}
	state.plan.Bind = func(ctx context.Context, _ rpc.Request, _ *rpc.ReferenceEvidence, _ jsonsafe.Value, call rpc.AdmissionCaller) error {
		_, err := call(ctx, "eth_getBlockByHash", nil)
		return err
	}
	a.admitSlot(state, 0)
	state.finalizeHealth()
	if dependencyCalls.Load() != 1 || !errors.Is(state.internalFault, rpc.ErrInvalidOutcome) || !errors.Is(state.internalFault, rpc.ErrInvalidResponseState) || !errors.Is(state.internalFault, protocol) {
		t.Fatalf("dependency/Bind lost internal cause or call fact: calls=%d fault=%v", dependencyCalls.Load(), state.internalFault)
	}
	if health := members[0].Health(); health.Successes != 0 || health.Failures != 0 {
		t.Fatalf("dependency structural failure blamed source: %+v", health)
	}
	exit := a.resolvePhase(state, time.Now())
	if exit == nil || !errors.Is(exit.err, protocol) || exit.decision.Status != rpc.Unknown || exit.decision.Adjudication.Reason != rpc.ReasonInternalFailure {
		t.Fatalf("dependency/Bind corruption did not terminate round: %+v", exit)
	}
}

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
