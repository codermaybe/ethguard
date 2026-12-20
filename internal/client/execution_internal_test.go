package client

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/ethereum/go-ethereum/core/types"
	"math/big"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/codermaybe/ethguard/config"
	"github.com/codermaybe/ethguard/rpc"
	"github.com/codermaybe/ethguard/rpctest"
)

func sameErrorIdentity(left, right error) bool {
	return left == right //nolint:errorlint // Result capture preserves the exact trailing error identity.
}

func validClientHeader(t *testing.T, raw []byte) json.RawMessage {
	t.Helper()
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		t.Fatal(err)
	}
	for name, value := range fields {
		if string(value) == "null" {
			delete(fields, name)
		}
	}
	out, err := json.Marshal(fields)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// lifecycleFleet builds a two-source client whose anchor establishment has
// one coherent answer.
func lifecycleFleet(t *testing.T) *Client {
	t.Helper()
	cfg := config.Config{ChainID: 1}
	for i := 0; i < 2; i++ {
		node := rpctest.NewNode(1)
		t.Cleanup(node.Close)
		node.Handle("eth_getBlockByNumber", func(c rpctest.Call) (any, error) {
			var ref string
			if len(c.Params) > 0 {
				_ = json.Unmarshal(c.Params[0], &ref)
			}
			var full bool
			if len(c.Params) > 1 {
				_ = json.Unmarshal(c.Params[1], &full)
			}
			if full || ref != "latest" {
				return nil, rpctest.RPCError(-32602, "unexpected anchor probe "+ref)
			}
			head := &types.Header{Number: big.NewInt(16), Difficulty: new(big.Int), UncleHash: types.EmptyUncleHash, TxHash: types.EmptyTxsHash, ReceiptHash: types.EmptyReceiptsHash, GasLimit: 30_000_000}
			raw, err := head.MarshalJSON()
			if err != nil {
				return nil, err
			}
			return validClientHeader(t, raw), nil
		})
		cfg.Upstreams = append(cfg.Upstreams, config.Upstream{
			ID:       fmt.Sprintf("node-%c", 'a'+i),
			Endpoint: node.URL(),
		})
	}
	client, err := Open(Config{ChainID: cfg.ChainID, Upstreams: cfg.Upstreams})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(client.Close)
	return client
}

// TestRuntimeAnchorNeverTouchesCapture locks the sub-operation rule: the
// reference execution delivers evidence explicitly and never binds,
// consumes, or publishes on a capture owned by an outer operation.
func TestRuntimeAnchorNeverTouchesCapture(t *testing.T) {
	client := lifecycleFleet(t)
	ctx, capture := WithResult(context.Background())
	ref, err := client.runtime.Anchor(ctx, "")
	if err != nil {
		t.Fatalf("establish: %v", err)
	}
	if ref.Status != rpc.Corroborated || ref.Hash == "" {
		t.Fatalf("evidence = %+v", ref)
	}
	if _, published, err := capture.Result(); published || err != nil {
		t.Fatalf("the private anchor touched the capture: %v %v", published, err)
	}
}

// TestOperationPanicPropagatesAndAbortsCapture: a panicking body is not
// masked by a half result — the panic propagates and the capture reports the
// abnormal exit.
func TestOperationPanicPropagatesAndAbortsCapture(t *testing.T) {
	client := lifecycleFleet(t)
	ctx, capture := WithResult(context.Background())
	func() {
		defer func() {
			r := recover()
			if r == nil {
				t.Fatal("the panic did not propagate")
			}
			if !strings.Contains(r.(string), "boom") {
				t.Fatalf("recovered = %v", r)
			}
		}()
		_, _, _ = executeOperation(client, ctx, func(*execution) (int, CallResult, error) {
			panic("boom")
		})
		t.Fatal("panicking operation returned normally")
	}()
	if _, published, err := capture.Result(); published || !errors.Is(err, ErrCaptureAborted) {
		t.Fatalf("aborted capture = %v, %v", published, err)
	}
}

