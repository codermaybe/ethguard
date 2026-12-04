package client

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/codermaybe/ethguard/internal/rpccall/methods"
	"github.com/codermaybe/ethguard/internal/rpccall/sourcecapture"
	"github.com/codermaybe/ethguard/internal/runtime"
	"github.com/codermaybe/ethguard/rpc"
	"github.com/codermaybe/ethguard/rpctest"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/core/types"
	"github.com/ethereum/go-ethereum/crypto"
)

func clientWriteTransaction(t *testing.T) ([]byte, string) {
	t.Helper()
	key, err := crypto.HexToECDSA(strings.Repeat("01", 32))
	if err != nil {
		t.Fatal(err)
	}
	tx := types.NewTransaction(7, common.HexToAddress("0x"+strings.Repeat("bb", 20)), big.NewInt(1), 21000, big.NewInt(1), nil)
	signed, err := types.SignTx(tx, types.HomesteadSigner{}, key)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := signed.MarshalBinary()
	if err != nil {
		t.Fatal(err)
	}
	return raw, signed.Hash().Hex()
}

type writeMemoryBinaryFunc func() ([]byte, error)

func (f writeMemoryBinaryFunc) MarshalBinary() ([]byte, error) { return f() }

func TestWriteMemoryHTTPPreservesDecisionsAndEvidence(t *testing.T) {
	for _, scenario := range []string{"accepted", "rejected", "foreign", "conflict"} {
		t.Run(scenario, func(t *testing.T) {
			raw, hash := clientWriteTransaction(t)
			nodes := clientRawNodes(t, 3)
			data := json.RawMessage(`"` + strings.Repeat("x", 8192) + `"`)
			for i, node := range nodes {
				value := hash
				if scenario == "foreign" {
					value = "0x" + strings.Repeat("aa", 32)
				}
				if scenario == "conflict" {
					value = fmt.Sprintf("0x%064x", i+1)
				}
				if scenario == "rejected" || scenario == "accepted" && i == 2 {
					node.FailWithData(methods.MethodSendRawTransaction, -32000, "rejected", data, true)
				} else {
					node.Return(methods.MethodSendRawTransaction, value)
				}
			}
			ordinary := clientRawOpen(t, nodes, nil, nil)
			want, wantErr := ordinary.SendRawTransaction(t.Context(), raw)
			if want.WriteDecision == nil {
				t.Fatal("ordinary fixture did not decide", wantErr)
			}
			policy, amount := clientRawMemoryPolicy(t, 3, 1, false)
			c := clientRawOpen(t, nodes, policy, nil)
			ctx, capture := evidenceContext(t, t.Context())
			tx := &countingBinaryTransaction{raw: raw}
			got, err := c.SendTransaction(ctx, tx)
			if (err == nil) != (wantErr == nil) || got.Decision != nil || got.WriteDecision == nil || got.WriteDecision.Status != want.WriteDecision.Status || got.WriteDecision.Hash != want.WriteDecision.Hash || got.WriteDecision.SubmittedHash != hash || !reflect.DeepEqual(got.WriteDecision.Adjudication, want.WriteDecision.Adjudication) || tx.calls != 1 || got.SourceEvidence == nil || !reflect.DeepEqual(evidenceCapture(t, capture), got) || c.runtime.CallMemoryUsage().PeakReservedBytes != amount {
				t.Fatalf("controlled write changed %s: got=%+v want=%+v err=%v", scenario, got, want, err)
			}
			for i, node := range nodes {
				business := 0
				for _, call := range node.Calls() {
					if call.Method != methods.MethodSendRawTransaction {
						continue
					}
					business++
					if len(call.Params) != 1 || string(call.Params[0]) != `"0x`+hex.EncodeToString(raw)+`"` {
						t.Fatal("write bytes changed on wire")
					}
				}
				if business != 2 || !got.WriteDecision.Sources[i].Attempted || got.WriteDecision.Sources[i].Exchange.Progress != rpc.ExchangeCompleted {
					t.Fatal("broadcast did not preserve each source's attempt")
				}
			}
			if scenario == "accepted" || scenario == "rejected" {
				index := 2
				if scenario == "rejected" {
					index = 0
				}
				rejection := got.WriteDecision.Sources[index].Rejection
				if rejection == nil || string(rejection.Data) != string(data) {
					t.Fatal("write truncated protocol error data")
				}
				rejection.Data[1] = '!'
				if evidenceCapture(t, capture).WriteDecision.Sources[index].Rejection.Data[1] != 'x' || data[1] != 'x' {
					t.Fatal("write delivery/capture share rejection bytes")
				}
			}
			assertEvidenceIdle(t, c)
		})
	}
}

