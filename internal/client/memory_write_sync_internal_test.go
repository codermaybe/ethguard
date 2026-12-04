package client

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"sync/atomic"
	"testing"
	"time"

	"github.com/codermaybe/ethguard/ethapi"
	"github.com/codermaybe/ethguard/internal/rpccall/methods"
	"github.com/codermaybe/ethguard/internal/rpccall/sourcecapture"
	"github.com/codermaybe/ethguard/internal/runtime"
	"github.com/codermaybe/ethguard/internal/sources/transport"
	"github.com/codermaybe/ethguard/observe"
	"github.com/codermaybe/ethguard/rpc"
	"github.com/codermaybe/ethguard/rpctest"
)

// These are explicit experimental test declarations, with no field aggregation.
// Production derives both amounts from the registered complete plans.
func clientSyncMemoryPolicy(t *testing.T, members int, duplex bool) (*runtime.CallMemoryPolicy, uint64, uint64) {
	t.Helper()
	policy, writeAmount := clientRawMemoryPolicy(t, members, 1, duplex)
	policy.MaxCalls, policy.MaxWaiters, policy.MaxResidents = 1, 1, members+1
	policy.Dynamic.Limits.ResponseLimit = 4096
	receiptAmount := policy.Dynamic.FixedBytes + uint64(members)*policy.Dynamic.PerMemberBytes
	maximum := max(writeAmount, receiptAmount)
	retained := 3*writeAmount + 10*receiptAmount + 64<<10
	policy.CapacityBytes = policy.BaselineBytes + policy.EvidenceBytes + uint64(members)*policy.Duplex.ResidentBytes + retained + maximum
	return policy, maximum, retained
}

func clientSyncScript(t *testing.T, nodes []*rpctest.Node, hash string, missing int) {
	t.Helper()
	header, blockHash := nativeMemoryHeader(t)
	receipt := nativeMemoryReceipt(t, ethapi.Hash(hash), blockHash)
	for _, node := range nodes {
		node.Return(methods.MethodSendRawTransaction, hash)
		node.ReturnRaw(methods.MethodGetBlockByNumber, header)
		node.ReturnRaw(methods.MethodGetBlockByHash, header)
		var attempts atomic.Int32
		node.Handle(methods.MethodGetTransactionReceipt, func(rpctest.Call) (any, error) {
			if attempts.Add(1) <= int32(missing) {
				return nil, nil
			}
			return receipt, nil
		})
	}
}

type syncMemoryResult struct {
	receipt *ethapi.Receipt
	result  CallResult
	err     error
}