// TestOperationPublishesBusinessFailure: a business failure is a normal
// completion — published once, with Err identical to the trailing error.
func TestOperationPublishesBusinessFailure(t *testing.T) {
	client := lifecycleFleet(t)
	ctx, capture := WithResult(context.Background())
	sentinel := errors.New("business failure")
	value, result, err := executeOperation(client, ctx, func(*execution) (int, CallResult, error) {
		return 0, CallResult{Decision: &rpc.Decision{Status: rpc.Unknown}}, sentinel
	})
	if value != 0 || err != sentinel || result.Err != sentinel { //nolint:errorlint // Operation and capture must preserve the original business error instance.
		t.Fatalf("delivery mismatch: %v / %v / %v", value, result.Err, err)
	}
	published, ok, cerr := capture.Result()
	if !ok || cerr != nil {
		t.Fatalf("capture delivery = %v, %v", ok, cerr)
	}
	if published.Err != sentinel { //nolint:errorlint // Operation and capture must preserve the original business error instance.
		t.Fatalf("published error = %v", published.Err)
	}
}

func TestOperationCompletedResultSurvivesOwnerClose(t *testing.T) {
	client := lifecycleFleet(t)
	ctx, capture := WithResult(t.Context())
	formed := make(chan *rpc.Decision, 1)
	deliver := make(chan struct{})
	releaseDelivery := sync.OnceFunc(func() { close(deliver) })
	defer releaseDelivery()
	type completion struct {
		value  string
		result CallResult
		err    error
	}
	done := make(chan completion, 1)
	go func() {
		value, result, err := executeOperation(client, ctx, func(e *execution) (string, CallResult, error) {
			decision, err := client.runtime.Read(e.ctx, rpc.Request{Method: "eth_chainId"})
			formed <- decision
			<-deliver
			if err != nil {
				return "", CallResult{Decision: decision}, err
			}
			return string(decision.Value), CallResult{Decision: decision}, nil
		})
		done <- completion{value, result, err}
	}()
	var decision *rpc.Decision
	select {
	case decision = <-formed:
	case <-t.Context().Done():
		t.Fatal("read did not form its business conclusion")
	}
	if decision == nil || decision.Status != rpc.Corroborated || string(decision.Value) != `"0x1"` {
		releaseDelivery()
		t.Fatalf("fixture did not form success before closing: %+v", decision)
	}
	if _, published, err := capture.Result(); published || err != nil {
		releaseDelivery()
		t.Fatalf("capture published before outer delivery: published=%v err=%v", published, err)
	}
	wantDecision := decision.Clone()
	client.Close()
	releaseDelivery()
	var got completion
	select {
	case got = <-done:
	case <-t.Context().Done():
		t.Fatal("close prevented completed success delivery")
	}
	published, ok, err := capture.Result()
	if got.err != nil || got.result.Err != nil || got.value != `"0x1"` || !ok || err != nil || published.Err != nil || !reflect.DeepEqual(got.result.Decision, &wantDecision) || !reflect.DeepEqual(published, got.result) {
		t.Fatalf("close rewrote completed success: value=%s direct=%+v captured=%+v err=%v/%v", got.value, got.result, published, got.err, err)
	}
	if ctx.Err() != nil {
		t.Fatal("owner Close canceled the caller's context")
	}
}

