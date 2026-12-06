package runtime

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"math"
	"strings"
	"testing"

	"github.com/codermaybe/ethguard/internal/rpccall/methods"
	"github.com/codermaybe/ethguard/internal/rpccall/sourcecapture"
	"github.com/codermaybe/ethguard/internal/sources/transport/jsonrpc/rpcwire"
	"github.com/codermaybe/ethguard/rpc"
)

func writeMemoryPolicy(t *testing.T, members int) CallMemoryPolicy {
	t.Helper()
	p := workloadMemoryPolicy()
	p.MaxCalls = 4
	for _, work := range []*Workset{&p.Small, &p.Dynamic, &p.Heavy} {
		work.Limits.MaxRetainedResponseBytes = work.Limits.ResponseLimit
	}
	p.Heavy.Limits.Request.MaxBytes = 1 << 20
	p.Heavy.Limits.Request.MaxItems, p.Heavy.Limits.Request.MaxDepth = 64, 8
	minimum, err := writeMinimumBytes(p.Heavy.Limits, members)
	if err != nil {
		t.Fatal(err)
	}
	p.Heavy = memoryTestWorksetAtMinimum(t, p.Heavy.Limits, members, minimum)
	p.CapacityBytes = 2 * minimum
	return p
}

func TestWriteMemoryMinimumAndCompleteHeavyAdmission(t *testing.T) {
	for _, short := range []uint64{1, 0} {
		t.Run(map[uint64]string{0: "exact", 1: "short"}[short], func(t *testing.T) {
			policy := writeMemoryPolicy(t, 3)
			policy.Heavy.FixedBytes -= short
			r := callMemoryRuntime(t, 3, &policy)
			before := r.CallMemoryUsage()
			call, decision, err := r.BeginCallEntry(t.Context(), CallEntryBroadcast, methods.MethodSendRawTransaction)
			if short != 0 {
				if call != nil || !errors.Is(err, rpc.ErrMemoryBudget) || decision.Adjudication.Basis != 3 || decision.Adjudication.Required != 2 || decision.Adjudication.Reason != rpc.ReasonResourceLimit || r.CallMemoryUsage() != before {
					t.Fatalf("undersized broadcast entered: %+v / %v", decision, err)
				}
				native, _, err := r.BeginCall(t.Context(), CallEntryNativeRead, methods.MethodGetBlockByHash)
				if err != nil {
					t.Fatal("write floor changed native Heavy support", err)
				}
				native.Release()
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			defer call.Release()
			amount, _ := worksetBytes(policy.Heavy, 3)
			if call.lease.requested != amount || r.CallMemoryUsage().ReservedBytes != 0 {
				t.Fatal("entry enlarged or prematurely acquired Heavy")
			}
			if _, err := call.AwaitAdmission(t.Context()); err != nil || r.CallMemoryUsage().ReservedBytes != amount {
				t.Fatalf("exact admission: %v", err)
			}
			call.Release()
			residentAssertIdle(t, r, 0)
		})
	}
	policy := writeMemoryPolicy(t, 3)
	amount, _ := worksetBytes(policy.Heavy, 3)
	policy.CapacityBytes = amount - 1
	r := callMemoryRuntime(t, 3, &policy)
	if call, _, err := r.BeginCallEntry(t.Context(), CallEntryBroadcast, methods.MethodSendRawTransaction); call != nil || !errors.Is(err, rpc.ErrMemoryBudget) || r.CallMemoryUsage().PeakReservedBytes != 0 {
		t.Fatalf("impossible complete amount admitted: %v", err)
	}
}

func TestWriteMemoryMinimumChecksDimensionsAndOverflow(t *testing.T) {
	policy := writeMemoryPolicy(t, 1)
	base, _ := writeMinimumBytes(policy.Heavy.Limits, 1)
	for name, change := range map[string]func(*CallMemoryPolicy){
		"request":  func(p *CallMemoryPolicy) { p.Heavy.Limits.Request.MaxBytes += 2 },
		"response": func(p *CallMemoryPolicy) { p.Heavy.Limits.ResponseLimit++ },
		"identity": func(p *CallMemoryPolicy) { p.Heavy.Limits.IdentityResponseLimit++ },
	} {
		t.Run(name, func(t *testing.T) {
			grown := policy
			change(&grown)
			got, err := writeMinimumBytes(grown.Heavy.Limits, 1)
			if err != nil || got <= base {
				t.Fatalf("minimum omitted %s: %d / %v", name, got, err)
			}
		})
	}
	if got, err := writeMinimumBytes(policy.Heavy.Limits, 2); err != nil || got <= base {
		t.Fatal("minimum omitted another member")
	}
	for _, bad := range []string{"request", "items", "response", "identity", "overflow"} {
		p := policy
		switch bad {
		case "request":
			p.Heavy.Limits.Request.MaxBytes = writeRequestOverhead + 1
		case "items":
			p.Heavy.Limits.Request.MaxItems = 0
		case "response":
			p.Heavy.Limits.ResponseLimit = 0
		case "identity":
			p.Heavy.Limits.IdentityResponseLimit = 0
		case "overflow":
			p.Heavy.Limits.ResponseLimit = math.MaxInt64
		}
		if _, err := writeMinimumBytes(p.Heavy.Limits, 1); !errors.Is(err, rpc.ErrInvalidRequest) {
			t.Fatalf("invalid %s minimum accepted: %v", bad, err)
		}
	}
	if _, err := writeMinimumBytes(policy.Heavy.Limits, 0); !errors.Is(err, rpc.ErrInvalidRequest) {
		t.Fatal("empty fleet accepted")
	}
}

func TestWriteMemoryRequestIncludesActualMaxIDWireEnvelope(t *testing.T) {
	limits := writeMemoryPolicy(t, 1).Heavy.Limits.Request
	limits.MaxBytes = 512
	limit, err := writeRawLimit(limits)
	if err != nil {
		t.Fatal(err)
	}
	raw := make([]byte, limit)
	if err := checkWriteInput(raw, limits); err != nil {
		t.Fatal(err)
	}
	body, err := rpcwire.EncodeRequest(json.RawMessage(`18446744073709551615`), methods.MethodSendRawTransaction, []any{"0x" + hex.EncodeToString(raw)})
	if err != nil || len(body) != 93+2*len(raw) || int64(len(body)) > limits.MaxBytes {
		t.Fatalf("write envelope exceeded H/P: bytes=%d / %v", len(body), err)
	}
	if err := checkWriteInput(make([]byte, len(raw)+1), limits); !errors.Is(err, rpc.ErrMemoryBudget) {
		t.Fatal("raw bytes spent P without hex/envelope charge")
	}
	limits.MaxBytes--
	if err := checkWriteInput(raw, limits); !errors.Is(err, rpc.ErrMemoryBudget) {
		t.Fatal("request exact minus one accepted")
	}
	if err := checkWriteInput(nil, limits); !errors.Is(err, rpc.ErrInvalidRequest) {
		t.Fatal("empty payload changed classification")
	}
}

func TestWriteMemoryCredentialGateBeforeActualInput(t *testing.T) {
	for _, state := range []string{"nil", "entry", "foreign", "released", "replay", "read", "raw", "capture"} {
		t.Run(state, func(t *testing.T) {
			policy := writeMemoryPolicy(t, 1)
			r := callMemoryRuntime(t, 1, &policy)
			var call *CallReservation
			if state != "nil" {
				owner, entry, method := r, CallEntryBroadcast, methods.MethodSendRawTransaction
				if state == "foreign" {
					owner = callMemoryRuntime(t, 1, &policy)
				}
				if state == "read" {
					entry, method = CallEntryNativeRead, methods.MethodChainID
				}
				if state == "raw" {
					entry = CallEntryRawSample
				}
				var err error
				call, _, err = owner.BeginCallEntry(t.Context(), entry, method)
				if err != nil {
					t.Fatal(err)
				}
				defer call.Release()
				if state != "entry" {
					if _, err := call.AwaitAdmission(t.Context()); err != nil {
						t.Fatal(err)
					}
				}
				if state == "released" {
					call.Release()
				}
				if state == "replay" {
					if _, err := owner.consumeEntry(t.Context(), rpc.Request{Method: method}, call, CallEntryBroadcast); err != nil {
						t.Fatal(err)
					}
				}
			}
			ctx := t.Context()
			sourceCapture := sourcecapture.New(sourcecapture.Config{BudgetBytes: 1024})
			if state == "capture" {
				ctx = sourcecapture.WithCapture(ctx, sourceCapture)
			}
			// If input processing happened first, this would be MemoryBudget.
			decision, err := r.Broadcast(ctx, make([]byte, policy.Heavy.Limits.Request.MaxBytes), call)
			if !errors.Is(err, rpc.ErrInvalidRequest) || errors.Is(err, rpc.ErrMemoryBudget) || decision == nil || decision.Status != rpc.WriteUnknown || decision.SubmittedHash != "" || decision.Adjudication.Basis != 1 || len(decision.Sources) != 0 {
				t.Fatalf("invalid %s credential reached input: %+v / %v", state, decision, err)
			}
			if call != nil && state != "replay" && call.consumed {
				t.Fatal("invalid credential consumed")
			}
			if snapshot := sourceCapture.Snapshot(); len(snapshot.Raw) != 0 || snapshot.Dropped != 0 {
				t.Fatal("foreign capture used")
			}
		})
	}
}

func TestWriteMemoryRechecksActualBytesAndKeepsEvidenceGrant(t *testing.T) {
	policy := writeMemoryPolicy(t, 1)
	r := callMemoryRuntime(t, 1, &policy)
	call, _, err := r.BeginCall(t.Context(), CallEntryBroadcast, methods.MethodSendRawTransaction)
	if err != nil {
		t.Fatal(err)
	}
	defer call.Release()
	if _, err := call.CheckInput(methods.MethodSendRawTransaction, []any{[]byte{1}}); err != nil {
		t.Fatal(err)
	}
	sourceCapture, err := call.PrepareEvidence(t.Context(), sourcecapture.Config{BudgetBytes: 1024})
	if err != nil || sourceCapture == nil {
		t.Fatalf("write evidence grant: %v", err)
	}
	ctx := sourcecapture.WithCapture(t.Context(), sourceCapture)
	decision, err := r.Broadcast(ctx, make([]byte, policy.Heavy.Limits.Request.MaxBytes), call)
	if !errors.Is(err, rpc.ErrMemoryBudget) || decision == nil || decision.Adjudication.Reason != rpc.ReasonResourceLimit || decision.SubmittedHash != "" || !call.consumed || !call.lease.evidenceAttempted {
		t.Fatalf("checked small payload authorized later oversized bytes: %+v / %v", decision, err)
	}
	if _, err := r.ReadStrict(t.Context(), rpc.Request{Method: methods.MethodSendRawTransaction}, call); !errors.Is(err, rpc.ErrInvalidRequest) {
		t.Fatal("write credential became read")
	}
}

func TestWriteMemoryFullDeclarationRequiresHeavyClass(t *testing.T) {
	policy := writeMemoryPolicy(t, 2)
	amount := completeMemoryAmount(t, policy.Heavy, 2)
	policy.CapacityBytes = amount
	r := completeMemoryRuntime(t, 2, &policy)
	call, _, err := r.BeginCall(t.Context(), CallEntryBroadcast, methods.MethodSendRawTransaction)
	if err != nil {
		t.Fatal(err)
	}
	defer call.Release()
	if call.lease.bytes != amount || call.limits != policy.Heavy.Limits {
		t.Fatal("write shortened the complete Heavy declaration")
	}
	for _, method := range []string{"", methods.MethodChainID, strings.Repeat("x", 1<<20)} {
		if call, _, err := r.BeginCallEntry(t.Context(), CallEntryBroadcast, method); call != nil || !errors.Is(err, rpc.ErrInvalidRequest) || len(err.Error()) > 256 {
			t.Fatal("write method identity was not fixed")
		}
	}
	smallOnly := callMemoryTestPolicy(1)
	smallRuntime := callMemoryRuntime(t, 1, &smallOnly)
	if call, _, err := smallRuntime.BeginCallEntry(t.Context(), CallEntryBroadcast, methods.MethodSendRawTransaction); call != nil || !errors.Is(err, rpc.ErrInvalidRequest) {
		t.Fatal("absent Heavy class enabled broadcast")
	}
}