func TestSyncMemoryHTTPMaxCallsOnePollsAndOwnsCopies(t *testing.T) {
	for _, typed := range []bool{false, true} {
		t.Run(fmt.Sprint(typed), func(t *testing.T) {
			raw, hash := clientWriteTransaction(t)
			nodes := clientRawNodes(t, 3)
			clientSyncScript(t, nodes, hash, 2)
			policy, maximum, _ := clientSyncMemoryPolicy(t, 3, false)
			c := clientRawOpen(t, nodes, policy, nil)
			ctx, capture := evidenceContext(t, t.Context())
			tx := &countingBinaryTransaction{raw: raw}
			var got syncMemoryResult
			if typed {
				got.receipt, got.result, got.err = c.SendTransactionSync(ctx, tx, nil)
			} else {
				got.receipt, got.result, got.err = c.SendRawTransactionSync(ctx, raw, nil)
			}
			if got.err != nil || got.receipt == nil || got.receipt.TransactionHash != ethapi.Hash(hash) || !got.result.IsWriteAccepted() || got.result.Decision != nil {
				t.Fatalf("single-entry Sync failed: %+v / %v", got.result, got.err)
			}
			wantEncodes := 0
			if typed {
				wantEncodes = 1
			}
			wait := got.result.ReceiptWait
			if tx.calls != wantEncodes || wait == nil || wait.LastAttempt == nil || wait.LastObservation == nil || wait.LastAttempt.Sequence != 3 || wait.LastObservation.Sequence != 3 || wait.LastAttempt.Decision.Adjudication.Basis != 3 || wait.LastAttempt.Decision.Adjudication.Required != 2 || got.result.WriteDecision.Adjudication.Basis != 3 || got.result.WriteDecision.Adjudication.Required != 2 {
				t.Fatalf("Sync changed independent round facts: %+v", wait)
			}
			if wait.LastAttempt == wait.LastObservation || wait.LastAttempt.Decision == wait.LastObservation.Decision || !reflect.DeepEqual(evidenceCapture(t, capture), got.result) || got.result.SourceEvidence == nil || c.runtime.CallMemoryUsage().PeakReservedBytes != maximum {
				t.Fatal("delivery aliased, lost evidence or acquired another complete A")
			}
			value := wait.LastObservation.Decision.Value
			if len(value) == 0 {
				t.Fatal("successful receipt has no decision value")
			}
			before := value[0]
			wait.LastAttempt.Decision.Value[0] = '!'
			if value[0] != before || evidenceCapture(t, capture).ReceiptWait.LastAttempt.Decision.Value[0] != before || got.receipt.TransactionHash != ethapi.Hash(hash) {
				t.Fatal("receipt positions, capture or typed value share mutable backing")
			}
			for _, node := range nodes {
				if fullDiagnosticsBusinessCount(node, methods.MethodSendRawTransaction) != 1 || fullDiagnosticsBusinessCount(node, methods.MethodGetTransactionReceipt) != 3 {
					t.Fatal("Sync rebroadcast or mixed receipt generations")
				}
			}
			assertEvidenceIdle(t, c)
			if usage := c.runtime.CallMemoryUsage(); usage.Residents != 0 || usage.TotalReservedBytes != policy.BaselineBytes+policy.EvidenceBytes {
				t.Fatalf("completed Sync retained session R: %+v", usage)
			}
		})
	}
}

func TestSyncMemoryPreflightRejectsBeforeEncodingOrNetwork(t *testing.T) {
	for _, reason := range []string{"capacity", "residents", "receipt bytes", "receipt items", "receipt dependencies", "write minimum"} {
		t.Run(reason, func(t *testing.T) {
			nodes := clientRawNodes(t, 3)
			policy, _, _ := clientSyncMemoryPolicy(t, 3, false)
			switch reason {
			case "capacity":
				policy.CapacityBytes--
			case "residents":
				policy.MaxResidents = 0
			case "receipt bytes":
				policy.Dynamic.Limits.Request.MaxBytes = 70
			case "receipt items":
				policy.Dynamic.Limits.Request.MaxItems = 0
			case "receipt dependencies":
				policy.Dynamic.Limits.Request.MaxDependencies = 0
			case "write minimum":
				policy.Heavy.FixedBytes, policy.Heavy.PerMemberBytes = 1, 1
			}
			c := clientRawOpen(t, nodes, policy, nil)
			ctx, capture := evidenceContext(t, t.Context())
			tx := &countingBinaryTransaction{raw: []byte{1}}
			receipt, result, err := c.SendTransactionSync(ctx, tx, nil)
			if receipt != nil || !errors.Is(err, rpc.ErrMemoryBudget) || tx.calls != 0 || result.WriteDecision == nil || result.WriteDecision.Status != rpc.WriteUnknown || result.WriteDecision.Hash != "" || result.WriteDecision.SubmittedHash != "" || result.WriteDecision.Adjudication.Basis != 3 || result.WriteDecision.Adjudication.Required != 2 || result.WriteDecision.Adjudication.Reason != rpc.ReasonResourceLimit || result.ReceiptWait != nil || !reflect.DeepEqual(evidenceCapture(t, capture), result) {
				t.Fatalf("preflight %s caused work or lost rejection: %+v / %v", reason, result, err)
			}
			for _, node := range nodes {
				if len(node.Calls()) != 0 {
					t.Fatal("preflight contacted identity or business")
				}
			}
			assertEvidenceIdle(t, c)
			if c.runtime.CallMemoryUsage().Residents != 0 {
				t.Fatal("failed initial probe retained R")
			}
		})
	}
}

