package client

import (
	"fmt"
	"testing"
	"time"

	sub "github.com/codermaybe/ethguard/internal/subscription"
	"github.com/codermaybe/ethguard/rpc"
)

func TestStatusClassifiesSubscriptionMemoryFailures(t *testing.T) {
	for _, tc := range []struct {
		name  string
		cause error
	}{
		{"local budget", sub.ErrMemoryBudget},
		{"global budget", rpc.ErrMemoryBudget},
		{"global admission", &sub.AdmissionFailure{Reason: sub.AdmissionResource, Cause: fmt.Errorf("entry limit: %w", rpc.ErrMemoryBudget)}},
		{"global terminal", &sub.TerminalError{Cause: &sub.AdmissionFailure{Reason: sub.AdmissionResource, Cause: rpc.ErrMemoryBudget}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tracker := sub.NewStatusTracker(t.Context(), nil, statusError)
			t.Cleanup(tracker.Close)
			_, delivery := tracker.Start(t.Context(), "newHeads", false)
			delivery.StopCore(tc.cause)
			statuses := tracker.Snapshot(time.Now())
			if len(statuses) != 1 {
				t.Fatalf("subscription statuses = %d, want one", len(statuses))
			}
			if got := statuses[0].CoreErr; got.Code != "memory_budget" || got.Message != tc.cause.Error() {
				t.Fatalf("terminal summary = %+v, want memory_budget with original cause %v", got, tc.cause)
			}
		})
	}
}
