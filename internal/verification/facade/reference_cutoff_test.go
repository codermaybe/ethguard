package ethguard_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"sync/atomic"
	"testing"

	"github.com/codermaybe/ethguard"
	"github.com/codermaybe/ethguard/rpc"
	"github.com/codermaybe/ethguard/rpctest"
)

// A parent lookup can only start after complete, valid tips have been consumed.
// Cancel there, not on receipt of an HTTP request or an incomplete header.
func TestBalanceReferenceCancellationKeepsAdmittedEvidence(t *testing.T) {
	sink := &recorderSink{}
	client, nodes := fleet(t, 3, ethguard.Config{Recorder: sink})
	ctx, cancel := context.WithCancelCause(t.Context())
	defer cancel(nil)
	cause := errors.New("caller stopped ancestry establishment")
	var parents atomic.Int32
	allParents := make(chan struct{})
	heads := make([]json.RawMessage, len(nodes))
	for i, node := range nodes {
		heads[i] = wireHeader(referenceHeader(uint64(20 + 2*i)))
		node.ReturnRaw("eth_getBlockByNumber", heads[i])
		node.Handle("eth_getBlockByHash", func(call rpctest.Call) (any, error) {
			if parents.Add(1) == 3 {
				cancel(cause)
				close(allParents)
			}
			select {
			case <-allParents:
			case <-call.Context.Done():
			}
			return nil, call.Context.Err()
		})
		node.Return("eth_getBalance", "0x2a")
	}
	base, evidenceErr := ethguard.WithSourceEvidence(ctx, 1<<20)
	if evidenceErr != nil {
		t.Fatal(evidenceErr)
	}
	base, capture := ethguard.WithResult(base)
	value, result, err := client.BalanceAt(base, singleSourceAccount, nil)
	if value != nil || !errors.Is(err, context.Canceled) || !errors.Is(err, cause) || !errors.Is(result.Err, cause) || errors.Is(err, ethguard.ErrInsufficientSupport) || result.Decision == nil || result.Decision.Reference == nil || result.SourceEvidence == nil {
		t.Fatalf("canceled business read lost cancellation/evidence: %v / %+v / %v", value, result, err)
	}
	ref := result.Decision.Reference
	if len(ref.Sources) != len(nodes) || ref.Status != rpc.Unknown || ref.Hash != "" || ref.Adjudication.Reason != rpc.ReasonUnassessed || ref.Adjudication.Basis != 3 || ref.Adjudication.Required != 2 || len(ref.Participants) != 3 || len(ref.CollectionFaults) != 1 || !errors.Is(ref.CollectionFaults[0], cause) {
		t.Fatalf("partial reference was replaced by a vote result: %+v", ref)
	}
	captured, done, captureErr := capture.Result()
	if !done || captureErr != nil || !errors.Is(captured.Err, cause) || !reflect.DeepEqual(captured.Decision, result.Decision) {
		t.Fatalf("capture lost formed reference: %+v / %v / %v", captured, done, captureErr)
	}
	// Two admitted tips can start a parent lookup on all three nodes. The
	// minority tip may be canceled before the server ever sees its request.
	validated := 0
	sources := client.Sources()
	for i, node := range nodes {
		calls := node.Calls()
		if n := len(businessCalls(calls, "eth_getBalance")); n != 0 {
			t.Fatalf("source %d received %d balance requests after reference failure", i, n)
		}
		if n := len(businessCalls(calls, "eth_getBlockByHash")); n != 1 {
			t.Fatalf("source %d received %d parent requests, want 1", i, n)
		}
		tips := len(anchorCalls(calls))
		if tips > 1 {
			t.Fatalf("source %d received %d tip requests, want at most 1", i, tips)
		}
		source := ref.Sources[i]
		if source.Answer.Interpretation.State == rpc.InterpretationValidated {
			validated++
			if tips != 1 || source.Source.URL != node.URL() {
				t.Fatalf("source %d validated without a matching tip request: %+v", i, source)
			}
			seen := 0
			for _, raw := range result.SourceEvidence.Raw {
				if raw.Method == "anchor" && raw.Stage == "response" && raw.Source == source.Source {
					seen++
					if !bytes.Equal(raw.Value, heads[i]) {
						t.Fatalf("source %d: admitted tip bytes changed", i)
					}
				}
			}
			if seen != 1 {
				t.Fatalf("source %d: captured admitted tip %d times, want 1", i, seen)
			}
		}
		h := sources[i].Health
		if h.Failures != 0 || h.Successes > 1 || h.RequestInFlight != 0 {
			t.Fatalf("source %d health/join: %+v", i, h)
		}
	}
	if validated < ref.Adjudication.Required {
		t.Fatalf("only %d admitted tips retained, want at least %d", validated, ref.Adjudication.Required)
	}
	assertFailedReferenceEvents(t, sink)
}

