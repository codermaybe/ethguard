package read

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/codermaybe/ethguard/internal/rpccall/methods"
	"github.com/codermaybe/ethguard/rpc"
)

// The pilot adapters retain their admission checks when Forwarded reuses
// canonical processing. The processor binds the payload to the frozen request
// exactly as the raw Admit hook did, then reuses the already-checked bytes.

// TestTransactionForwardedAdmissionBindingKept pins the binding: a
// Forwarded-mode by-hash round admits through the request's own hash, and a
// mismatched request is rejected by the same binding. The in-block pilot
// keeps its block-hash-and-index binding the same way.
func TestTransactionForwardedAdmissionBindingKept(t *testing.T) {
	raw, hash, blockHash, index := minedTransactionVector(t)
	other := strings.Repeat("22", 32)
	for _, method := range []string{methods.MethodGetTransactionByHash, methods.MethodGetTransactionByBlockHashAndIndex} {
		t.Run(method, func(t *testing.T) {
			counts := &workCounters{}
			plan := instrumentedPlan(t, method, counts)
			request := rpc.Request{Method: method, Params: []any{hash}}
			if method == methods.MethodGetTransactionByBlockHashAndIndex {
				request = rpc.Request{Method: method, Params: []any{blockHash, index}}
			}
			agg, plan := forwardedFleet(t, method, plan, raw)
			decision, err := agg.ExecutePlan(context.Background(), request, plan, false, receiveLimitsForTests())
			if err != nil || decision.Status != rpc.Forwarded {
				t.Fatalf("forwarded round = %+v, %v", decision, err)
			}
			if counts.admit.Load() != 0 || counts.process.Load() != 1 || counts.encode.Load() != 0 {
				t.Fatalf("forwarded round admission entries = %d, processor entries = %d, encoder entries = %d; want one processor", counts.admit.Load(), counts.process.Load(), counts.encode.Load())
			}
			// A mismatched identity goes through the same admission checks
			// and is rejected by the binding, not silently committed.
			mismatched := request
			if method == methods.MethodGetTransactionByHash {
				mismatched.Params = []any{"0x" + other}
			} else {
				mismatched.Params = []any{"0x" + other, index}
			}
			counts.reset()
			decision, err = agg.ExecutePlan(context.Background(), mismatched, plan, false, receiveLimitsForTests())
			if !errors.Is(err, rpc.ErrNoValidResponse) {
				t.Fatalf("mismatched forwarded request = %v, want no valid response", err)
			}
			if len(decision.Sources) != 1 || decision.Sources[0].Answer.Interpretation.State != rpc.InterpretationRejected || !errors.Is(decision.Sources[0].Answer.Interpretation.Cause, rpc.ErrMalformedResponse) || len(decision.SourceFaults) != 1 || !errors.Is(decision.SourceFaults[0].Err, rpc.ErrMalformedResponse) || len(decision.CollectionFaults) != 0 {
				t.Fatalf("binding rejection lost its source attribution: %+v", decision)
			}
			if counts.process.Load() != 1 || counts.admit.Load() != 0 || counts.encode.Load() != 0 {
				t.Fatalf("mismatched round work: process=%d admit=%d encode=%d", counts.process.Load(), counts.admit.Load(), counts.encode.Load())
			}
		})
	}
}

func (c *workCounters) reset() {
	c.admit.Store(0)
	c.encode.Store(0)
	c.normalize.Store(0)
	c.process.Store(0)
}