func TestSyncMemoryBetweenRoundsKeepsRootAndEvidence(t *testing.T) {
	raw, hash := clientWriteTransaction(t)
	nodes := clientRawNodes(t, 1)
	clientSyncScript(t, nodes, hash, 1)
	policy, maximum, retained := clientSyncMemoryPolicy(t, 1, false)
	policy.MaxCalls = 2
	c := clientRawOpen(t, nodes, policy, nil)
	ctx, capture := evidenceContext(t, t.Context())
	done := make(chan syncMemoryResult, 1)
	go func() {
		receipt, result, err := c.SendRawTransactionSync(ctx, raw, nil)
		done <- syncMemoryResult{receipt, result, err}
	}()
	waitMemoryState(t, c, func(u runtime.CallMemoryUsage) bool {
		return u.ReservedBytes == 0 && u.Entries == 1 && fullDiagnosticsBusinessCount(nodes[0], methods.MethodGetTransactionReceipt) == 1
	})
	if usage := c.runtime.CallMemoryUsage(); usage.ResidentReservedBytes != retained || usage.EvidenceReservedBytes != policy.EvidenceBytes || usage.Residents != 1 {
		t.Fatalf("poll interval refunded R/E: %+v", usage)
	}
	// Another root consumes real work while the original entry and R remain.
	value, _, err := c.ChainID(t.Context())
	if err != nil || value == nil || value.Uint64() != 1 {
		t.Fatalf("idle Sync prevented another root from progressing: %v", err)
	}
	got := memoryReceive(t, done)
	if got.err != nil || got.receipt == nil || !reflect.DeepEqual(evidenceCapture(t, capture), got.result) || c.runtime.CallMemoryUsage().PeakReservedBytes != maximum {
		t.Fatalf("resumed Sync changed owner: %+v / %v", got.result, got.err)
	}
	assertEvidenceIdle(t, c)
}

func TestSyncMemoryThirdRoundAdmissionPreservesSecondObservation(t *testing.T) {
	raw, hash := clientWriteTransaction(t)
	nodes := clientRawNodes(t, 3)
	clientSyncScript(t, nodes, hash, 0)
	_, blockHash := nativeMemoryHeader(t)
	reply := nativeMemoryReceipt(t, ethapi.Hash(hash), blockHash)
	for i, node := range nodes {
		var attempts atomic.Int32
		node.Handle(methods.MethodGetTransactionReceipt, func(rpctest.Call) (any, error) {
			if attempts.Add(1) == 1 {
				return nil, nil
			}
			if i == 0 {
				return reply, nil
			}
			return nil, rpctest.RPCError(-32601, "receipt unavailable")
		})
	}
	policy, _, _ := clientSyncMemoryPolicy(t, 3, false)
	policy.MaxCalls, policy.MaxWaiters, policy.WaitTimeout = 2, 2, 500*time.Millisecond
	var c *Client
	var holder *runtime.CallReservation
	var recorded atomic.Int32
	admitted := make(chan error, 1)
	c = clientRawOpen(t, nodes, policy, memoryRecorder(func(event observe.DecisionEvent) {
		if event.Method != methods.MethodGetTransactionReceipt || recorded.Add(1) != 2 {
			return
		}
		go func() { _, err := holder.AwaitAdmission(t.Context()); admitted <- err }()
		waitMemoryState(t, c, func(u runtime.CallMemoryUsage) bool { return u.Waiters == 1 })
	}))
	var err error
	holder, _, err = c.runtime.BeginCallEntry(t.Context(), runtime.CallEntryRawSample, "debug_sync_holder")
	if err != nil {
		t.Fatal(err)
	}
	defer holder.Release()
	ctx, capture := evidenceContext(t, t.Context())
	receipt, result, err := c.SendRawTransactionSync(ctx, raw, nil)
	if holderErr := memoryReceive(t, admitted); holderErr != nil {
		t.Fatal(holderErr)
	}
	wait := result.ReceiptWait
	if receipt != nil || !errors.Is(err, rpc.ErrMemoryBudget) || !result.IsWriteAccepted() || wait == nil || wait.LastAttempt == nil || wait.LastObservation == nil || wait.LastAttempt.Sequence != 3 || wait.LastObservation.Sequence != 2 || wait.LastAttempt.Decision.Adjudication.Reason != rpc.ReasonResourceLimit || !errors.Is(wait.LastObservation.Err, rpc.ErrInsufficientSupport) || wait.LastObservation.Decision.Adjudication.Reason != rpc.ReasonInsufficientSupport || len(wait.LastObservation.Decision.Support) != 1 || !reflect.DeepEqual(evidenceCapture(t, capture), result) {
		t.Fatalf("failed third admission erased independent facts: %+v / %v", result, err)
	}
	for _, node := range nodes {
		if fullDiagnosticsBusinessCount(node, methods.MethodSendRawTransaction) != 1 || fullDiagnosticsBusinessCount(node, methods.MethodGetTransactionReceipt) != 2 {
			t.Fatal("failed third admission reached the network")
		}
	}
	holder.Release()
	assertEvidenceIdle(t, c)
}