func TestWriteMemoryAdmissionAndSyncRejectBeforeEncoding(t *testing.T) {
	for _, reason := range []string{"capacity", "minimum", "foreign collector", "closed", "sync"} {
		t.Run(reason, func(t *testing.T) {
			nodes := clientRawNodes(t, 3)
			policy, amount := clientRawMemoryPolicy(t, 3, 1, false)
			if reason == "capacity" {
				policy.CapacityBytes--
			}
			if reason == "minimum" {
				policy.Heavy.FixedBytes, policy.Heavy.PerMemberBytes = 1, 1
			}
			c := clientRawOpen(t, nodes, policy, nil)
			ctx, capture := evidenceContext(t, t.Context())
			foreign := sourcecapture.NewCollector(sourcecapture.Config{BudgetBytes: 1024})
			if reason == "foreign collector" {
				ctx = sourcecapture.WithCollector(ctx, foreign)
			}
			if reason == "closed" {
				c.Close()
			}
			tx := &countingBinaryTransaction{raw: []byte{1}}
			var result CallResult
			var err error
			if reason == "sync" {
				_, result, err = c.SendTransactionSync(ctx, tx, nil)
			} else {
				result, err = c.SendTransaction(ctx, tx)
			}
			want := rpc.ErrMemoryBudget
			if reason == "foreign collector" || reason == "sync" {
				want = rpc.ErrInvalidRequest
			}
			if reason == "closed" {
				want = ErrPoolClosed
			}
			if !errors.Is(err, want) || tx.calls != 0 || result.SourceEvidence != nil || c.runtime.CallMemoryUsage().PeakReservedBytes != 0 || !reflect.DeepEqual(evidenceCapture(t, capture), result) {
				t.Fatalf("%s rejection prepared work: %+v / %v", reason, result, err)
			}
			if reason == "capacity" || reason == "minimum" || reason == "foreign collector" {
				if result.Decision != nil || result.WriteDecision == nil || result.WriteDecision.Status != rpc.WriteUnknown || result.WriteDecision.SubmittedHash != "" || result.WriteDecision.Hash != "" || result.WriteDecision.Adjudication.Basis != 3 || result.WriteDecision.Adjudication.Required != 2 {
					t.Fatal("write entrance published read or submission facts")
				}
				if errors.Is(err, rpc.ErrMemoryBudget) && result.WriteDecision.Adjudication.Reason != rpc.ReasonResourceLimit {
					t.Fatal("resource rejection lost reason")
				}
			}
			for _, node := range nodes {
				if len(node.Calls()) != 0 {
					t.Fatal("rejected write contacted fleet")
				}
			}
			if foreign.Snapshot().Dropped != 0 || len(foreign.Snapshot().Raw) != 0 {
				t.Fatal("foreign collector used")
			}
			if reason == "capacity" && policy.CapacityBytes != policy.BaselineBytes+policy.EvidenceBytes+amount-1 {
				t.Fatal("fixture is not cap-1")
			}
			assertEvidenceIdle(t, c)
		})
	}
}

