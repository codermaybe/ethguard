package read

import (
	"errors"
	"testing"

	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/internal/rpccall/sourcecapture"
	"github.com/codermaybe/ethguard/internal/sources/transport"
	"github.com/codermaybe/ethguard/rpc"
)

func TestControlledEvidenceRequiresExactCaptureBeforeInvocation(t *testing.T) {
	for _, kind := range []string{"undeclared", "different", "missing"} {
		t.Run(kind, func(t *testing.T) {
			p, _, dialer := receiveLimitsPool(t, 2)
			plan := receiveQuantityPlan(t)
			installed := sourcecapture.NewControlled(sourcecapture.Config{BudgetBytes: 4096}, true)
			declared := installed
			ctx := sourcecapture.WithCapture(t.Context(), installed)
			opts := []Option{WithPlans(map[string]adjudication.ReadPlan{plan.Method: plan})}
			switch kind {
			case "undeclared":
				declared = nil
			case "different":
				declared = sourcecapture.NewControlled(sourcecapture.Config{BudgetBytes: 4096}, true)
			case "missing":
				ctx = t.Context()
			}
			limits := declaredReadLimits()
			limits.ResponseLimit, limits.EvidenceCapture = 1024, declared
			calls := 0
			d, err := New(p, adjudication.Corroboration{Floor: 2}, opts...).AggregateStrict(ctx, rpc.Request{Method: plan.Method, Params: []any{receiveLimitsMarshaler{&calls}}}, limits)
			if !errors.Is(err, transport.ErrBoundedReadUnsupported) || d.Status != rpc.Unknown || d.Adjudication.Basis != 2 || d.Adjudication.Required != 2 || d.Prepared != nil || calls != 0 || dialer.dials.Load() != 0 {
				t.Fatalf("capture rejection crossed invocation: %+v err=%v calls=%d dials=%d", d, err, calls, dialer.dials.Load())
			}
			for _, sourceCapture := range []*sourcecapture.Capture{installed, declared} {
				if material := sourceCapture.Snapshot(); material.Bytes != 0 || material.Dropped != 0 || len(material.Raw) != 0 || len(material.Fields) != 0 {
					t.Fatalf("rejected capture was written: %+v", material)
				}
			}
		})
	}
}

func TestControlledEvidenceRetainedAndDroppedKeepSameDecision(t *testing.T) {
	for _, retain := range []bool{false, true} {
		t.Run(map[bool]string{false: "zero", true: "retained"}[retain], func(t *testing.T) {
			p, _, _ := receiveLimitsPool(t, 2)
			plan := receiveQuantityPlan(t)
			gate := newReadProcessingGate()
			sourceCapture := sourcecapture.NewControlled(sourcecapture.Config{BudgetBytes: 4096}, retain)
			ctx := sourcecapture.WithCapture(t.Context(), sourceCapture)
			limits := declaredReadLimits()
			limits.ResponseLimit, limits.EvidenceCapture = 1024, sourceCapture
			d, err := New(p, adjudication.Corroboration{Floor: 2}, WithDecodeGate(gate), WithPlans(map[string]adjudication.ReadPlan{plan.Method: plan})).AggregateStrict(ctx, rpc.Request{Method: plan.Method}, limits)
			if err != nil || d.Status != rpc.Corroborated || string(d.Value) != `"0x1"` || d.Adjudication.Basis != 2 || len(d.Support) != 2 || len(gate.permits) != 0 {
				t.Fatalf("optional evidence changed business: %+v err=%v", d, err)
			}
			material := sourceCapture.Snapshot()
			if retain && (len(material.Raw) != 2 || material.Bytes == 0) || !retain && (material.Bytes != 0 || len(material.Raw) != 0 || material.Dropped != 2 || !material.Truncated) {
				t.Fatalf("incorrect optional retention: %+v", material)
			}
		})
	}
}

