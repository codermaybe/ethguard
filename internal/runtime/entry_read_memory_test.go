package runtime

import (
	"errors"
	"strings"
	"testing"

	"github.com/codermaybe/ethguard/internal/rpccall/methods"
	"github.com/codermaybe/ethguard/rpc"
)

func TestEntryReadMemoryUsesDeclaredClasses(t *testing.T) {
	policy := rawMemoryPolicy(t, 3)
	r := callMemoryRuntime(t, 3, &policy)
	for _, tc := range []struct {
		entry  CallEntry
		method string
		work   Workset
	}{
		{CallEntryGenericRead, methods.MethodChainID, policy.Small},
		{CallEntryGenericRead, methods.MethodGetCode, policy.Dynamic},
		{CallEntryGenericRead, methods.MethodGetBlockByHash, policy.Heavy},
		{CallEntryAnchor, "", policy.Small},
		{CallEntryRawSample, "not_registered", policy.Heavy},
	} {
		call, _, err := r.BeginCall(t.Context(), tc.entry, tc.method)
		if err != nil {
			t.Fatal(err)
		}
		want, _ := worksetBytes(tc.work, 3)
		if call.entry != tc.entry || call.lease.bytes != want || call.limits != tc.work.Limits {
			t.Fatalf("entry %d selected wrong shape", tc.entry)
		}
		call.Release()
	}
	smallOnly := callMemoryTestPolicy(1)
	smallRuntime := callMemoryRuntime(t, 1, &smallOnly)
	for _, tc := range []struct {
		entry     CallEntry
		method    string
		supported bool
	}{
		{CallEntryGenericRead, methods.MethodChainID, true},
		{CallEntryAnchor, "", true},
		{CallEntryGenericRead, methods.MethodGetCode, false},
		{CallEntryRawSample, "not_registered", false},
	} {
		call, _, err := smallRuntime.BeginCallEntry(t.Context(), tc.entry, tc.method)
		if tc.supported {
			if err != nil || call == nil {
				t.Fatalf("complete Small class rejected entry %d: %v", tc.entry, err)
			}
			call.Release()
		} else if call != nil || !errors.Is(err, rpc.ErrInvalidRequest) {
			t.Fatalf("missing class enabled entry %d: %v", tc.entry, err)
		}
	}

}