func TestWriteMemoryRawAndTypedExactRequestAndCapacity(t *testing.T) {
	for _, typed := range []bool{false, true} {
		for _, short := range []bool{false, true} {
			t.Run(fmt.Sprintf("typed=%v/short=%v", typed, short), func(t *testing.T) {
				raw, hash := clientWriteTransaction(t)
				nodes := clientRawNodes(t, 1)
				nodes[0].Return(methods.MethodSendRawTransaction, hash)
				policy, amount := clientRawMemoryPolicy(t, 1, 1, false)
				policy.Heavy.Limits.Request.MaxBytes = int64(96 + 2*len(raw))
				if short {
					policy.Heavy.Limits.Request.MaxBytes--
				}
				c := clientRawOpen(t, nodes, policy, nil)
				ctx, capture := evidenceContext(t, t.Context())
				tx := &countingBinaryTransaction{raw: raw}
				var result CallResult
				var err error
				if typed {
					result, err = c.SendTransaction(ctx, tx)
				} else {
					result, err = c.SendRawTransaction(ctx, raw)
				}
				if result.Decision != nil || result.WriteDecision == nil || !reflect.DeepEqual(evidenceCapture(t, capture), result) || c.runtime.CallMemoryUsage().PeakReservedBytes != amount || policy.CapacityBytes != policy.BaselineBytes+policy.EvidenceBytes+amount {
					t.Fatal("exact complete root/capture changed")
				}
				if typed && tx.calls != 1 {
					t.Fatal("typed transaction encoded more than once")
				}
				if short {
					if !errors.Is(err, rpc.ErrMemoryBudget) || result.WriteDecision.SubmittedHash != "" || result.WriteDecision.Status != rpc.WriteUnknown || len(nodes[0].Calls()) != 0 {
						t.Fatalf("request cap-1 reached hashing/network: %+v / %v", result, err)
					}
				} else {
					if err != nil || !result.IsWriteAccepted() || result.WriteDecision.Hash != hash || result.WriteDecision.Adjudication.Required != 1 {
						t.Fatalf("exact signed request failed: %+v / %v", result, err)
					}
					calls := nodes[0].Calls()
					if len(calls) != 2 || calls[1].Method != methods.MethodSendRawTransaction {
						t.Fatal("exact write not dispatched once after identity")
					}
				}
				assertEvidenceIdle(t, c)
			})
		}
	}
}

type writeMemoryHugeError struct{ calls atomic.Int32 }

func (e *writeMemoryHugeError) Error() string {
	e.calls.Add(1)
	return strings.Repeat("untrusted", 1<<17)
}

func TestWriteMemoryEncodingErrorsAndOpaqueProductsStayBounded(t *testing.T) {
	for _, scenario := range []string{"nil", "typed nil", "empty", "error", "oversized", "malformed"} {
		t.Run(scenario, func(t *testing.T) {
			nodes := clientRawNodes(t, 1)
			policy, _ := clientRawMemoryPolicy(t, 1, 1, false)
			c := clientRawOpen(t, nodes, policy, nil)
			huge := new(writeMemoryHugeError)
			value := &countingBinaryTransaction{raw: []byte{0}}
			var tx BinaryTransaction = value
			wantCalls := 1
			switch scenario {
			case "nil":
				tx, wantCalls = nil, 0
			case "typed nil":
				var nilTx *countingBinaryTransaction
				tx, wantCalls = nilTx, 0
			case "empty":
				value.raw = nil
			case "error":
				value.err = huge
			case "oversized":
				value.raw = make([]byte, 4096)
			}
			result, err := c.SendTransaction(t.Context(), tx)
			want := rpc.ErrInvalidRequest
			if scenario == "oversized" {
				want = rpc.ErrMemoryBudget
			}
			if !errors.Is(err, want) || len(err.Error()) > 256 || huge.calls.Load() != 0 || value.calls != wantCalls || len(nodes[0].Calls()) != 0 || result.Decision != nil {
				t.Fatalf("unbounded or repeated input error: %+v / %v", result, err)
			}
			assertEvidenceIdle(t, c)
		})
	}
}