func TestOperationPreCanceledSkipsBodyAndMarshal(t *testing.T) {
	client := lifecycleFleet(t)
	cause := errors.New("caller canceled before entry")
	parent, cancel := context.WithCancelCause(t.Context())
	cancel(cause)
	ctx, capture := WithResult(parent)
	calls := 0
	value, result, err := executeOperation(client, ctx, func(*execution) (int, CallResult, error) {
		calls++
		return 1, CallResult{}, nil
	})
	published, ok, captureErr := capture.Result()
	if value != 0 || calls != 0 || result.Decision != nil || !errors.Is(err, context.Canceled) || !errors.Is(err, cause) || !ok || captureErr != nil || !sameErrorIdentity(published.Err, err) {
		t.Fatalf("pre-canceled entry ran or lost cause: calls=%d value=%d result=%+v err=%v capture=%+v/%v/%v", calls, value, result, err, published, ok, captureErr)
	}
	tx := &countingBinaryTransaction{raw: []byte{1}}
	for _, entry := range transactionEntries(client, tx) {
		t.Run(entry.name, func(t *testing.T) {
			ctx, capture := WithResult(parent)
			result, err := entry.send(ctx, nil)
			published, ok, captureErr := capture.Result()
			if tx.calls != 0 || !errors.Is(err, context.Canceled) || !errors.Is(err, cause) || result.WriteDecision != nil || !ok || captureErr != nil || !sameErrorIdentity(published.Err, err) {
				t.Fatalf("canceled write encoded or lost cause: calls=%d result=%+v err=%v", tx.calls, result, err)
			}
		})
	}
	client.Close()
	ctx, capture = WithResult(parent)
	_, result, err = executeOperation(client, ctx, func(*execution) (int, CallResult, error) {
		calls++
		return 1, CallResult{}, nil
	})
	published, ok, captureErr = capture.Result()
	if calls != 0 || !errors.Is(err, context.Canceled) || !errors.Is(err, cause) || errors.Is(err, ErrPoolClosed) || result.Decision != nil || !ok || captureErr != nil || !sameErrorIdentity(published.Err, err) {
		t.Fatalf("later owner close replaced entry cancellation: result=%+v err=%v", result, err)
	}
}

func TestOperationCompletedFailureSurvivesOwnerClose(t *testing.T) {
	client := lifecycleFleet(t)
	ctx, capture := WithResult(t.Context())
	// A completed business/dependency failure can itself wrap cancellation.
	// A later owner Close must not adopt that earlier error as its own.
	formedErr := errors.Join(rpc.ErrMalformedResponse, context.Canceled)
	_, result, err := executeOperation(client, ctx, func(e *execution) (int, CallResult, error) {
		decision, err := client.runtime.Read(e.ctx, rpc.Request{Method: "eth_chainId"})
		if err != nil {
			t.Fatal(err)
		}
		formed := CallResult{Decision: decision}
		client.Close()
		<-e.ctx.Done()
		return 0, formed, formedErr
	})
	published, ok, captureErr := capture.Result()
	if !sameErrorIdentity(err, formedErr) || !sameErrorIdentity(result.Err, formedErr) || errors.Is(err, ErrPoolClosed) || result.Decision == nil || result.Decision.Status != rpc.Corroborated || string(result.Decision.Value) != `"0x1"` || !ok || captureErr != nil || !reflect.DeepEqual(result, published) {
		t.Fatalf("Close rewrote formed failure: direct=%+v captured=%+v err=%v capture=%v/%v", result, published, err, ok, captureErr)
	}
}

// TestOperationReuseLetsTheSecondCallRun: a reused capture invalidates only
// the delivery — the second business call still executes under its normal
// contract.
func TestOperationReuseLetsTheSecondCallRun(t *testing.T) {
	client := lifecycleFleet(t)
	ctx, capture := WithResult(context.Background())
	first, _, err := executeOperation(client, ctx, func(*execution) (int, CallResult, error) {
		return 1, CallResult{}, nil
	})
	if err != nil || first != 1 {
		t.Fatalf("first call = %v, %v", first, err)
	}
	ran := false
	second, _, err := executeOperation(client, ctx, func(*execution) (int, CallResult, error) {
		ran = true
		return 2, CallResult{}, nil
	})
	if !ran || err != nil || second != 2 {
		t.Fatalf("second call must run its business contract: ran=%v value=%v err=%v", ran, second, err)
	}
	if _, published, err := capture.Result(); published || !errors.Is(err, ErrCaptureReused) {
		t.Fatalf("reused capture = %v, %v", published, err)
	}
}

// Explicit per-call source evidence is returned independently of capture.
func TestOperationMaterialRules(t *testing.T) {
	client := lifecycleFleet(t)
	for _, withCapture := range []bool{false, true} {
		ctx, err := WithSourceEvidence(context.Background(), 1<<20)
		if err != nil {
			t.Fatal(err)
		}
		if withCapture {
			ctx, _ = WithResult(ctx)
		}
		_, result, _ := executeOperation(client, ctx, func(*execution) (int, CallResult, error) { return 0, CallResult{}, nil })
		if result.SourceEvidence == nil {
			t.Fatal("explicit source evidence collection omitted")
		}
	}
}