func TestSyncMemoryTimeoutOrderAndReceiptDeadline(t *testing.T) {
	for _, controlled := range []bool{false, true} {
		t.Run(fmt.Sprintf("negative/%v", controlled), func(t *testing.T) {
			raw, _ := clientWriteTransaction(t)
			nodes := clientRawNodes(t, 1)
			var policy *runtime.CallMemoryPolicy
			if controlled {
				policy, _, _ = clientSyncMemoryPolicy(t, 1, false)
			}
			c := clientRawOpen(t, nodes, policy, nil)
			tx := &countingBinaryTransaction{raw: raw}
			negative := -time.Second
			receipt, _, err := c.SendTransactionSync(t.Context(), tx, &negative)
			wantEncodes := 1
			if controlled {
				wantEncodes = 0
			}
			if receipt != nil || !errors.Is(err, rpc.ErrInvalidRequest) || tx.calls != wantEncodes || len(nodes[0].Calls()) != 0 {
				t.Fatalf("negative timeout changed encoding order: encodes=%d err=%v", tx.calls, err)
			}
			assertEvidenceIdle(t, c)
		})
	}
	for _, mode := range []string{"nil", "zero", "positive", "outer deadline", "starts after broadcast"} {
		t.Run(mode, func(t *testing.T) {
			raw, hash := clientWriteTransaction(t)
			nodes := clientRawNodes(t, 1)
			clientSyncScript(t, nodes, hash, 0)
			policy, _, _ := clientSyncMemoryPolicy(t, 1, false)
			c := clientRawOpen(t, nodes, policy, nil)
			value := time.Duration(0)
			var timeout *time.Duration
			if mode != "nil" {
				timeout = &value
			}
			ctx := t.Context()
			if mode == "outer deadline" {
				var cancel context.CancelFunc
				ctx, cancel = context.WithTimeout(ctx, 80*time.Millisecond)
				defer cancel()
				value = time.Hour
			} else if mode == "positive" {
				value = 40 * time.Millisecond
			}
			if mode == "positive" || mode == "outer deadline" {
				nodes[0].Handle(methods.MethodGetTransactionReceipt, func(call rpctest.Call) (any, error) {
					<-call.Context.Done()
					return nil, call.Context.Err()
				})
			}
			if mode == "starts after broadcast" {
				value = 200 * time.Millisecond
				nodes[0].Handle(methods.MethodSendRawTransaction, rpctest.After(250*time.Millisecond, rpctest.Value(hash)))
			}
			ctx, capture := WithResult(ctx)
			receipt, result, err := c.SendRawTransactionSync(ctx, raw, timeout)
			if mode == "positive" || mode == "outer deadline" {
				if receipt != nil || !errors.Is(err, context.DeadlineExceeded) || result.ReceiptWait == nil || result.ReceiptWait.LastAttempt == nil {
					t.Fatalf("deadline changed receipt delivery: %+v / %v", result, err)
				}
			} else if err != nil || receipt == nil {
				t.Fatalf("valid/default receipt timeout failed: %+v / %v", result, err)
			}
			if result.WriteDecision == nil || result.WriteDecision.Status != rpc.WriteAccepted || fullDiagnosticsBusinessCount(nodes[0], methods.MethodSendRawTransaction) != 1 || !reflect.DeepEqual(evidenceCapture(t, capture), result) {
				t.Fatal("timeout erased accepted propagation facts")
			}
			assertEvidenceIdle(t, c)
		})
	}
}