func TestWriteMemoryRealDuplexCapsAndConnectionOwnership(t *testing.T) {
	for _, kind := range []string{"wss", "ipc"} {
		for _, limit := range []int64{4096, 64} {
			t.Run(fmt.Sprintf("%s/%d", kind, limit), func(t *testing.T) {
				raw, hash := clientWriteTransaction(t)
				var requests atomic.Int32
				endpoint, peer := clientHeadMemoryPeer(t, kind, nil, func(method string, params []json.RawMessage) (json.RawMessage, error) {
					if method != methods.MethodSendRawTransaction || len(params) != 1 || string(params[0]) != `"0x`+hex.EncodeToString(raw)+`"` {
						t.Errorf("write duplex request changed: %s / %s", method, params)
					}
					requests.Add(1)
					return json.RawMessage(`"` + hash + `"`), nil
				})
				policy, amount := clientRawMemoryPolicy(t, 1, 1, true)
				policy.Heavy.Limits.ResponseLimit = limit
				c, err := openWithCallMemory(Config{ChainID: 1, Endpoints: []string{endpoint}}, policy)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(c.Close)
				ctx, capture := evidenceContext(t, t.Context())
				result, err := c.SendRawTransaction(ctx, raw)
				if result.WriteDecision == nil || result.WriteDecision.SubmittedHash != hash || requests.Load() != 1 || peer.connections.Load() != 1 || c.runtime.CallMemoryUsage().PeakReservedBytes != amount || !reflect.DeepEqual(evidenceCapture(t, capture), result) {
					t.Fatalf("duplex write did not preserve complete root: %+v / %v", result, err)
				}
				if limit == 64 {
					if !errors.Is(err, rpc.ErrMemoryBudget) || result.WriteDecision.Status != rpc.WriteUnconfirmed || !result.WriteDecision.Sources[0].Attempted || result.WriteDecision.Sources[0].Exchange.Progress == rpc.ExchangeNotStarted || c.Sources()[0].Health.Failures != 0 || c.Sources()[0].Health.Successes != 0 {
						t.Fatalf("local write cap erased sent facts or harmed peer: %+v / %v", result, err)
					}
				} else if err != nil || !result.IsWriteAccepted() || c.Sources()[0].Health.Successes != 1 {
					t.Fatalf("duplex write acceptance failed: %+v / %v", result, err)
				}
				if _, _, err := c.ChainID(t.Context()); err != nil || peer.connections.Load() != 1 {
					t.Fatal("write local cap closed shared connection", err)
				}
				assertEvidenceIdle(t, c)
				c.Close()
				waitMemoryState(t, c, func(u runtime.CallMemoryUsage) bool { return u.Residents == 0 })
			})
		}
	}
}

