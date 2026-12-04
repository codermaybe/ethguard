package client

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/codermaybe/ethguard/internal/rpccall/methods"
	"github.com/codermaybe/ethguard/internal/runtime"
	"github.com/codermaybe/ethguard/observe"
	"github.com/codermaybe/ethguard/rpc"
)

func TestEntryReadsMemoryGenericHTTPKeepsMethodGuaranteesAndCapture(t *testing.T) {
	for _, scenario := range []string{"forwarded", "pending", "median"} {
		t.Run(scenario, func(t *testing.T) {
			count := 3
			if scenario == "forwarded" {
				count = 1
			}
			nodes := clientRawNodes(t, count)
			method, params := methods.MethodGasPrice, []any(nil)
			if scenario == "pending" {
				method, params = methods.MethodGetBalance, []any{"0x" + strings.Repeat("0", 40), "pending"}
			}
			for i, node := range nodes {
				node.ReturnRaw(method, json.RawMessage(fmt.Sprintf(`"0x%x"`, i+1)))
			}
			ordinary := clientRawOpen(t, nodes, nil, nil)
			want, err := ordinary.Call(t.Context(), method, params...)
			if err != nil || want.Decision == nil {
				t.Fatalf("ordinary fixture: %+v / %v", want, err)
			}
			before := make([]int, count)
			for i, node := range nodes {
				before[i] = len(node.Calls())
			}
			policy, _ := clientRawMemoryPolicy(t, count, 1, false)
			c := clientRawOpen(t, nodes, policy, nil)
			ctx, capture := evidenceContext(t, t.Context())
			got, err := c.Call(ctx, method, params...)
			if err != nil || got.Err != err || got.Decision == nil || got.Decision.Status != want.Decision.Status || string(got.Decision.Value) != string(want.Decision.Value) || !reflect.DeepEqual(got.Decision.Adjudication, want.Decision.Adjudication) || got.SourceEvidence == nil || len(got.SourceEvidence.Raw) == 0 {
				t.Fatalf("generic root changed %s method contract: got=%+v want=%+v err=%v", scenario, got.Decision, want.Decision, err)
			}
			if got.Decision.Status == rpc.Corroborated || !reflect.DeepEqual(evidenceCapture(t, capture), got) {
				t.Fatal("generic entry silently applied typed strict safety or lost capture")
			}
			business := 0
			for i, node := range nodes {
				attempts := 0
				for _, call := range node.Calls()[before[i]:] {
					if call.Method == method {
						attempts++
					}
				}
				if attempts > 1 || scenario != "pending" && attempts != 1 {
					t.Fatalf("source %d business requests=%d", i, attempts)
				}
				business += attempts
			}
			if business == 0 {
				t.Fatal("generic contract comparison did not dispatch business requests")
			}
			if scenario == "median" {
				if value, result, err := c.SuggestGasPrice(t.Context()); err != nil || value == nil || value.Int64() != 2 || result.Decision == nil || result.Decision.Status != got.Decision.Status {
					t.Fatalf("typed median exemption changed: %+v / %v", result, err)
				}
			}
			assertEvidenceIdle(t, c)
		})
	}
}

