package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"strings"
	"testing"

	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/internal/rpccall/methods"
	"github.com/codermaybe/ethguard/internal/rpccall/sourcecapture"
	"github.com/codermaybe/ethguard/rpc"
)

func rawMemoryPolicy(t *testing.T, members int) CallMemoryPolicy {
	t.Helper()
	policy := workloadMemoryPolicy()
	policy.MaxCalls = 4
	for _, work := range []*Workset{&policy.Small, &policy.Dynamic, &policy.Heavy} {
		work.Limits.MaxRetainedResponseBytes = work.Limits.ResponseLimit
	}
	policy.Heavy.Limits.Request = adjudication.RequestLimits{MaxBytes: 1 << 20, MaxItems: 64, MaxDepth: 8, MaxDependencies: 4}
	minimum, err := rawSampleMinimumBytes(policy.Heavy.Limits, members)
	if err != nil {
		t.Fatal(err)
	}
	policy.Heavy = memoryTestWorksetAtMinimum(t, policy.Heavy.Limits, members, minimum)
	policy.CapacityBytes = 2 * minimum
	return policy
}

func TestRawSampleMemoryMinimumAndCompleteHeavyAdmission(t *testing.T) {
	for _, short := range []uint64{1, 0} {
		t.Run(map[uint64]string{0: "exact", 1: "short"}[short], func(t *testing.T) {
			policy := rawMemoryPolicy(t, 3)
			policy.Heavy.FixedBytes -= short
			r := callMemoryRuntime(t, 3, &policy)
			before := r.CallMemoryUsage()
			entry, decision, err := r.BeginCallEntry(t.Context(), CallEntryRawSample, "debug_unknown")
			if short != 0 {
				if entry != nil || !errors.Is(err, rpc.ErrMemoryBudget) || decision.Adjudication.Reason != rpc.ReasonResourceLimit || decision.Adjudication.Basis != 3 || decision.Adjudication.Required != 2 || r.CallMemoryUsage() != before {
					t.Fatalf("underdeclared raw root acquired work: %+v / %v", decision, err)
				}
				// Raw support does not alter the existing Heavy read declaration.
				ordinary, _, err := r.BeginCall(t.Context(), CallEntryNativeRead, methods.MethodGetBlockByHash)
				if err != nil {
					t.Fatal(err)
				}
				ordinary.Release()
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			defer entry.Release()
			want, err := worksetBytes(policy.Heavy, 3)
			if err != nil || entry.lease.requested != want || r.CallMemoryUsage().ReservedBytes != 0 {
				t.Fatal("raw entry changed Heavy amount")
			}
			if _, err := entry.AwaitAdmission(t.Context()); err != nil || r.CallMemoryUsage().ReservedBytes != want {
				t.Fatalf("exact raw admission: %v", err)
			}
			entry.Release()
			residentAssertIdle(t, r, 0)
		})
	}
	policy := rawMemoryPolicy(t, 3)
	minimum, _ := rawSampleMinimumBytes(policy.Heavy.Limits, 3)
	policy.CapacityBytes = minimum - 1 // Small still makes construction useful.
	r := callMemoryRuntime(t, 3, &policy)
	if entry, _, err := r.BeginCallEntry(t.Context(), CallEntryRawSample, "anything"); entry != nil || !errors.Is(err, rpc.ErrMemoryBudget) || r.CallMemoryUsage().PeakReservedBytes != 0 {
		t.Fatalf("raw amount grew or entered despite capacity: %v", err)
	}
}

func TestRawSampleMemoryMinimumChecksPreparationAndOverflow(t *testing.T) {
	policy := rawMemoryPolicy(t, 1)
	base, _ := rawSampleMinimumBytes(policy.Heavy.Limits, 1)
	for name, grow := range map[string]func(*CallMemoryPolicy){
		"request":  func(p *CallMemoryPolicy) { p.Heavy.Limits.Request.MaxBytes++ },
		"items":    func(p *CallMemoryPolicy) { p.Heavy.Limits.Request.MaxItems++ },
		"response": func(p *CallMemoryPolicy) { p.Heavy.Limits.ResponseLimit++ },
		"identity": func(p *CallMemoryPolicy) { p.Heavy.Limits.IdentityResponseLimit++ },
	} {
		t.Run(name, func(t *testing.T) {
			p := policy
			grow(&p)
			amount, err := rawSampleMinimumBytes(p.Heavy.Limits, 1)
			if err != nil || amount <= base {
				t.Fatalf("raw minimum omitted %s: %d <= %d / %v", name, amount, base, err)
			}
		})
	}
	deeper := policy.Heavy.Limits
	deeper.Request.MaxDepth++
	if amount, err := rawSampleMinimumBytes(deeper, 1); err != nil || amount != base {
		t.Fatalf("depth replicated bounded request storage: %d / %v", amount, err)
	}
	policy.Heavy.Limits.Request.MaxItems = math.MaxUint64
	r := callMemoryRuntime(t, 1, &policy)
	if entry, _, err := r.BeginCallEntry(t.Context(), CallEntryRawSample, "debug_raw"); entry != nil || !errors.Is(err, rpc.ErrInvalidRequest) || r.CallMemoryUsage().Entries != 0 {
		t.Fatalf("raw floor overflow admitted: %v", err)
	}
	if _, err := rawSampleMinimumBytes(policy.Heavy.Limits, 0); !errors.Is(err, rpc.ErrInvalidRequest) {
		t.Fatal("zero fleet accepted")
	}
}

func TestRawSampleMemoryMethodAndParamsShareEscapedBudget(t *testing.T) {
	method := "debug_<\n\"\\\u2028" + string([]byte{0xff})
	encoded, err := json.Marshal(method)
	if err != nil {
		t.Fatal(err)
	}
	limits := adjudication.RequestLimits{MaxBytes: int64(len(encoded) + 3 + 8), MaxItems: 1, MaxDepth: 4}
	remaining, err := rawSampleRequestLimits(method, limits)
	if err != nil || remaining.MaxBytes != 8 || remaining.MaxItems != limits.MaxItems || remaining.MaxDepth != limits.MaxDepth {
		t.Fatalf("method escaped budget: %+v / %v", remaining, err)
	}
	if _, _, err := adjudication.FreezeParamsBounded([]any{"abc"}, remaining); err != nil {
		t.Fatal(err)
	}
	limits.MaxBytes--
	remaining, err = rawSampleRequestLimits(method, limits)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := adjudication.FreezeParamsBounded([]any{"abc"}, remaining); !errors.Is(err, rpc.ErrMemoryBudget) {
		t.Fatal("method and params each spent the whole budget")
	}
	limits.MaxBytes = int64(len(encoded) + 4)
	if _, err := rawSampleRequestLimits(method, limits); !errors.Is(err, rpc.ErrMemoryBudget) {
		t.Fatal("method consumed minimum params space")
	}
}

func TestRawSampleMemoryHasNoEvidenceGrantOrForeignCapture(t *testing.T) {
	policy := rawMemoryPolicy(t, 1)
	r := callMemoryRuntime(t, 1, &policy)
	call, _, err := r.BeginCall(t.Context(), CallEntryRawSample, "debug_raw")
	if err != nil {
		t.Fatal(err)
	}
	defer call.Release()
	before := r.CallMemoryUsage()
	if sourceCapture, err := call.PrepareEvidence(t.Context(), sourcecapture.Config{BudgetBytes: 1024}); sourceCapture != nil || !errors.Is(err, rpc.ErrInvalidRequest) || call.lease.evidenceAttempted {
		t.Fatalf("raw root prepared evidence: %p / %v", sourceCapture, err)
	}
	if acquired, err := call.TryReserveEvidence(1); acquired || !errors.Is(err, rpc.ErrInvalidRequest) || call.lease.evidenceAttempted {
		t.Fatalf("raw root acquired E: %v / %v", acquired, err)
	}
	foreign := sourcecapture.New(sourcecapture.Config{BudgetBytes: 1024})
	input := new(evidenceUnexpectedInput)
	if observations, err := r.Sample(sourcecapture.WithCapture(t.Context(), foreign), "debug_raw", []any{input}, call); observations != nil || !errors.Is(err, rpc.ErrInvalidRequest) || input.calls.Load() != 0 || call.consumed || r.CallMemoryUsage() != before {
		t.Fatalf("raw foreign capture reached preparation: %+v / %v", observations, err)
	}
	if got := foreign.Snapshot(); len(got.Raw) != 0 || got.Dropped != 0 {
		t.Fatal("raw root wrote foreign material")
	}
}

func TestRawSampleMemoryCompletePlanKeepsWholeHeavyDeclaration(t *testing.T) {
	policy := rawMemoryPolicy(t, 2)
	want := completeMemoryAmount(t, policy.Heavy, 2)
	policy.CapacityBytes = 2 * want
	r := completeMemoryRuntime(t, 2, &policy)
	call, _, err := r.BeginCall(t.Context(), CallEntryRawSample, "unknown")
	if err != nil {
		t.Fatal(err)
	}
	defer call.Release()
	if call.entry != CallEntryRawSample || call.lease.bytes != want || call.limits.MaxRetainedResponseBytes != policy.Heavy.Limits.MaxRetainedResponseBytes {
		t.Fatal("raw root selected a smaller workset or removed full allowance")
	}
	if _, err := call.CheckInput("unknown", []any{"x"}); err != nil {
		t.Fatal("raw method was admitted through a registry")
	}
}

func TestRawSampleMemoryLongMethodRejectedBeforeEntry(t *testing.T) {
	policy := rawMemoryPolicy(t, 1)
	r := callMemoryRuntime(t, 1, &policy)
	method := strings.Repeat("x", int(policy.Heavy.Limits.Request.MaxBytes)+1)
	if call, _, err := r.BeginCallEntry(context.Background(), CallEntryRawSample, method); call != nil || !errors.Is(err, rpc.ErrMemoryBudget) || len(err.Error()) > 200 || r.CallMemoryUsage().Entries != 0 {
		t.Fatalf("long raw method retained before admission: %v", err)
	}
}