func TestSyncMemoryEvidenceGrantSurvivesRounds(t *testing.T) {
	for _, mode := range []string{"off", "funded", "zero", "full"} {
		t.Run(mode, func(t *testing.T) {
			raw, hash := clientWriteTransaction(t)
			nodes := clientRawNodes(t, 1)
			clientSyncScript(t, nodes, hash, 1)
			policy, _, retained := clientSyncMemoryPolicy(t, 1, false)
			if mode == "zero" {
				policy.CapacityBytes -= policy.EvidenceBytes
				policy.EvidenceBytes = 0
			}
			if mode == "full" {
				policy.MaxCalls = 2
				policy.CapacityBytes += policy.Small.FixedBytes + policy.Small.PerMemberBytes
			}
			c := clientRawOpen(t, nodes, policy, nil)
			var holder *runtime.CallReservation
			if mode == "full" {
				var err error
				holder, _, err = c.runtime.BeginCall(t.Context(), runtime.CallEntryNativeRead, methods.MethodChainID)
				if err != nil {
					t.Fatal(err)
				}
				defer holder.Release()
				if _, err := holder.PrepareEvidence(t.Context(), sourcecapture.Config{BudgetBytes: clientEvidenceLimit}); err != nil {
					t.Fatal(err)
				}
			}
			ctx, capture := WithResult(t.Context())
			if mode != "off" {
				var err error
				ctx, err = WithSourceEvidence(ctx, clientEvidenceLimit)
				if err != nil {
					t.Fatal(err)
				}
			}
			done := make(chan syncMemoryResult, 1)
			go func() {
				receipt, result, err := c.SendRawTransactionSync(ctx, raw, nil)
				done <- syncMemoryResult{receipt, result, err}
			}()
			wantA := uint64(0)
			if holder != nil {
				wantA = policy.Small.FixedBytes + policy.Small.PerMemberBytes
			}
			waitMemoryState(t, c, func(u runtime.CallMemoryUsage) bool {
				return u.ReservedBytes == wantA && u.ResidentReservedBytes == retained && fullDiagnosticsBusinessCount(nodes[0], methods.MethodGetTransactionReceipt) == 1
			})
			wantE := uint64(0)
			if mode == "funded" || mode == "full" {
				wantE = policy.EvidenceBytes
			}
			if usage := c.runtime.CallMemoryUsage(); usage.EvidenceReservedBytes != wantE {
				t.Fatalf("round boundary changed the root E grant: %+v", usage)
			}
			got := memoryReceive(t, done)
			if got.err != nil || got.receipt == nil || !reflect.DeepEqual(evidenceCapture(t, capture), got.result) {
				t.Fatalf("optional E changed business: %+v / %v", got.result, got.err)
			}
			material := got.result.SourceEvidence
			switch mode {
			case "off":
				if material != nil {
					t.Fatal("WithResult alone created optional evidence")
				}
			case "funded":
				if material == nil || material.Bytes == 0 || len(material.Raw) < 2 {
					t.Fatal("root grant did not retain multi-round evidence")
				}
			default:
				if material == nil || material.Limit != clientEvidenceLimit || material.Bytes != 0 || len(material.Raw)+len(material.Fields) != 0 || !material.Truncated || material.Dropped == 0 {
					t.Fatalf("unfunded E contract: %+v", material)
				}
			}
			if holder != nil && c.runtime.CallMemoryUsage().EvidenceReservedBytes != policy.EvidenceBytes {
				t.Fatal("Sync refunded the unrelated E owner")
			}
			holder.Release()
			assertEvidenceIdle(t, c)
		})
	}
}