func TestEntryReadsMemoryGenericAndAnchorUseFullDiagnosticsAndEvidence(t *testing.T) {
	nodes, hash := fullDiagnosticsNodes(t, true)
	policy, _ := clientFullPolicy(t, 1, 1)
	c := fullDiagnosticsClient(t, nodes, policy, true, nil)
	ctx, capture := fullEvidenceContext(t, t.Context())
	result, err := c.Call(ctx, methods.MethodGetBlockByHash, string(hash), false)
	if err != nil || result.Decision == nil || result.Decision.Status != rpc.Corroborated || result.Decision.Extensions == nil || len(result.Decision.Extensions.Fields) == 0 || result.Decision.Diagnostics == nil || result.SourceEvidence == nil || !reflect.DeepEqual(evidenceCapture(t, capture), result) {
		t.Fatalf("generic full mode/capture missing: %+v / %v", result, err)
	}
	ctx, capture = fullEvidenceContext(t, t.Context())
	gotHash, result, err := c.AnchorBlockHashForTag(ctx, "SAFE")
	if err != nil || gotHash != string(hash) || result.Decision == nil || result.Decision.Reference == nil || result.Decision.Reference.Tag != "safe" || result.SourceEvidence == nil || len(result.SourceEvidence.Raw) == 0 || !reflect.DeepEqual(evidenceCapture(t, capture), result) {
		t.Fatalf("bounded standalone anchor/capture missing: %+v / %v", result, err)
	}
	result.Decision.Reference.Support[0].Name = "mutated"
	if evidenceCapture(t, capture).Decision.Reference.Support[0].Name == "mutated" {
		t.Fatal("anchor delivery shared reference backing")
	}
	assertEvidenceIdle(t, c)
}

func TestEntryReadsMemoryPreAdmissionAndInvalidTextKeepFixedFacts(t *testing.T) {
	for _, entry := range []string{"generic", "anchor"} {
		t.Run(entry, func(t *testing.T) {
			nodes := clientRawNodes(t, 3)
			policy, _ := clientRawMemoryPolicy(t, 3, 1, false)
			target := &policy.Dynamic
			if entry == "anchor" {
				target = &policy.Small
			}
			target.FixedBytes = 10 << 20
			amount := target.FixedBytes + 3*target.PerMemberBytes
			policy.CapacityBytes = policy.BaselineBytes + policy.EvidenceBytes + amount - 1
			c := clientRawOpen(t, nodes, policy, nil)
			ctx, capture := evidenceContext(t, t.Context())
			param := &nativeMemoryMarshaler{value: `{}`}
			var result CallResult
			var err error
			if entry == "anchor" {
				_, result, err = c.AnchorBlockHash(ctx)
			} else {
				result, err = c.Call(ctx, methods.MethodCreateAccessList, param)
			}
			if !errors.Is(err, rpc.ErrMemoryBudget) || result.Decision == nil || result.Decision.Adjudication.Basis != 3 || result.Decision.Adjudication.Required != 2 || result.Decision.Adjudication.Reason != rpc.ReasonResourceLimit || result.Decision.Reference != nil || result.Decision.Prepared != nil || result.SourceEvidence != nil || param.calls.Load() != 0 || c.runtime.CallMemoryUsage().PeakReservedBytes != 0 {
				t.Fatalf("root admission lost fixed facts: %+v / %v", result, err)
			}
			if !reflect.DeepEqual(evidenceCapture(t, capture), result) {
				t.Fatal("entry rejection capture differs")
			}
			for _, node := range nodes {
				if len(node.Calls()) != 0 {
					t.Fatal("impossible root performed identity/reference/business")
				}
			}
			assertEvidenceIdle(t, c)
		})
	}
	for _, text := range []string{"unknown_read", rpc.WriteMethodEthSendRawTransaction, strings.Repeat("x", 1<<20)} {
		nodes := clientRawNodes(t, 1)
		policy, _ := clientRawMemoryPolicy(t, 1, 1, false)
		c := clientRawOpen(t, nodes, policy, nil)
		param := new(sampleChangingParam)
		result, err := c.Call(t.Context(), text, param)
		if !errors.Is(err, rpc.ErrInvalidRequest) || result.Decision == nil || len(err.Error()) > 256 || param.calls.Load() != 0 || len(nodes[0].Calls()) != 0 || c.runtime.CallMemoryUsage().PeakReservedBytes != 0 {
			t.Fatalf("invalid generic method reached input or network: %+v / %v", result, err)
		}
		if _, result, err := c.AnchorBlockHashForTag(t.Context(), strings.Repeat("UPPER", 1000)); !errors.Is(err, rpc.ErrInvalidRequest) || result.Decision == nil || len(err.Error()) > 256 || len(nodes[0].Calls()) != 0 {
			t.Fatalf("long anchor tag formatted arbitrary input: %+v / %v", result, err)
		}
		assertEvidenceIdle(t, c)
	}
}