func TestEntryReadMemoryCredentialsCannotCrossSurfaces(t *testing.T) {
	policy := rawMemoryPolicy(t, 1)
	r := callMemoryRuntime(t, 1, &policy)
	native, _, err := r.BeginCall(t.Context(), CallEntryNativeRead, methods.MethodChainID)
	if err != nil {
		t.Fatal(err)
	}
	defer native.Release()
	if _, err := native.CheckInput(methods.MethodChainID, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Read(t.Context(), rpc.Request{Method: methods.MethodChainID}, native); !errors.Is(err, rpc.ErrInvalidRequest) || native.consumed {
		t.Fatal("native credential became generic")
	}
	generic, _, err := r.BeginCall(t.Context(), CallEntryGenericRead, methods.MethodChainID)
	if err != nil {
		t.Fatal(err)
	}
	defer generic.Release()
	if _, err := generic.CheckInput(methods.MethodChainID, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := r.ReadStrict(t.Context(), rpc.Request{Method: methods.MethodChainID}, generic); !errors.Is(err, rpc.ErrInvalidRequest) || generic.consumed {
		t.Fatal("generic credential became strict")
	}
	anchor, _, err := r.BeginCall(t.Context(), CallEntryAnchor, "")
	if err != nil {
		t.Fatal(err)
	}
	defer anchor.Release()
	if _, err := anchor.CheckInput("", []any{"safe"}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Sample(t.Context(), "", nil, anchor); !errors.Is(err, rpc.ErrInvalidRequest) || anchor.consumed {
		t.Fatal("anchor credential became raw")
	}
	raw, _, err := r.BeginCall(t.Context(), CallEntryRawSample, "")
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Release()
	if _, err := raw.CheckInput("", []any{"safe"}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Anchor(t.Context(), "safe", raw); !errors.Is(err, rpc.ErrInvalidRequest) || raw.consumed {
		t.Fatal("raw credential became anchor")
	}
	// Failed cross-surface attempts do not consume the original owners.
	if _, err := r.consumeCall(t.Context(), rpc.Request{Method: methods.MethodChainID}, native); err != nil {
		t.Fatal(err)
	}
	if _, err := r.consumeEntry(t.Context(), rpc.Request{Method: methods.MethodChainID}, generic, CallEntryGenericRead); err != nil {
		t.Fatal(err)
	}
}

func TestEntryReadMemoryDirectInvalidCredentialsRejectBeforeFreeze(t *testing.T) {
	for _, entry := range []CallEntry{CallEntryGenericRead, CallEntryAnchor, CallEntryRawSample} {
		for _, state := range []string{"nil", "entry", "foreign", "released", "replayed"} {
			t.Run(strings.Join([]string{map[CallEntry]string{CallEntryGenericRead: "generic", CallEntryAnchor: "anchor", CallEntryRawSample: "raw"}[entry], state}, "/"), func(t *testing.T) {
				policy := rawMemoryPolicy(t, 1)
				r := callMemoryRuntime(t, 1, &policy)
				method := methods.MethodChainID
				if entry == CallEntryAnchor {
					method = ""
				}
				var call *CallReservation
				if state != "nil" {
					owner := r
					if state == "foreign" {
						owner = callMemoryRuntime(t, 1, &policy)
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
						params := []any(nil)
						if entry == CallEntryAnchor {
							params = []any{"safe"}
						}
						if _, err := call.CheckInput(method, params); err != nil {
							t.Fatal(err)
						}
						if state == "released" {
							call.Release()
						} else if state == "replayed" {
							if _, err := owner.consumeEntry(t.Context(), rpc.Request{Method: method}, call, entry); err != nil {
								t.Fatal(err)
							}
						}
					}
				}
				input := new(evidenceUnexpectedInput)
				var err error
				switch entry {
				case CallEntryGenericRead:
					_, err = r.Read(t.Context(), rpc.Request{Method: method, Params: []any{input}}, call)
				case CallEntryAnchor:
					_, err = r.Anchor(t.Context(), "safe", call)
				case CallEntryRawSample:
					_, err = r.Sample(t.Context(), method, []any{input}, call)
				}
				if !errors.Is(err, rpc.ErrInvalidRequest) || input.calls.Load() != 0 {
					t.Fatalf("invalid %s credential prepared work: %v", state, err)
				}
			})
		}
	}
}

func TestEntryReadMemoryRejectsUnknownMethodAndOversizedAnchorText(t *testing.T) {
	policy := rawMemoryPolicy(t, 3)
	r := callMemoryRuntime(t, 3, &policy)
	for _, method := range []string{"debug_unknown", rpc.WriteMethodEthSendRawTransaction, strings.Repeat("huge", 10000)} {
		call, decision, err := r.BeginCallEntry(t.Context(), CallEntryGenericRead, method)
		if call != nil || !errors.Is(err, rpc.ErrInvalidRequest) || decision.Adjudication.Basis != 3 || len(err.Error()) > 256 || r.CallMemoryUsage().PeakReservedBytes != 0 {
			t.Fatalf("invalid generic method reached preparation: %+v / %v", decision, err)
		}
		if method == rpc.WriteMethodEthSendRawTransaction && !strings.Contains(err.Error(), "use SendRawTransaction") {
			t.Fatal("write hint was lost")
		}
	}
	anchor, _, err := r.BeginCall(t.Context(), CallEntryAnchor, "")
	if err != nil {
		t.Fatal(err)
	}
	defer anchor.Release()
	decision, err := anchor.CheckInput("", []any{strings.Repeat("UPPER", 1000)})
	if !errors.Is(err, rpc.ErrInvalidRequest) || len(err.Error()) > 200 || anchor.checked || decision.Adjudication.Basis != 3 {
		t.Fatalf("anchor text allocated diagnostics: %+v / %v", decision, err)
	}
}