func assertFailedReferenceEvents(t *testing.T, sink *recorderSink) {
	t.Helper()
	events := sink.decisionEvents()
	if len(events) != 2 || events[0].Method != "anchor" || events[0].Status != "failed" || events[1].Method != "eth_getBalance" || events[1].Status != "failed" || len(events[1].Attempts) != 0 {
		t.Fatalf("reference/business events not once-only: %+v", events)
	}
}

// A malformed minority cannot override valid candidate facts. Missing parent
// objects do not grant extra votes or authorize the dependent balance request.
func TestBalanceReferenceMalformedMinorityAndParentFailure(t *testing.T) {
	for _, parentFailure := range []bool{false, true} {
		name := "one-candidate"
		if parentFailure {
			name = "parent-supply-failure"
		}
		t.Run(name, func(t *testing.T) {
			sink := &recorderSink{}
			client, nodes := fleet(t, 3, ethguard.Config{Recorder: sink})
			malformed := json.RawMessage(`{"unknown":{"duplicate":1,"duplicate":2}}`)
			nodes[0].ReturnRaw("eth_getBlockByNumber", malformed)
			nodes[1].ReturnRaw("eth_getBlockByNumber", wireHeader(referenceHeader(20)))
			if parentFailure {
				nodes[1].ReturnRaw("eth_getBlockByNumber", wireHeader(referenceHeader(21)))
				nodes[2].ReturnRaw("eth_getBlockByNumber", wireHeader(referenceHeader(19)))
			} else {
				nodes[2].Fail("eth_getBlockByNumber", -32602, "head refused")
			}
			for _, node := range nodes {
				node.Fail("eth_getBlockByHash", -32602, "parent unavailable")
				node.Return("eth_getBalance", "0x2a")
			}
			ctx, evidenceErr := ethguard.WithSourceEvidence(t.Context(), 1<<20)
			if evidenceErr != nil {
				t.Fatal(evidenceErr)
			}
			value, result, err := client.BalanceAt(ctx, singleSourceAccount, nil)
			want := ethguard.ErrInsufficientSupport
			if parentFailure {
				want = ethguard.ErrConflict
			}
			if value != nil || !errors.Is(err, want) || errors.Is(err, ethguard.ErrMalformedResponse) || result.Decision == nil || result.Decision.Reference == nil || result.SourceEvidence == nil {
				t.Fatalf("minority failure replaced round result: %v / %+v / %v", value, result, err)
			}
			ref := result.Decision.Reference
			if ref.Status != rpc.Unknown || ref.Hash != "" || ref.Adjudication.Basis != 3 || ref.Adjudication.Required != 2 || len(ref.Sources) != 3 || len(ref.Participants) != 3 || !errors.Is(ref.Sources[0].Answer.Interpretation.Cause, rpc.ErrMalformedResponse) || ref.Sources[1].Answer.Interpretation.State != rpc.InterpretationValidated || len(ref.CollectionFaults) != 0 {
				t.Fatalf("reference source facts lost: %+v", ref)
			}
			keptMalformed := 0
			for _, raw := range result.SourceEvidence.Raw {
				if raw.Method == "anchor" && raw.Source == ref.Sources[0].Source && bytes.Equal(raw.Value, malformed) {
					keptMalformed++
				}
			}
			if keptMalformed != 1 {
				t.Fatalf("malformed original captured %d times: %+v", keptMalformed, result.SourceEvidence)
			}
			for i, node := range nodes {
				calls := node.Calls()
				if len(businessCalls(calls, "eth_getBalance")) != 0 || len(businessCalls(calls, "eth_getBlockByNumber")) != 1 {
					t.Fatalf("source %d calls: %+v", i, calls)
				}
				wantParents := 0
				if parentFailure {
					wantParents = 2
				}
				if len(businessCalls(calls, "eth_getBlockByHash")) != wantParents {
					t.Fatalf("source %d parent attempts: %+v", i, calls)
				}
				h := client.Sources()[i].Health
				if h.RequestInFlight != 0 || i == 0 && (h.Failures != 1 || h.Successes != 0) || i == 1 && (h.Successes != 1 || h.Failures != 0) || parentFailure && i == 2 && (h.Successes != 1 || h.Failures != 0) {
					t.Fatalf("source %d health not settled once: %+v", i, h)
				}
			}
			assertFailedReferenceEvents(t, sink)
		})
	}
}