func TestEntryReadsMemoryAnchorFailurePreservesPartialReference(t *testing.T) {
	nodes := clientRawNodes(t, 1)
	head, _ := nativeMemoryHeader(t)
	nodes[0].ReturnRaw(methods.MethodGetBlockByNumber, head)
	policy, _ := clientRawMemoryPolicy(t, 1, 1, false)
	c := clientRawOpen(t, nodes, policy, nil)
	ctx, capture := evidenceContext(t, t.Context())
	hash, result, err := c.AnchorBlockHashForTag(ctx, "finalized")
	if hash != "" || !errors.Is(err, rpc.ErrGuaranteeNotMet) || result.Decision == nil || result.Decision.Status != rpc.Unknown || result.Decision.Reference == nil || result.Decision.Reference.Status != rpc.Forwarded || result.Decision.Reference.Tag != "finalized" || result.Decision.Reference.Adjudication.Basis != 1 || len(result.Decision.Reference.Support) != 1 || !reflect.DeepEqual(evidenceCapture(t, capture), result) {
		t.Fatalf("standalone failure lost partial reference/guarantee: %+v / %v", result, err)
	}
	assertEvidenceIdle(t, c)
}

func TestEntryReadsMemoryExactCapacityRunsCompleteRoot(t *testing.T) {
	for _, entry := range []string{"generic", "anchor"} {
		t.Run(entry, func(t *testing.T) {
			nodes := clientRawNodes(t, 3)
			head, hash := nativeMemoryHeader(t)
			for _, node := range nodes {
				node.ReturnRaw(methods.MethodGetBlockByNumber, head)
				node.ReturnRaw(methods.MethodGetBlockByHash, head)
				node.ReturnRaw(methods.MethodGetCode, json.RawMessage(`"0x0102"`))
			}
			policy, _ := clientRawMemoryPolicy(t, 3, 1, false)
			target := &policy.Dynamic
			if entry == "anchor" {
				target = &policy.Small
			}
			target.FixedBytes = 10 << 20
			amount := target.FixedBytes + 3*target.PerMemberBytes
			policy.CapacityBytes = policy.BaselineBytes + policy.EvidenceBytes + amount
			c := clientRawOpen(t, nodes, policy, nil)
			ctx, capture := evidenceContext(t, t.Context())
			var result CallResult
			var err error
			method := methods.MethodGetCode
			if entry == "anchor" {
				var gotHash string
				gotHash, result, err = c.AnchorBlockHashForTag(ctx, "safe")
				if gotHash != string(hash) {
					t.Fatalf("exact anchor hash=%q", gotHash)
				}
				method = methods.MethodGetBlockByNumber
			} else {
				result, err = c.Call(ctx, method, "0x"+strings.Repeat("0", 40), map[string]any{"blockHash": string(hash), "requireCanonical": false})
			}
			if err != nil || result.Decision == nil || result.Decision.Status != rpc.Corroborated || result.SourceEvidence == nil || !reflect.DeepEqual(evidenceCapture(t, capture), result) || c.runtime.CallMemoryUsage().PeakReservedBytes != amount {
				t.Fatalf("exact root did not retain complete admission/delivery: %+v / %v", result, err)
			}
			for i, node := range nodes {
				requests := 0
				for _, call := range node.Calls() {
					if call.Method == method {
						requests++
					}
				}
				if requests == 0 {
					t.Fatalf("source %d received no %s request", i, method)
				}
			}
			assertEvidenceIdle(t, c)
		})
	}
}

