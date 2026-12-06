package runtime

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/codermaybe/ethguard/internal/rpccall/methods"
	"github.com/codermaybe/ethguard/internal/rpccall/sourcecapture"
	"github.com/codermaybe/ethguard/internal/sources/pool"
	"github.com/codermaybe/ethguard/rpc"
)

func evidenceMemoryRuntime(t *testing.T, funded bool) (*Runtime, sourcecapture.Config, uint64) {
	t.Helper()
	cfg := sourcecapture.Config{BudgetBytes: 4096}
	amount, err := sourcecapture.ControlledWorksetBytes(cfg)
	if err != nil {
		t.Fatal(err)
	}
	policy := workloadMemoryPolicy()
	policy.BaselineBytes = residentTestBaseline
	policy.CapacityBytes += policy.BaselineBytes
	if funded {
		policy.EvidenceBytes = amount
		policy.CapacityBytes += amount
	}
	return callMemoryRuntime(t, 1, &policy), cfg, amount
}

func TestMemoryEvidencePreparationRequiresItsLiveUnconsumedRoot(t *testing.T) {
	r, cfg, amount := evidenceMemoryRuntime(t, true)
	entry, _, err := r.BeginCallEntry(t.Context(), CallEntryNativeRead, methods.MethodChainID)
	if err != nil {
		t.Fatal(err)
	}
	defer entry.Release()
	for _, invalid := range []*CallReservation{nil, {}, entry} {
		if sourceCapture, err := invalid.PrepareEvidence(t.Context(), cfg); sourceCapture != nil || !errors.Is(err, rpc.ErrInvalidRequest) {
			t.Fatalf("unadmitted root created capture: %p / %v", sourceCapture, err)
		}
	}
	if _, err := entry.AwaitAdmission(t.Context()); err != nil {
		t.Fatal(err)
	}
	for _, invalid := range []sourcecapture.Config{{}, {BudgetBytes: -1}} {
		if sourceCapture, err := entry.PrepareEvidence(t.Context(), invalid); sourceCapture != nil || !errors.Is(err, rpc.ErrInvalidRequest) {
			t.Fatalf("invalid evidence configuration: %p / %v", sourceCapture, err)
		}
	}
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	if sourceCapture, err := entry.PrepareEvidence(canceled, cfg); sourceCapture != nil || !errors.Is(err, context.Canceled) || entry.lease.evidenceAttempted {
		t.Fatalf("canceled preparation attempted E: %p / %v", sourceCapture, err)
	}
	sourceCapture, err := entry.PrepareEvidence(t.Context(), cfg)
	if err != nil || sourceCapture == nil || sourceCapture != entry.sourceCapture {
		t.Fatalf("admitted capture preparation: %p / %v", sourceCapture, err)
	}
	before := r.CallMemoryUsage()
	if before.EvidenceReservedBytes != amount || before.Entries != 1 || before.ReservedBytes != completeMemoryAmount(t, r.callPolicy.Small, 1) {
		t.Fatalf("optional amount changed mandatory ownership: %+v", before)
	}
	if next, err := entry.PrepareEvidence(t.Context(), cfg); next != nil || !errors.Is(err, rpc.ErrInvalidRequest) || r.CallMemoryUsage() != before {
		t.Fatalf("root prepared twice: %p / %v", next, err)
	}
	if _, err := entry.CheckInput(methods.MethodChainID, nil); err != nil {
		t.Fatal(err)
	}
	req := rpc.Request{Method: methods.MethodChainID}
	foreign := sourcecapture.New(cfg)
	for _, ctx := range []context.Context{t.Context(), sourcecapture.WithCapture(t.Context(), foreign)} {
		if _, err := r.consumeCall(ctx, req, entry); !errors.Is(err, rpc.ErrInvalidRequest) || entry.consumed {
			t.Fatalf("missing/foreign capture consumed root: %v", err)
		}
	}
	limits, err := r.consumeCall(sourcecapture.WithCapture(t.Context(), sourceCapture), req, entry)
	if err != nil || limits.EvidenceCapture != sourceCapture {
		t.Fatalf("exact grant did not reach read: %+v / %v", limits, err)
	}
	if _, err := entry.PrepareEvidence(t.Context(), cfg); !errors.Is(err, rpc.ErrInvalidRequest) {
		t.Fatalf("consumed root prepared evidence: %v", err)
	}
	entry.Release()
	entry.Release()
	if entry.sourceCapture != nil || entry.limits.EvidenceCapture != nil || r.CallMemoryUsage().EvidenceReservedBytes != 0 {
		t.Fatal("release retained capture or E")
	}
	if _, err := entry.PrepareEvidence(t.Context(), cfg); !errors.Is(err, rpc.ErrInvalidRequest) {
		t.Fatalf("released root prepared evidence: %v", err)
	}
	plain := residentCall(t, r, methods.MethodChainID)
	if _, err := plain.CheckInput(methods.MethodChainID, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := r.consumeCall(t.Context(), req, plain); err != nil {
		t.Fatal(err)
	}
	if _, err := plain.PrepareEvidence(t.Context(), cfg); !errors.Is(err, rpc.ErrInvalidRequest) || plain.lease.evidenceAttempted {
		t.Fatalf("consumed plain root gained evidence: %v", err)
	}
}

func TestMemoryEvidenceExhaustionKeepsZeroCaptureAndExactGrant(t *testing.T) {
	for _, funded := range []bool{false, true} {
		t.Run(map[bool]string{false: "zero", true: "full"}[funded], func(t *testing.T) {
			r, cfg, amount := evidenceMemoryRuntime(t, funded)
			first := residentCall(t, r, methods.MethodChainID)
			second := residentCall(t, r, methods.MethodChainID)
			firstCapture, err := first.PrepareEvidence(t.Context(), cfg)
			if err != nil {
				t.Fatal(err)
			}
			before := r.CallMemoryUsage()
			sourceCapture, err := second.PrepareEvidence(t.Context(), cfg)
			if err != nil || sourceCapture == nil || sourceCapture == firstCapture || r.CallMemoryUsage() != before {
				t.Fatalf("exhausted E failed or changed A: %p / %v", sourceCapture, err)
			}
			sourceCapture.Record("", "", rpc.SourceRef{}, nil, "")
			snapshot := sourceCapture.Snapshot()
			if snapshot.Limit != cfg.BudgetBytes || snapshot.Bytes != 0 || len(snapshot.Raw)+len(snapshot.Fields) != 0 || snapshot.Dropped != 1 || !snapshot.Truncated {
				t.Fatalf("zero retention lost requested limit/drop: %+v", snapshot)
			}
			if _, err := second.CheckInput(methods.MethodChainID, nil); err != nil {
				t.Fatal(err)
			}
			req := rpc.Request{Method: methods.MethodChainID}
			if _, err := r.consumeCall(sourcecapture.WithCapture(t.Context(), firstCapture), req, second); !errors.Is(err, rpc.ErrInvalidRequest) || second.consumed {
				t.Fatalf("another live root's capture authorized read: %v", err)
			}
			if funded && before.EvidenceReservedBytes != amount {
				t.Fatalf("first root failed to occupy E: %+v", before)
			}
			first.Release()
			if _, err := r.consumeCall(sourcecapture.WithCapture(t.Context(), firstCapture), req, second); !errors.Is(err, rpc.ErrInvalidRequest) || second.consumed {
				t.Fatalf("released root's capture authorized read: %v", err)
			}
			if _, err := second.PrepareEvidence(t.Context(), cfg); !errors.Is(err, rpc.ErrInvalidRequest) {
				t.Fatalf("failed E attempt upgraded after capacity returned: %v", err)
			}
			limits, err := r.consumeCall(sourcecapture.WithCapture(t.Context(), sourceCapture), req, second)
			if err != nil || limits.EvidenceCapture != sourceCapture {
				t.Fatalf("zero capture could not execute: %+v / %v", limits, err)
			}
			second.Release()
			residentAssertIdle(t, r, r.callPolicy.BaselineBytes+r.callPolicy.EvidenceBytes)
		})
	}
}

func TestMemoryEvidenceConcurrentPrepareAndRelease(t *testing.T) {
	r, cfg, amount := evidenceMemoryRuntime(t, true)
	call := residentCall(t, r, methods.MethodChainID)
	var wg sync.WaitGroup
	var successes atomic.Int32
	for range 8 {
		wg.Go(func() {
			sourceCapture, err := call.PrepareEvidence(t.Context(), cfg)
			if err == nil && sourceCapture != nil {
				successes.Add(1)
			} else if !errors.Is(err, rpc.ErrInvalidRequest) {
				t.Errorf("concurrent preparation: %p / %v", sourceCapture, err)
			}
		})
	}
	wg.Wait()
	if successes.Load() != 1 || r.CallMemoryUsage().EvidenceReservedBytes != amount {
		t.Fatal("concurrent preparation acquired more than one capture")
	}
	for range 8 {
		wg.Go(call.Release)
	}
	wg.Wait()
	if call.sourceCapture != nil || call.lease.evidenceBytes != 0 {
		t.Fatal("repeated release kept capture ownership")
	}
	for range 16 {
		racing := residentCall(t, r, methods.MethodChainID)
		wg.Go(func() {
			if _, err := racing.PrepareEvidence(t.Context(), cfg); err != nil && !errors.Is(err, rpc.ErrInvalidRequest) {
				t.Errorf("prepare/release race: %v", err)
			}
		})
		wg.Go(racing.Release)
		wg.Wait()
		if racing.sourceCapture != nil || !racing.lease.released || r.CallMemoryUsage().EvidenceReservedBytes != 0 {
			t.Fatal("release race left an authorized capture or E")
		}
	}
	residentAssertIdle(t, r, r.callPolicy.BaselineBytes+r.callPolicy.EvidenceBytes)
}

func TestMemoryEvidenceClosedRootCannotAcquireOptionalBytes(t *testing.T) {
	r, cfg, _ := evidenceMemoryRuntime(t, true)
	call := residentCall(t, r, methods.MethodChainID)
	r.Close()
	if sourceCapture, err := call.PrepareEvidence(t.Context(), cfg); sourceCapture != nil || !errors.Is(err, pool.ErrClosed) || call.lease.evidenceAttempted {
		t.Fatalf("closed runtime granted optional E: %p / %v", sourceCapture, err)
	}
	if r.CallMemoryUsage().ReservedBytes == 0 {
		t.Fatal("close refunded the active mandatory root")
	}
}

type evidenceUnexpectedInput struct{ calls atomic.Int32 }

func (p *evidenceUnexpectedInput) MarshalJSON() ([]byte, error) {
	p.calls.Add(1)
	return []byte(`"unexpected"`), nil
}

func TestMemoryEvidenceRuntimeReadAndPrefilledPolicyRejectBeforeWork(t *testing.T) {
	r, cfg, _ := evidenceMemoryRuntime(t, true)
	sourceCapture := sourcecapture.New(cfg)
	input := new(evidenceUnexpectedInput)
	before := r.CallMemoryUsage()
	decision, err := r.Read(sourcecapture.WithCapture(t.Context(), sourceCapture), rpc.Request{Method: methods.MethodChainID, Params: []any{input}}, nil)
	if !errors.Is(err, rpc.ErrInvalidRequest) || decision == nil || decision.Prepared != nil || len(decision.Sources) != 0 || decision.Adjudication.Basis != 1 || decision.Adjudication.Required != r.corroboration.Required(1) {
		t.Fatalf("direct controlled Read bypassed root: %+v / %v", decision, err)
	}
	if input.calls.Load() != 0 || sourceCapture.Snapshot().Dropped != 0 || len(sourceCapture.Snapshot().Raw) != 0 || r.CallMemoryUsage() != before {
		t.Fatal("unsupported direct Read prepared input, captured or reserved")
	}
	for _, class := range []string{"small", "dynamic", "heavy"} {
		policy := workloadMemoryPolicy()
		work := map[string]*Workset{"small": &policy.Small, "dynamic": &policy.Dynamic, "heavy": &policy.Heavy}[class]
		work.Limits.EvidenceCapture = sourceCapture
		built, err := Compose(callMemoryComposition(1, &policy))
		if built != nil {
			built.Close()
		}
		if !errors.Is(err, rpc.ErrInvalidRequest) {
			t.Fatalf("%s accepted prefilled capture: %v", class, err)
		}
	}
}
