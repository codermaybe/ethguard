package read

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/internal/rpccall/sourcecapture"
	"github.com/codermaybe/ethguard/internal/sources/transport"
	"github.com/codermaybe/ethguard/rpc"
)

func TestControlledEvidenceRequiresExactCollectorBeforeInvocation(t *testing.T) {
	for _, kind := range []string{"undeclared", "different", "missing", "full core"} {
		t.Run(kind, func(t *testing.T) {
			p, _, dialer := receiveLimitsPool(t, 2)
			plan := receiveQuantityPlan(t)
			installed := sourcecapture.NewControlledCollector(sourcecapture.Config{BudgetBytes: 4096}, true)
			declared := installed
			ctx := sourcecapture.WithCollector(t.Context(), installed)
			opts := []Option{WithPlans(map[string]adjudication.ReadPlan{plan.Method: plan})}
			switch kind {
			case "undeclared":
				declared = nil
			case "different":
				declared = sourcecapture.NewControlledCollector(sourcecapture.Config{BudgetBytes: 4096}, true)
			case "missing":
				ctx = t.Context()
			case "full core":
				opts = append(opts, WithFullCoreDiagnostics())
			}
			limits := ReceiveLimits{ResponseLimit: 1024, IdentityResponseLimit: 256, EvidenceCollector: declared}
			calls := 0
			d, err := New(p, adjudication.Corroboration{Floor: 2}, opts...).AggregateStrict(ctx, rpc.Request{Method: plan.Method, Params: []any{receiveLimitsMarshaler{&calls}}}, limits)
			if !errors.Is(err, transport.ErrBoundedReadUnsupported) || d.Status != rpc.Unknown || d.Adjudication.Basis != 2 || d.Adjudication.Required != 2 || d.Prepared != nil || calls != 0 || dialer.dials.Load() != 0 {
				t.Fatalf("collector rejection crossed invocation: %+v err=%v calls=%d dials=%d", d, err, calls, dialer.dials.Load())
			}
			for _, collector := range []*sourcecapture.Capture{installed, declared} {
				if material := collector.Snapshot(); material.Bytes != 0 || material.Dropped != 0 || len(material.Raw) != 0 || len(material.Fields) != 0 {
					t.Fatalf("rejected collector was written: %+v", material)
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
			collector := sourcecapture.NewControlledCollector(sourcecapture.Config{BudgetBytes: 4096}, retain)
			ctx := sourcecapture.WithCollector(t.Context(), collector)
			limits := ReceiveLimits{ResponseLimit: 1024, IdentityResponseLimit: 256, EvidenceCollector: collector}
			d, err := New(p, adjudication.Corroboration{Floor: 2}, WithProcessingGate(gate), WithPlans(map[string]adjudication.ReadPlan{plan.Method: plan})).AggregateStrict(ctx, rpc.Request{Method: plan.Method}, limits)
			if err != nil || d.Status != rpc.Corroborated || string(d.Value) != `"0x1"` || d.Adjudication.Basis != 2 || len(d.Support) != 2 || len(gate.permits) != 0 {
				t.Fatalf("optional evidence changed business: %+v err=%v", d, err)
			}
			material := collector.Snapshot()
			if retain && (len(material.Raw) != 2 || material.Bytes == 0) || !retain && (material.Bytes != 0 || len(material.Raw) != 0 || material.Dropped != 2 || !material.Truncated) {
				t.Fatalf("incorrect optional retention: %+v", material)
			}
		})
	}
}

type evidenceCallbackError struct {
	t     *testing.T
	gate  *readProcessingGate
	calls int
}

func (e *evidenceCallbackError) check() {
	e.calls++
	select {
	case e.gate.permits <- struct{}{}:
		<-e.gate.permits
	default:
		e.t.Error("arbitrary error callback held D")
	}
}
func (e *evidenceCallbackError) Error() string { e.check(); return "fixture failure" }
func (e *evidenceCallbackError) Is(error) bool { e.check(); return false }

func TestControlledEvidenceFailureCallbacksRunOutsideD(t *testing.T) {
	gate := newReadProcessingGate()
	a, state := slotFixture(t, WithProcessingGate(gate))
	state.processingGate = gate
	state.collector = sourcecapture.NewControlledCollector(sourcecapture.Config{BudgetBytes: 4096}, true)
	cause := &evidenceCallbackError{t: t, gate: gate}
	state.slots[0].Response = rpc.Response{Exchange: rpc.Exchange{Cause: cause}}
	a.admitSlot(state, 0)
	scope, err := adjudication.BeginProcessing(t.Context(), gate)
	if err != nil {
		t.Fatal(err)
	}
	state.recordAdmissionFault(1, cause, scope)
	a.prepareFailureExit(state, time.Now(), rpc.Request{Method: "m"}, cause)
	if cause.calls == 0 || len(gate.permits) != 0 || len(state.collector.Snapshot().Raw) != 3 {
		t.Fatalf("failure material not recorded outside callbacks: calls=%d permits=%d raw=%d", cause.calls, len(gate.permits), len(state.collector.Snapshot().Raw))
	}
}

func TestControlledEvidenceCanceledProcessingOnlyDropsMaterial(t *testing.T) {
	gate := newReadProcessingGate()
	ctx, cancel := context.WithCancel(t.Context())
	state := &invocationState{ctx: ctx, processingGate: gate, collector: sourcecapture.NewControlledCollector(sourcecapture.Config{BudgetBytes: 4096}, true)}
	scope, err := adjudication.BeginProcessing(ctx, gate)
	if err != nil {
		t.Fatal(err)
	}
	defer scope.Close()
	want := errors.New("original dependency failure")
	err = scope.Outside(func() error { cancel(); return want })
	state.recordEvidenceInScope(scope, "dependency", "m", rpc.SourceRef{}, []byte(`1`), "original dependency failure")
	state.recordEvidence(ctx, "collect", "m", rpc.SourceRef{}, nil, "collection failure")
	material := state.collector.Snapshot()
	if !errors.Is(err, want) || !errors.Is(err, context.Canceled) || material.Dropped != 2 || material.Bytes != 0 || len(material.Raw) != 0 || len(gate.permits) != 0 {
		t.Fatalf("optional drop changed processing result: err=%v material=%+v held=%d", err, material, len(gate.permits))
	}
}

func TestControlledEvidenceResumedNetworkFailureKeepsMaterial(t *testing.T) {
	gate := newReadProcessingGate()
	state := &invocationState{ctx: t.Context(), processingGate: gate, collector: sourcecapture.NewControlledCollector(sourcecapture.Config{BudgetBytes: 4096}, true)}
	scope, err := adjudication.BeginProcessing(t.Context(), gate)
	if err != nil {
		t.Fatal(err)
	}
	want := errors.New("network error")
	err = scope.Outside(func() error {
		if len(gate.permits) != 0 {
			t.Fatal("network retained D")
		}
		return want
	})
	state.recordEvidenceInScope(scope, "dependency", "m", rpc.SourceRef{}, nil, "network error")
	scope.Close()
	material := state.collector.Snapshot()
	if !errors.Is(err, want) || len(material.Raw) != 1 || material.Raw[0].Error != "network error" || material.Dropped != 0 || len(gate.permits) != 0 {
		t.Fatalf("network error hid resumed processing: err=%v evidence=%+v", err, material)
	}
}