func TestEntryReadsMemoryBlockedRecorderKeepsCompleteRootUntilFinalCommit(t *testing.T) {
	for _, entry := range []string{"generic", "anchor"} {
		t.Run(entry, func(t *testing.T) {
			nodes := clientRawNodes(t, 3)
			head, _ := nativeMemoryHeader(t)
			for _, node := range nodes {
				node.ReturnRaw(methods.MethodGetBlockByNumber, head)
			}
			policy, _ := clientRawMemoryPolicy(t, 3, 2, false)
			entered, proceed := make(chan struct{}, 1), make(chan struct{})
			unblock := sync.OnceFunc(func() { close(proceed) })
			defer unblock()
			recorder := memoryRecorder(func(event observe.DecisionEvent) {
				if entry == "anchor" && event.Method != "anchor" || entry == "generic" && event.Method != methods.MethodChainID {
					return
				}
				entered <- struct{}{}
				<-proceed
			})
			c := clientRawOpen(t, nodes, policy, recorder)
			ctx, capture := evidenceContext(t, t.Context())
			type completed struct {
				hash   string
				result CallResult
				err    error
			}
			done := make(chan completed, 1)
			go func() {
				if entry == "anchor" {
					hash, result, err := c.AnchorBlockHashForTag(ctx, "safe")
					done <- completed{hash, result, err}
				} else {
					result, err := c.Call(ctx, methods.MethodChainID)
					done <- completed{"", result, err}
				}
			}()
			memoryReceive(t, entered)
			holder, _, err := c.runtime.BeginCall(t.Context(), runtime.CallEntryNativeRead, methods.MethodChainID)
			if err != nil {
				t.Fatal(err)
			}
			defer holder.Release()
			release, err := holder.AcquireProcessing(t.Context())
			if err != nil {
				t.Fatal("Recorder held D")
			}
			release()
			holder.Release()
			closed := make(chan struct{})
			go func() { c.Close(); close(closed) }()
			memoryReceive(t, closed)
			if usage := c.runtime.CallMemoryUsage(); usage.ReservedBytes == 0 || usage.EvidenceReservedBytes == 0 || usage.Entries != 1 || len(done) != 0 {
				t.Fatalf("Close refunded blocked %s root: %+v", entry, usage)
			}
			unblock()
			got := memoryReceive(t, done)
			if got.hash != "" || !errors.Is(got.err, ErrPoolClosed) || got.result.Decision == nil || got.result.Decision.Status != rpc.Unknown || got.result.Decision.Value != nil || !reflect.DeepEqual(evidenceCapture(t, capture), got.result) {
				t.Fatalf("final commit published success after Close: %+v / %v", got.result, got.err)
			}
			if entry == "anchor" && got.result.Decision.Reference == nil || entry == "generic" && len(got.result.Decision.Sources) != 3 {
				t.Fatal("final cancellation erased formed facts")
			}
			assertEvidenceIdle(t, c)
		})
	}
}

func TestEntryReadsMemoryGenericMarshalerRunsOnceAndOutsideD(t *testing.T) {
	nodes := clientRawNodes(t, 1)
	nodes[0].ReturnRaw(methods.MethodCreateAccessList, json.RawMessage(`{"accessList":[],"gasUsed":"0x1"}`))
	policy, _ := clientRawMemoryPolicy(t, 1, 2, false)
	c := clientRawOpen(t, nodes, policy, nil)
	called := 0
	param := rawMemoryCallbackParam{callback: func() ([]byte, error) {
		called++
		if _, _, err := c.ChainID(t.Context()); err != nil {
			t.Errorf("nested root could not acquire D outside generic marshaler: %v", err)
		}
		return []byte(`{}`), nil
	}}
	result, err := c.Call(t.Context(), methods.MethodCreateAccessList, param, "pending")
	if err != nil || called != 1 || result.Decision == nil || result.Decision.Status != rpc.Forwarded {
		t.Fatalf("generic marshaler or nonstrict contract changed: %+v / %v calls=%d", result, err, called)
	}
	assertEvidenceIdle(t, c)
}