func TestSyncMemoryDuplexReceiptCapsAndResidentRetirement(t *testing.T) {
	for _, kind := range []string{"wss", "ipc"} {
		for _, mode := range []string{"success", "business cap", "dependency cap"} {
			t.Run(kind+"/"+mode, func(t *testing.T) {
				raw, hash := clientWriteTransaction(t)
				header, blockHash := nativeMemoryHeader(t)
				reply := nativeMemoryReceipt(t, ethapi.Hash(hash), blockHash)
				var broadcasts, receipts, references, inclusions atomic.Int32
				endpoint, peer := clientHeadMemoryPeer(t, kind, header, func(method string, params []json.RawMessage) (json.RawMessage, error) {
					switch method {
					case methods.MethodSendRawTransaction:
						broadcasts.Add(1)
						return json.RawMessage(`"` + hash + `"`), nil
					case methods.MethodGetTransactionReceipt:
						receipts.Add(1)
						return reply, nil
					case methods.MethodGetBlockByNumber:
						if len(params) != 2 {
							return nil, fmt.Errorf("unexpected block parameters: %s", params)
						}
						switch string(params[0]) {
						case `"latest"`:
							references.Add(1)
						case `"0x10"`:
							inclusions.Add(1)
						default:
							return nil, fmt.Errorf("unexpected block reference: %s", params[0])
						}
						return header, nil
					case methods.MethodGetBlockByHash:
						return header, nil
					default:
						return nil, fmt.Errorf("unexpected Sync method %s", method)
					}
				})
				policy, _, _ := clientSyncMemoryPolicy(t, 1, true)
				if mode == "business cap" {
					policy.Dynamic.Limits.ResponseLimit = 64
				}
				if mode == "dependency cap" {
					policy.Dynamic.Limits.DependencyResponseLimit = 64
				}
				c, err := openWithCallMemory(Config{ChainID: 1, Endpoints: []string{endpoint}}, policy)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(c.Close)
				ctx, capture := evidenceContext(t, t.Context())
				receipt, result, err := c.SendRawTransactionSync(ctx, raw, nil)
				if result.WriteDecision == nil || result.WriteDecision.Status != rpc.WriteAccepted || broadcasts.Load() != 1 || receipts.Load() != 1 || peer.connections.Load() != 1 || result.ReceiptWait == nil || result.ReceiptWait.LastAttempt == nil || !reflect.DeepEqual(evidenceCapture(t, capture), result) {
					t.Fatalf("duplex Sync changed write/session facts: %+v / %v", result, err)
				}
				if mode == "success" {
					// Receipt inclusion uses this source's canonical header at
					// its reported height, separate from the latest reference.
					if err != nil || receipt == nil || receipt.TransactionHash != ethapi.Hash(hash) || references.Load() != 1 || inclusions.Load() != 1 || peer.blocks.Load() != 0 {
						t.Fatalf("duplex receipt success: %+v / %v; references=%d inclusions=%d hash reads=%d", receipt, err, references.Load(), inclusions.Load(), peer.blocks.Load())
					}
				} else {
					var limit *transport.BodyLimitError
					if receipt != nil || !errors.Is(err, rpc.ErrMemoryBudget) || !errors.As(err, &limit) || limit.Source != transport.LocalMethodCap || limit.Limit != 64 || result.ReceiptWait.LastAttempt.Decision.Adjudication.Reason != rpc.ReasonResourceLimit || c.Sources()[0].Health.Failures != 0 {
						t.Fatalf("duplex cap lost local cause or punished source: %+v / %v", result, err)
					}
				}
				assertEvidenceIdle(t, c)
				if usage := c.runtime.CallMemoryUsage(); usage.Residents != 1 || usage.ResidentReservedBytes != policy.Duplex.ResidentBytes {
					t.Fatalf("Sync refunded live shared connection or kept its own R: %+v", usage)
				}
				c.Close()
				waitMemoryState(t, c, func(u runtime.CallMemoryUsage) bool { return u.Residents == 0 })
				if usage := c.runtime.CallMemoryUsage(); usage.TotalReservedBytes != policy.BaselineBytes+policy.EvidenceBytes {
					t.Fatalf("actual connection retirement retained charge: %+v", usage)
				}
			})
		}
	}
}