func TestWriteMemoryOptionalEvidenceDoesNotChangeBusiness(t *testing.T) {
	for _, mode := range []string{"off", "funded", "zero", "full"} {
		t.Run(mode, func(t *testing.T) {
			raw, hash := clientWriteTransaction(t)
			nodes := clientRawNodes(t, 3)
			for _, node := range nodes {
				node.Return(methods.MethodSendRawTransaction, hash)
			}
			policy, amount := clientRawMemoryPolicy(t, 3, 2, false)
			if mode == "zero" {
				policy.CapacityBytes -= policy.EvidenceBytes
				policy.EvidenceBytes = 0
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
			result, err := c.SendRawTransaction(ctx, raw)
			if err != nil || !result.IsWriteAccepted() || result.WriteDecision.Hash != hash || result.WriteDecision.Adjudication.Basis != 3 || !reflect.DeepEqual(evidenceCapture(t, capture), result) || c.runtime.CallMemoryUsage().PeakReservedBytes < amount {
				t.Fatalf("optional %s evidence changed write: %+v / %v", mode, result, err)
			}
			switch mode {
			case "off":
				if result.SourceEvidence != nil {
					t.Fatal("WithResult created unrequested source evidence")
				}
			case "funded":
				if result.SourceEvidence == nil || len(result.SourceEvidence.Raw) != 3 || result.SourceEvidence.Truncated || result.SourceEvidence.Dropped != 0 {
					t.Fatalf("funded write evidence missing: %+v", result.SourceEvidence)
				}
				result.SourceEvidence.Raw[0].Value[0] = '!'
				if evidenceCapture(t, capture).SourceEvidence.Raw[0].Value[0] == '!' {
					t.Fatal("write capture aliases direct evidence")
				}
			default:
				if result.SourceEvidence == nil || len(result.SourceEvidence.Raw) != 0 || result.SourceEvidence.Bytes != 0 || result.SourceEvidence.Dropped != 3 || !result.SourceEvidence.Truncated {
					t.Fatalf("unfunded write evidence retained payload: %+v", result.SourceEvidence)
				}
			}
			if holder != nil {
				if usage := c.runtime.CallMemoryUsage(); usage.Entries != 1 || usage.EvidenceReservedBytes != policy.EvidenceBytes {
					t.Fatalf("write refunded another root's E: %+v", usage)
				}
				holder.Release()
			}
			assertEvidenceIdle(t, c)
		})
	}
}

func TestWriteMemoryMarshalerOutsideDAndCloseOwnsRoot(t *testing.T) {
	raw, _ := clientWriteTransaction(t)
	nodes := clientRawNodes(t, 1)
	policy, amount := clientRawMemoryPolicy(t, 1, 2, false)
	c := clientRawOpen(t, nodes, policy, nil)
	entered, resume := make(chan struct{}), make(chan struct{})
	unblock := sync.OnceFunc(func() { close(resume) })
	defer unblock()
	var calls atomic.Int32
	tx := writeMemoryBinaryFunc(func() ([]byte, error) {
		calls.Add(1)
		close(entered)
		<-resume
		c.Close()
		if usage := c.runtime.CallMemoryUsage(); usage.ReservedBytes != amount || usage.Entries != 1 || !usage.Closed || usage.EvidenceReservedBytes != policy.EvidenceBytes {
			t.Errorf("synchronous Close refunded running write: %+v", usage)
		}
		return raw, nil
	})
	ctx, capture := evidenceContext(t, t.Context())
	type completed struct {
		result CallResult
		err    error
	}
	done := make(chan completed, 1)
	go func() { result, err := c.SendTransaction(ctx, tx); done <- completed{result, err} }()
	memoryReceive(t, entered)
	if _, result, err := c.ChainID(t.Context()); err != nil || result.Decision == nil {
		t.Fatalf("another root could not borrow D during write marshaler: %v", err)
	}
	unblock()
	got := memoryReceive(t, done)
	if !errors.Is(got.err, ErrPoolClosed) || calls.Load() != 1 || !reflect.DeepEqual(evidenceCapture(t, capture), got.result) {
		t.Fatalf("write marshaler close contract: %+v / %v", got.result, got.err)
	}
	for _, call := range nodes[0].Calls() {
		if call.Method != methods.MethodChainID {
			t.Fatal("write dispatched after synchronous Close")
		}
	}
	assertEvidenceIdle(t, c)
}

func TestWriteMemorySentFactsSurviveCancellationWhileDWaits(t *testing.T) {
	for _, closeOwner := range []bool{false, true} {
		t.Run(fmt.Sprint(closeOwner), func(t *testing.T) {
			raw, hash := clientWriteTransaction(t)
			original := bytes.Clone(raw)
			nodes := clientRawNodes(t, 3)
			started, respond := make(chan struct{}, 3), make(chan struct{})
			unblock := sync.OnceFunc(func() { close(respond) })
			defer unblock()
			for _, node := range nodes {
				node.Handle(methods.MethodSendRawTransaction, func(call rpctest.Call) (any, error) {
					if len(call.Params) != 1 || string(call.Params[0]) != `"0x`+hex.EncodeToString(original)+`"` {
						t.Error("write used mutated caller bytes")
					}
					started <- struct{}{}
					select {
					case <-respond:
						return hash, nil
					case <-call.Context.Done():
						return nil, call.Context.Err()
					}
				})
			}
			policy, amount := clientRawMemoryPolicy(t, 3, 2, false)
			c := clientRawOpen(t, nodes, policy, nil)
			caller, cancel := context.WithCancel(t.Context())
			defer cancel()
			ctx, capture := evidenceContext(t, caller)
			type completed struct {
				result CallResult
				err    error
			}
			done := make(chan completed, 1)
			go func() { result, err := c.SendRawTransaction(ctx, raw); done <- completed{result, err} }()
			for range nodes {
				memoryReceive(t, started)
			}
			// All writers now consume the private snapshot. D remains available
			// while every response is held outside the client.
			for i := range raw {
				raw[i] = 0
			}
			holder, _, err := c.runtime.BeginCall(t.Context(), runtime.CallEntryNativeRead, methods.MethodChainID)
			if err != nil {
				t.Fatal(err)
			}
			defer holder.Release()
			releaseD, err := holder.AcquireProcessing(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			defer releaseD()
			unblock()
			waitMemoryState(t, c, func(runtime.CallMemoryUsage) bool {
				for _, source := range c.Sources() {
					if source.Health.Successes != 1 {
						return false
					}
				}
				return true
			})
			if closeOwner {
				closed := make(chan struct{})
				go func() { c.Close(); close(closed) }()
				memoryReceive(t, closed)
			} else {
				cancel()
			}
			if usage := c.runtime.CallMemoryUsage(); usage.ReservedBytes <= amount || usage.Entries != 2 || usage.EvidenceReservedBytes != policy.EvidenceBytes || len(done) != 0 {
				t.Fatalf("write cancellation refunded live fact processing: %+v", usage)
			}
			releaseD()
			got := memoryReceive(t, done)
			decision := got.result.WriteDecision
			if !errors.Is(got.err, context.Canceled) || errors.Is(got.err, ErrPoolClosed) != closeOwner || decision == nil || decision.Status != rpc.WriteAccepted || decision.Hash != hash || decision.SubmittedHash != hash || len(decision.Sources) != 3 || !reflect.DeepEqual(evidenceCapture(t, capture), got.result) {
				t.Fatalf("write cancellation erased sent facts: %+v / %v", got.result, got.err)
			}
			for _, source := range decision.Sources {
				if !source.Attempted || source.Exchange.Progress != rpc.ExchangeCompleted {
					t.Fatal("write cancellation erased completed source")
				}
			}
			if c.runtime.CallMemoryUsage().Entries != 1 {
				t.Fatal("write refunded another owner")
			}
			holder.Release()
			assertEvidenceIdle(t, c)
		})
	}
}

func TestWriteMemoryHTTPResponseCapsKeepQuorumAndAttemptFacts(t *testing.T) {
	for _, capped := range []int{1, 2} {
		t.Run(fmt.Sprint(capped), func(t *testing.T) {
			raw, hash := clientWriteTransaction(t)
			nodes := clientRawNodes(t, 3)
			for i, node := range nodes {
				if i < capped {
					node.Return(methods.MethodSendRawTransaction, strings.Repeat("x", 8192))
				} else {
					node.Return(methods.MethodSendRawTransaction, hash)
				}
			}
			policy, _ := clientRawMemoryPolicy(t, 3, 1, false)
			policy.Heavy.Limits.ResponseLimit = 4096
			c := clientRawOpen(t, nodes, policy, nil)
			ctx, capture := evidenceContext(t, t.Context())
			result, err := c.SendRawTransaction(ctx, raw)
			decision := result.WriteDecision
			if decision == nil || decision.SubmittedHash != hash || decision.Hash != hash || decision.Adjudication.Basis != 3 || decision.Adjudication.Required != 2 || len(decision.Sources) != 3 || !reflect.DeepEqual(evidenceCapture(t, capture), result) {
				t.Fatalf("HTTP cap changed fixed write facts: %+v / %v", result, err)
			}
			if capped == 1 {
				if err != nil || decision.Status != rpc.WriteAccepted || decision.Adjudication.Reason != rpc.ReasonAccepted {
					t.Fatalf("one local cap defeated established quorum: %+v / %v", decision, err)
				}
			} else if !errors.Is(err, rpc.ErrMemoryBudget) || decision.Status != rpc.WriteUnconfirmed || decision.Adjudication.Reason != rpc.ReasonResourceLimit {
				t.Fatalf("local caps concealed uncertain submission: %+v / %v", decision, err)
			}
			for i, node := range nodes {
				if fullDiagnosticsBusinessCount(node, methods.MethodSendRawTransaction) != 1 || !decision.Sources[i].Attempted {
					t.Fatal("write local cap retried or erased attempt")
				}
				health := c.Sources()[i].Health
				if health.Failures != 0 || i < capped && health.Successes != 0 || i >= capped && health.Successes != 1 {
					t.Fatal("write local cap changed provider health")
				}
			}
			assertEvidenceIdle(t, c)
		})
	}
}
