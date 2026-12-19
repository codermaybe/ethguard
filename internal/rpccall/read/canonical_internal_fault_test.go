package read

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/codermaybe/ethguard/internal/jsonsafe"
	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/rpc"
)

func TestCanonicalCallerCauseIsNotAnInternalFailure(t *testing.T) {
	ctx, cancel := context.WithCancelCause(t.Context())
	defer cancel(nil)
	cause := fmt.Errorf("caller stopped another operation: %w", rpc.ErrInvalidResponseState)
	process := func(ctx context.Context, _ rpc.Request, _ jsonsafe.Value, _ rpc.AdmissionCaller) (adjudication.CanonicalResult, error) {
		cancel(cause)
		return adjudication.CanonicalResult{}, errors.Join(ctx.Err(), context.Cause(ctx))
	}
	agg, _, plan := canonicalAggregator(t, processingPlan(&processingHooks{}, process), `"value"`)
	decision, err := agg.ExecutePlan(ctx, rpc.Request{Method: "m"}, plan, false, receiveLimitsForTests())
	if !errors.Is(err, context.Canceled) || !errors.Is(err, cause) || decision.Adjudication.Reason != rpc.ReasonUnassessed || len(decision.CollectionFaults) != 1 || len(decision.SourceFaults) != 0 || len(decision.Faults) != 1 {
		t.Fatalf("caller cause became a processor fault: %+v / %v", decision, err)
	}
}

func TestCanonicalDependencyFailureDoesNotBlameProvider(t *testing.T) {
	for _, cause := range []error{rpc.ErrInvalidResponseState, rpc.ErrInvalidOutcome} {
		t.Run(cause.Error(), func(t *testing.T) {
			process := func(_ context.Context, _ rpc.Request, raw jsonsafe.Value, _ rpc.AdmissionCaller) (adjudication.CanonicalResult, error) {
				if string(raw.Raw()) == `"dependency"` {
					return adjudication.CanonicalResult{}, fmt.Errorf("uncle 0: %w", cause)
				}
				return adjudication.NewCanonicalResult(raw.Raw(), nil)
			}
			agg, _, plan := canonicalAggregator(t, processingPlan(&processingHooks{}, process), `"dependency"`, `"same"`, `"same"`)
			rec := &captureRecorder{}
			agg.rec = rec
			decision, err := agg.ExecutePlan(t.Context(), rpc.Request{Method: "m"}, plan, false, receiveLimitsForTests())
			if !errors.Is(err, cause) || decision.Status != rpc.Unknown || decision.Adjudication.Reason != rpc.ReasonInternalFailure || len(decision.SourceFaults) != 0 {
				t.Fatalf("dependency failure hidden or attributed to source: %+v / %v", decision, err)
			}
			if len(rec.events) != 1 || len(rec.events[0].Attempts) != 3 || rec.events[0].Attempts[0].Failed || rec.events[0].Faults != 1 {
				t.Fatalf("internal failure must fail the round, not the provider: %+v", rec.events)
			}
			if h := agg.pool.VotingMembers()[0].Health(); h.Successes != 0 || h.Failures != 0 || h.RequestInFlight != 0 {
				t.Fatalf("dependency failure changed provider health: %+v", h)
			}
		})
	}
}

// A canonical internal contract fault terminates the round without blaming a
// provider: the returned error stays identifiable through errors.Is, the
// decision keeps the internal fault in its own fault list, exactly one
// observability event is recorded, and the event's fault count equals the
// final decision's — the fault is part of the decision before the event is
// folded, never appended afterwards.

func TestCanonicalInternalFaultStaysInDecisionAndEvent(t *testing.T) {
	hooks := &processingHooks{}
	brokenProcessor := func(context.Context, rpc.Request, jsonsafe.Value, rpc.AdmissionCaller) (adjudication.CanonicalResult, error) {
		return adjudication.CanonicalResult{}, rpc.ErrInvalidCanonicalResult
	}
	plan := processingPlan(hooks, brokenProcessor)
	aggregator, _, _ := canonicalAggregator(t, plan, `"same"`, `"same"`)
	rec := &captureRecorder{}
	aggregator.rec = rec

	decision, err := aggregator.ExecutePlan(context.Background(), rpc.Request{Method: "m"}, plan, false, receiveLimitsForTests())
	if !errors.Is(err, rpc.ErrInvalidCanonicalResult) {
		t.Fatalf("internal fault must stay identifiable through errors.Is, got %v", err)
	}
	if decision.Status != rpc.Unknown {
		t.Fatalf("status = %v, want the internal-exit Unknown", decision.Status)
	}
	canonicalFault := false
	for _, fault := range decision.Faults {
		if errors.Is(fault, rpc.ErrInvalidCanonicalResult) {
			canonicalFault = true
		}
	}
	if !canonicalFault {
		t.Fatalf("decision.Faults must carry the canonical internal fault, got %v", decision.Faults)
	}
	if len(decision.SourceFaults) != 0 {
		t.Fatalf("an internal contract fault must never blame a provider, got %v", decision.SourceFaults)
	}
	if len(rec.events) != 1 {
		t.Fatalf("one round records exactly one decision event, got %d", len(rec.events))
	}
	if rec.events[0].Faults != len(decision.Faults) {
		t.Fatalf("event fault count %d differs from the decision's %d", rec.events[0].Faults, len(decision.Faults))
	}
	// The raw hooks never classify anyone on the internal-fault exit: no
	// normalize or encode re-runs, and no event classification re-parses.
	normalize, encode, _ := hooks.snapshot()
	if normalize != 0 || encode != 0 {
		t.Fatalf("raw hooks ran on the internal-fault exit: normalize=%d encode=%d", normalize, encode)
	}
}