func TestSyncMemoryHTTPReceiptCapsPreserveAcceptedBroadcast(t *testing.T) {
	for _, dependency := range []bool{false, true} {
		t.Run(fmt.Sprint(dependency), func(t *testing.T) {
			raw, hash := clientWriteTransaction(t)
			nodes := clientRawNodes(t, 3)
			clientSyncScript(t, nodes, hash, 0)
			policy, _, _ := clientSyncMemoryPolicy(t, 3, false)
			if dependency {
				policy.Dynamic.Limits.DependencyResponseLimit = 64
			} else {
				policy.Dynamic.Limits.ResponseLimit = 64
			}
			c := clientRawOpen(t, nodes, policy, nil)
			ctx, capture := evidenceContext(t, t.Context())
			receipt, result, err := c.SendRawTransactionSync(ctx, raw, nil)
			var body *transport.BodyLimitError
			if receipt != nil || !errors.Is(err, rpc.ErrMemoryBudget) || !errors.As(err, &body) || body.Source != transport.LocalMethodCap || body.Limit != 64 || !result.IsWriteAccepted() || result.ReceiptWait == nil || result.ReceiptWait.LastAttempt == nil || result.ReceiptWait.LastAttempt.Sequence != 1 || result.ReceiptWait.LastAttempt.Decision.Adjudication.Reason != rpc.ReasonResourceLimit || !reflect.DeepEqual(evidenceCapture(t, capture), result) {
				t.Fatalf("HTTP receipt cap changed broadcast facts: %+v / %v", result, err)
			}
			for i, node := range nodes {
				if fullDiagnosticsBusinessCount(node, methods.MethodSendRawTransaction) != 1 || fullDiagnosticsBusinessCount(node, methods.MethodGetTransactionReceipt) != 1 || c.Sources()[i].Health.Failures != 0 {
					t.Fatal("local receipt cap rebroadcast or punished a source")
				}
			}
			assertEvidenceIdle(t, c)
		})
	}
}

func TestSyncMemoryUserMarshalerAndRecorderCanClose(t *testing.T) {
	for _, from := range []string{"marshaler", "recorder"} {
		t.Run(from, func(t *testing.T) {
			raw, hash := clientWriteTransaction(t)
			nodes := clientRawNodes(t, 1)
			clientSyncScript(t, nodes, hash, 0)
			policy, maximum, retained := clientSyncMemoryPolicy(t, 1, false)
			policy.MaxCalls = 2
			holderAmount := policy.Small.FixedBytes + policy.Small.PerMemberBytes
			policy.CapacityBytes += holderAmount
			var c *Client
			var callbacks atomic.Int32
			checkClose := func() {
				callbacks.Add(1)
				// Both user hooks can borrow D through another live owner. If
				// Sync entered either hook holding its own slot this cannot finish.
				holder, _, err := c.runtime.BeginCall(t.Context(), runtime.CallEntryNativeRead, methods.MethodChainID)
				if err != nil {
					panic(err)
				}
				defer holder.Release()
				release, err := holder.AcquireProcessing(t.Context())
				if err != nil {
					panic(err)
				}
				defer release()
				c.Close()
				if usage := c.runtime.CallMemoryUsage(); usage.ReservedBytes != maximum+holderAmount || usage.ResidentReservedBytes != retained || usage.Entries != 2 {
					t.Errorf("synchronous Close refunded active callback: %+v", usage)
				}
			}
			c = clientRawOpen(t, nodes, policy, memoryRecorder(func(event observe.DecisionEvent) {
				if from == "recorder" && event.Method == methods.MethodGetTransactionReceipt {
					checkClose()
				}
			}))
			ctx, capture := evidenceContext(t, t.Context())
			tx := writeMemoryBinaryFunc(func() ([]byte, error) {
				if from == "marshaler" {
					checkClose()
				}
				return raw, nil
			})
			done := make(chan syncMemoryResult, 1)
			go func() {
				receipt, result, err := c.SendTransactionSync(ctx, tx, nil)
				done <- syncMemoryResult{receipt, result, err}
			}()
			got := memoryReceive(t, done)
			if got.receipt != nil || !errors.Is(got.err, ErrPoolClosed) || callbacks.Load() != 1 || !reflect.DeepEqual(evidenceCapture(t, capture), got.result) {
				t.Fatalf("callback Close failed: %+v / %v", got.result, got.err)
			}
			if from == "marshaler" {
				if len(nodes[0].Calls()) != 0 {
					t.Fatal("closed marshaler reached the network")
				}
			} else if got.result.WriteDecision == nil || got.result.WriteDecision.Status != rpc.WriteAccepted || got.result.ReceiptWait == nil || got.result.ReceiptWait.LastObservation == nil || got.result.ReceiptWait.LastObservation.Sequence != 1 {
				t.Fatal("recorder Close erased formed write/receipt facts")
			}
			assertEvidenceIdle(t, c)
			if c.runtime.CallMemoryUsage().Residents != 0 {
				t.Fatal("callback Close leaked session R")
			}
		})
	}
}

