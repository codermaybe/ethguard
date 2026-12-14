package read

import (
	"testing"

	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/internal/rpccall/sourcecapture"
	"github.com/codermaybe/ethguard/rpc"
)

func TestControlledEvidenceRetainedAndDroppedKeepSameDecision(t *testing.T) {
	for _, tc := range []struct {
		name   string
		budget int
		retain bool
	}{
		{name: "dropped", budget: 1, retain: false},
		{name: "retained", budget: 4096, retain: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p, _, _ := receiveLimitsPool(t, 2)
			plan := receiveQuantityPlan(t)
			gate := newReadProcessingGate()
			sourceCapture := sourcecapture.New(sourcecapture.Config{BudgetBytes: tc.budget})
			ctx := sourcecapture.WithCapture(t.Context(), sourceCapture)
			limits := declaredReadLimits()
			limits.ResponseLimit = 1024
			d, err := New(p, adjudication.Corroboration{Floor: 2}, WithDecodeGate(gate), WithPlans(map[string]adjudication.ReadPlan{plan.Method: plan})).AggregateStrict(ctx, rpc.Request{Method: plan.Method}, limits)
			if err != nil || d.Status != rpc.Corroborated || string(d.Value) != `"0x1"` || d.Adjudication.Basis != 2 || len(d.Support) != 2 || len(gate.permits) != 0 {
				t.Fatalf("optional evidence changed business: %+v err=%v", d, err)
			}
			material := sourceCapture.Snapshot()
			if tc.retain && (len(material.Raw) != 2 || material.Bytes == 0) || !tc.retain && (material.Bytes != 0 || len(material.Raw) != 0 || material.Dropped != 2 || !material.Truncated) {
				t.Fatalf("incorrect optional retention: %+v", material)
			}
		})
	}
}
