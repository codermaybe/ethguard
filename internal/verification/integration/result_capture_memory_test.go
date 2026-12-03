package ethguard_test

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"sync/atomic"
	"testing"
	"time"

	"github.com/codermaybe/ethguard"
	"github.com/codermaybe/ethguard/internal/rpccall/methods"
	"github.com/codermaybe/ethguard/rpc"
	"github.com/codermaybe/ethguard/rpctest"
)

func TestResultCaptureEarlyStopIsInvocationScopedAndDefensive(t *testing.T) {
	// Zero disables identity probes: each scripted ChainID request is exactly
	// one business invocation, even though the two invocations return different
	// quantities. The ordinary client has no experimental memory policy.
	client, nodes := fleet(t, 1, 0, 3)
	ready := [2]chan struct{}{make(chan struct{}), make(chan struct{})}
	cancelled := [2]chan struct{}{make(chan struct{}), make(chan struct{})}
	var entered [2]atomic.Int32
	var calls [3]atomic.Int32
	for i, node := range nodes {
		node.Handle(methods.MethodChainID, func(call rpctest.Call) (any, error) {
			round := int(calls[i].Add(1)) - 1
			if round >= len(ready) {
				t.Errorf("source %d replayed a business invocation", i)
				return nil, rpctest.RPCError(-32603, "unexpected request")
			}
			if entered[round].Add(1) == int32(len(nodes)) {
				close(ready[round])
			}
			select {
			case <-ready[round]:
			case <-call.Context.Done():
				return nil, call.Context.Err()
			}
			if i == 2 {
				// This source cannot produce a business body. Waiting on the
				// actual request context proves cleanup cancellation, not that
				// a server write was observed by the read coordinator.
				<-call.Context.Done()
				close(cancelled[round])
				return nil, call.Context.Err()
			}
			return fmt.Sprintf("0x%x", round+1), nil
		})
	}
	caller, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	base, err := ethguard.WithSourceEvidence(caller, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	var firstCapture *ethguard.ResultCapture
	var firstSnapshot ethguard.CallResult
	for round := range 2 {
		ctx, capture := ethguard.WithResult(base)
		value, direct, err := client.ChainID(ctx)
		if err != nil || value == nil || value.Int64() != int64(round+1) || direct.Decision == nil {
			t.Fatalf("round %d = %v / %+v / %v", round, value, direct, err)
		}
		select {
		case <-cancelled[round]:
		case <-caller.Done():
			t.Fatal("early-stop cleanup did not cancel the third request")
		}
		result, published, captureErr := capture.Result()
		if !published || captureErr != nil || !reflect.DeepEqual(result, direct) {
			t.Fatalf("round %d capture differs from delivery: %+v / %+v / %v / %v", round, result, direct, published, captureErr)
		}
		d := result.Decision
		if d.Status != rpc.Corroborated || d.Adjudication.Basis != 3 || d.Adjudication.Required != 2 || len(d.Support) != 2 || len(d.Reject) != 0 || len(d.Sources) != 3 {
			t.Fatalf("round %d changed early-stop voting facts: %+v", round, d)
		}
		last := d.Sources[2]
		if !last.Attempted || !errors.Is(last.Exchange.Cause, rpc.ErrDecisionComplete) || last.Answer.Kind != rpc.AnswerUnassessed || last.Relation == rpc.VerdictSupported {
			t.Fatalf("unobserved source supplied a vote or body: %+v", last)
		}
		material := result.SourceEvidence
		// Frozen late emissions bypass admitSlot/Record. This deliberately
		// blocked source therefore contributes neither raw body nor metadata.
		if material == nil || len(material.Raw) != 2 || material.Truncated || material.Dropped != 0 {
			t.Fatalf("round %d retained material outside its observation cutoff: %+v", round, material)
		}
		seen := make(map[string]bool)
		for _, raw := range material.Raw {
			if raw.Stage != "response" || raw.Method != methods.MethodChainID || raw.Source == last.Source || string(raw.Value) != fmt.Sprintf(`"0x%x"`, round+1) || raw.Error != "" || raw.Truncated || seen[raw.Source.ID] {
				t.Fatalf("round %d retained stale or unobserved material: %+v", round, raw)
			}
			seen[raw.Source.ID] = true
		}
		for _, supporter := range d.Support {
			if !seen[supporter.ID] {
				t.Fatalf("supporter missing from material: %+v", supporter)
			}
		}
		for i, snapshot := range client.Sources() {
			if calls[i].Load() != int32(round+1) || snapshot.Health.Failures != 0 || i == 2 && snapshot.Health.Successes != 0 {
				t.Fatalf("source %d retried or penalized cleanup: calls=%d health=%+v", i, calls[i].Load(), snapshot.Health)
			}
		}
		// Both the direct result and every capture read own their bytes.
		direct.SourceEvidence.Raw[0].Value[0] = 'X'
		material.Raw[1].Value[0] = 'Y'
		fresh, _, _ := capture.Result()
		for _, raw := range fresh.SourceEvidence.Raw {
			if string(raw.Value) != fmt.Sprintf(`"0x%x"`, round+1) {
				t.Fatalf("round %d capture shares mutable storage: %+v", round, fresh.SourceEvidence)
			}
		}
		if round == 0 {
			firstCapture, firstSnapshot = capture, fresh
		} else {
			old, _, oldErr := firstCapture.Result()
			if oldErr != nil || !reflect.DeepEqual(old, firstSnapshot) {
				t.Fatalf("second invocation rewrote first capture: %+v / %+v / %v", old, firstSnapshot, oldErr)
			}
		}
	}
}