func TestSyncMemoryCancellationDuringRootDeliveryKeepsFactsAndCharges(t *testing.T) {
	for _, ownerFirst := range []bool{false, true} {
		t.Run(fmt.Sprint(ownerFirst), func(t *testing.T) {
			raw, hash := clientWriteTransaction(t)
			nodes := clientRawNodes(t, 1)
			clientSyncScript(t, nodes, hash, 0)
			policy, _, retained := clientSyncMemoryPolicy(t, 1, false)
			policy.MaxCalls = 2
			holderAmount := policy.Small.FixedBytes + policy.Small.PerMemberBytes
			policy.CapacityBytes += holderAmount
			c := clientRawOpen(t, nodes, policy, nil)
			holder, _, err := c.runtime.BeginCall(t.Context(), runtime.CallEntryNativeRead, methods.MethodChainID)
			if err != nil {
				t.Fatal(err)
			}
			defer holder.Release()
			caller, cancel := context.WithCancel(t.Context())
			defer cancel()
			ctx, capture := evidenceContext(t, caller)
			type gate struct {
				release func()
				owner   *execution
			}
			ready := make(chan gate, 1)
			done := make(chan syncMemoryResult, 1)
			go func() {
				receipt, result, err := executeOperation(c, ctx, runtime.CallEntryTransactionSync, methods.MethodSendRawTransaction, func(e *execution) (*ethapi.Receipt, CallResult, error) {
					receipt, result, err := e.sendTransactionSyncControlled(nil, raw, false, nil)
					release, processingErr := holder.AcquireProcessing(t.Context())
					if processingErr != nil {
						panic(processingErr)
					}
					ready <- gate{release: release, owner: e}
					return receipt, result, err
				})
				done <- syncMemoryResult{receipt, result, err}
			}()
			blocked := memoryReceive(t, ready)
			defer blocked.release()
			if ownerFirst {
				c.Close()
			} else {
				cancel()
			}
			memoryReceive(t, blocked.owner.ctx.Done())
			if ownerFirst {
				cancel()
			} else {
				c.Close()
			}
			if usage := c.runtime.CallMemoryUsage(); usage.ReservedBytes != holderAmount || usage.ResidentReservedBytes != retained || usage.Entries != 2 || usage.EvidenceReservedBytes != policy.EvidenceBytes || len(done) != 0 {
				t.Fatalf("cancel/Close refunded blocked root R/D delivery: %+v", usage)
			}
			blocked.release()
			got := memoryReceive(t, done)
			if got.receipt != nil || !errors.Is(got.err, context.Canceled) || errors.Is(got.err, ErrPoolClosed) != ownerFirst || got.result.WriteDecision == nil || got.result.WriteDecision.Status != rpc.WriteAccepted || got.result.ReceiptWait == nil || got.result.ReceiptWait.LastAttempt == nil || got.result.ReceiptWait.LastObservation == nil || got.result.ReceiptWait.LastAttempt.Sequence != 1 || got.result.ReceiptWait.LastObservation.Sequence != 1 || !reflect.DeepEqual(evidenceCapture(t, capture), got.result) {
				t.Fatalf("final cancellation lost facts or first cause: %+v / %v", got.result, got.err)
			}
			if usage := c.runtime.CallMemoryUsage(); usage.ResidentReservedBytes != 0 || usage.ReservedBytes != holderAmount || usage.Entries != 1 {
				t.Fatalf("completed Sync refunded another owner: %+v", usage)
			}
			holder.Release()
			assertEvidenceIdle(t, c)
		})
	}
}
