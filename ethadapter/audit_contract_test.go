package ethadapter_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math/big"
	"reflect"
	"strings"
	"testing"

	"github.com/codermaybe/ethguard"
	"github.com/codermaybe/ethguard/ethadapter"
	"github.com/codermaybe/ethguard/ethapi"
	"github.com/codermaybe/ethguard/rpc"
	"github.com/codermaybe/ethguard/rpctest"
	ethereum "github.com/ethereum/go-ethereum"
	"github.com/ethereum/go-ethereum/common"
)

func contractClient(t *testing.T, node *rpctest.Node, opts ...ethadapter.Option) *ethadapter.Client {
	t.Helper()
	core, err := ethguard.Dial(node.URL())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(core.Close)
	return ethadapter.New(core, opts...)
}

func TestIndependentNotFoundCompatibilityPreservesNativeConclusion(t *testing.T) {
	node := rpctest.NewNode(1)
	t.Cleanup(node.Close)
	contractInstallBlock(t, node, contractBaseHeader(), nil, nil)
	node.Return("eth_getTransactionReceipt", nil)
	var events []ethadapter.AuditEvent
	client := contractClient(t, node, ethadapter.WithAudit(func(_ context.Context, event ethadapter.AuditEvent) {
		events = append(events, event)
	}))
	hash := common.HexToHash("0xab")
	nativeCtx, nativeCapture := ethguard.WithResult(t.Context())
	receipt, nativeResult, nativeErr := client.Core().TransactionReceipt(nativeCtx, ethapi.Hash(hash.Hex()))
	if receipt != nil || nativeErr != ethguard.ErrNotFound || nativeResult.Err != nativeErr || ethguard.ErrNotFound != rpc.ErrNotFound || nativeErr.Error() != "not found" || errors.Is(nativeErr, ethereum.NotFound) { //nolint:errorlint // Native aliases and result delivery must preserve exact error identity, not only errors.Is equivalence.
		t.Fatalf("native absence changed ownership or result identity: receipt=%+v result=%+v err=%v", receipt, nativeResult, nativeErr)
	}
	capturedNative, published, captureErr := nativeCapture.Result()
	if captureErr != nil || !published || capturedNative.Err != nativeErr || capturedNative.Decision == nil || string(capturedNative.Decision.Value) != "null" { //nolint:errorlint // Capture must retain the exact native error instance.
		t.Fatalf("native absence capture = %+v, %v, %v", capturedNative, published, captureErr)
	}
	ctx, capture := ethguard.WithResult(t.Context())
	compatReceipt, compatErr := client.TransactionReceipt(ctx, hash)
	if compatReceipt != nil || compatErr != ethereum.NotFound || errors.Is(compatErr, ethguard.ErrNotFound) { //nolint:errorlint // Compatibility mapping must return the exact geth sentinel.
		t.Fatalf("adapter absence = %+v, %v", compatReceipt, compatErr)
	}
	result, published, captureErr := capture.Result()
	if captureErr != nil || !published || result.Err != nativeErr || result.Decision == nil || string(result.Decision.Value) != "null" { //nolint:errorlint // Compatibility mapping must preserve the exact native error in capture.
		t.Fatalf("compatibility mapping rewrote native capture: %+v, %v, %v", result, published, captureErr)
	}
	if len(events) != 1 {
		t.Fatalf("audit events = %d, want one adapter call", len(events))
	}
	event := events[0]
	if event.CoreErr != nativeErr || event.CallResult.Err != nativeErr || event.AdapterErr != nil || !reflect.DeepEqual(event.CallResult, result) { //nolint:errorlint // Audit must retain the exact native error instance in both result views.
		t.Fatalf("compatibility mapping rewrote native audit: event=%+v capture=%+v", event, result)
	}
}

func TestIndependentAuditSeparatesPreCoreAndPostConversionFailures(t *testing.T) {
	for _, stage := range []string{"pre", "core", "post", "success"} {
		t.Run(stage, func(t *testing.T) {
			node := rpctest.NewNode(1)
			t.Cleanup(node.Close)
			node.Return("eth_getBalance", "0x2a")
			node.Return("eth_getBlockByNumber", contractHeaderFields(t, contractBaseHeader()))
			node.ReturnRaw("eth_syncing", json.RawMessage(`{"startingBlock":"0x0","currentBlock":"0x10000000000000000","highestBlock":"0x10000000000000001"}`))
			if stage == "core" {
				node.Fail("eth_getBalance", -32001, "provider refused the request")
			}
			var events []ethadapter.AuditEvent
			client := contractClient(t, node, ethadapter.WithAudit(func(_ context.Context, event ethadapter.AuditEvent) { events = append(events, event) }))
			ctx, capture := ethguard.WithResult(t.Context())
			var callErr error
			switch stage {
			case "pre":
				_, callErr = client.CallContract(ctx, ethereum.CallMsg{Value: big.NewInt(-1)}, big.NewInt(17))
			case "post":
				_, callErr = client.SyncProgress(ctx)
			default:
				_, callErr = client.BalanceAt(ctx, common.Address{}, big.NewInt(17))
			}
			// An immediate local rejection can complete within one clock tick.
			if len(events) != 1 || events[0].Method == "" || events[0].Duration < 0 {
				t.Fatalf("one complete audit event required: %#v", events)
			}
			event := events[0]
			result, published, captureErr := capture.Result()
			if captureErr != nil {
				t.Fatalf("adapter overwrote/reused caller capture: %v", captureErr)
			}
			switch stage {
			case "pre":
				requireConversionError(t, callErr)
				if published || len(node.Calls()) != 0 || event.CoreErr != nil || !errors.Is(event.AdapterErr, callErr) || event.CallResult.Err != nil || event.CallResult.Decision != nil {
					t.Fatalf("pre-conversion rejection was presented as a core execution: event=%#v published=%v calls=%d", event, published, len(node.Calls()))
				}
			case "core":
				if callErr == nil || !published || result.Err == nil || event.AdapterErr != nil || !errors.Is(event.CoreErr, callErr) || !errors.Is(event.CallResult.Err, callErr) {
					t.Fatalf("core failure was obscured: err=%v capture=%#v event=%#v", callErr, result, event)
				}
			case "post":
				requireConversionError(t, callErr)
				if !published || result.Err != nil || result.Decision == nil || event.CoreErr != nil || event.CallResult.Err != nil || !errors.Is(event.AdapterErr, callErr) {
					t.Fatalf("post-conversion error rewrote successful core capture: capture=%#v event=%#v", result, event)
				}
			case "success":
				if callErr != nil || !published || result.Err != nil || event.CoreErr != nil || event.AdapterErr != nil || result.Decision == nil || result.Decision.Status != rpc.Forwarded {
					t.Fatalf("successful Forwarded call lost its result: %v %#v %#v", callErr, result, event)
				}
				if result.Decision.Extensions == nil || len(result.Decision.Extensions.Fields) != 0 || !event.EvidenceScope.Forwarded || !event.EvidenceScope.ExtensionsObserved || event.EvidenceScope.SourceEvidenceObserved {
					t.Fatalf("Forwarded registered result lost its empty extension observation: decision=%#v scope=%#v", result.Decision, event.EvidenceScope)
				}
			}
		})
	}
}

func TestIndependentAuditAndLoggerBothReceiveCalls(t *testing.T) {
	for _, panicAudit := range []bool{false, true} {
		t.Run(fmt.Sprintf("panic_%v", panicAudit), func(t *testing.T) {
			node := rpctest.NewNode(1)
			t.Cleanup(node.Close)
			node.Return("eth_getBalance", "0x2a")
			node.Return("eth_getBlockByNumber", contractHeaderFields(t, contractBaseHeader()))
			head := contractBaseHeader()
			head.Number = big.NewInt(17)
			node.Return("eth_getBlockByNumber", contractHeaderFields(t, head))
			var output bytes.Buffer
			calls := 0
			logger := slog.New(slog.NewJSONHandler(&output, &slog.HandlerOptions{Level: slog.LevelDebug}))
			client, err := ethadapter.Open(ethguard.Config{Endpoints: []string{node.URL()}, Logger: logger}, ethadapter.WithAudit(func(context.Context, ethadapter.AuditEvent) {
				calls++
				if panicAudit {
					panic("observer failed")
				}
			}))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(client.Close)
			if _, err := client.BalanceAt(t.Context(), common.Address{}, big.NewInt(17)); err != nil {
				t.Fatal(err)
			}
			if calls != 1 || !strings.Contains(output.String(), "ethadapter call") {
				t.Fatalf("hook=%d logger=%q", calls, output.String())
			}
		})
	}
}

func TestIndependentAuditWithDebugLogDisabled(t *testing.T) {
	node := rpctest.NewNode(1)
	t.Cleanup(node.Close)
	node.Return("eth_getBalance", "0x2a")
	node.Return("eth_getBlockByNumber", contractHeaderFields(t, contractBaseHeader()))
	var output bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&output, &slog.HandlerOptions{Level: slog.LevelWarn}))
	var events []ethadapter.AuditEvent
	client, err := ethadapter.Open(ethguard.Config{Endpoints: []string{node.URL()}, Logger: logger}, ethadapter.WithAudit(func(_ context.Context, event ethadapter.AuditEvent) {
		events = append(events, event)
	}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(client.Close)
	if _, err := client.BalanceAt(t.Context(), common.Address{}, big.NewInt(17)); err != nil {
		t.Fatal(err)
	}
	if len(events) != 1 || events[0].CallResult.Decision == nil || !events[0].EvidenceScope.Forwarded || strings.Contains(output.String(), "ethadapter call") {
		t.Fatalf("disabled Debug affected audit: events=%+v logs=%q", events, output.String())
	}
	_, err = client.CallContract(t.Context(), ethereum.CallMsg{Value: big.NewInt(-1)}, big.NewInt(17))
	requireConversionError(t, err)
	if len(events) != 2 || !errors.Is(events[1].AdapterErr, err) || events[1].CoreErr != nil || !strings.Contains(output.String(), "ethadapter call") || !strings.Contains(output.String(), err.Error()) {
		t.Fatalf("conversion warning lost its cause: events=%+v logs=%q", events, output.String())
	}
}

func TestIndependentAuditScopeReflectsExplicitSourceEvidence(t *testing.T) {
	node := rpctest.NewNode(1)
	t.Cleanup(node.Close)
	node.Return("eth_getBalance", "0x2a")
	node.Return("eth_getBlockByNumber", contractHeaderFields(t, contractBaseHeader()))
	var event ethadapter.AuditEvent
	client := contractClient(t, node, ethadapter.WithAudit(func(_ context.Context, observed ethadapter.AuditEvent) { event = observed }))
	ctx, err := ethguard.WithSourceEvidence(t.Context(), 65536)
	if err != nil {
		t.Fatal(err)
	}
	ctx, capture := ethguard.WithResult(ctx)
	if _, err := client.BalanceAt(ctx, common.Address{}, big.NewInt(17)); err != nil {
		t.Fatal(err)
	}
	result, ok, err := capture.Result()
	if err != nil || !ok || result.SourceEvidence == nil || event.CallResult.SourceEvidence == nil || !event.EvidenceScope.SourceEvidenceObserved || !event.EvidenceScope.Forwarded {
		t.Fatalf("source evidence was hidden from observation/capture: result=%#v event=%#v ok=%v err=%v", result, event, ok, err)
	}
}

func TestIndependentAuditPanicCannotMakeSuccessfulBroadcastRetryable(t *testing.T) {
	node := rpctest.NewNode(1)
	t.Cleanup(node.Close)
	tx := contractSignedTransactions(t)[0]
	node.Return("eth_sendRawTransaction", tx.Hash().Hex())
	observations := 0
	client := contractClient(t, node, ethadapter.WithAudit(func(context.Context, ethadapter.AuditEvent) {
		observations++
		panic("broken audit consumer")
	}))
	ctx, capture := ethguard.WithResult(t.Context())
	if err := client.SendTransaction(ctx, tx); err != nil {
		t.Fatalf("audit panic changed successful broadcast: %v", err)
	}
	result, ok, err := capture.Result()
	if err != nil || !ok || result.Err != nil || result.WriteDecision == nil || observations != 1 {
		t.Fatalf("broadcast completion changed: result=%#v ok=%v err=%v observations=%d", result, ok, err, observations)
	}
	writes := 0
	for _, call := range node.Calls() {
		if call.Method == "eth_sendRawTransaction" {
			writes++
		}
	}
	if writes != 1 {
		t.Fatalf("one API send must perform one broadcast to this source, got %d", writes)
	}
}

func TestIndependentAuditCoreErrCannotMutateCallerRevert(t *testing.T) {
	node := rpctest.NewNode(1)
	t.Cleanup(node.Close)
	node.Return("eth_getBlockByNumber", contractHeaderFields(t, contractBaseHeader()))
	node.FailWithData("eth_call", 3, "execution reverted", json.RawMessage(`"0XDeAd"`), true)
	var observed bool
	var logs bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logs, nil))
	client, err := ethadapter.Open(ethguard.Config{Endpoints: []string{node.URL()}, Logger: logger}, ethadapter.WithAudit(func(_ context.Context, event ethadapter.AuditEvent) {
		var revert *ethguard.RevertError
		if !errors.As(event.CoreErr, &revert) || !bytes.Equal(revert.Data, []byte{0xde, 0xad}) || string(revert.DataRaw) != `"0XDeAd"` {
			t.Errorf("audit lost original revert data: %v", event.CoreErr)
			return
		}
		if event.AdapterErr != nil || !errors.Is(event.CallResult.Err, revert) {
			t.Errorf("audit revert should belong to the core snapshot: core=%v adapter=%v", event.CallResult.Err, event.AdapterErr)
		}
		observed = true
		revert.Data[0] = 0xff
		revert.DataRaw[3] = 'f'
	}))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(client.Close)
	_, err = client.CallContract(t.Context(), ethereum.CallMsg{}, big.NewInt(17))
	var revert *ethguard.RevertError
	if !observed || !errors.As(err, &revert) || !bytes.Equal(revert.Data, []byte{0xde, 0xad}) || string(revert.DataRaw) != `"0XDeAd"` {
		t.Fatalf("audit mutation reached the caller: %#v", err)
	}
	if !strings.Contains(logs.String(), "ethadapter call") || !strings.Contains(logs.String(), revert.Error()) {
		t.Fatalf("log lost original revert: %s", logs.String())
	}
}

func TestIndependentRevertErrorDataPreservesNativeChainAndEmptyCapture(t *testing.T) {
	for _, test := range []struct {
		name string
		raw  string
		want []byte
		ok   bool
	}{
		{"missing", "", nil, false},
		{"null", "null", nil, false},
		{"empty", `"0x"`, []byte{}, true},
		{"uppercase_empty", `"0X"`, []byte{}, true},
		{"bytes", `"0xdead"`, []byte{0xde, 0xad}, true},
		{"uppercase_bytes", `"0XDeAd"`, []byte{0xde, 0xad}, true},
		{"object", `{"reason":"denied"}`, nil, false},
		{"odd_hex", `"0x0"`, nil, false},
		{"invalid_hex", `"0xzz"`, nil, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			node := rpctest.NewNode(1)
			t.Cleanup(node.Close)
			node.Return("eth_getBlockByNumber", contractHeaderFields(t, contractBaseHeader()))
			node.FailWithData("eth_call", 3, "execution reverted", json.RawMessage(test.raw), test.raw != "")
			client := contractClient(t, node)
			ctx, capture := ethguard.WithResult(t.Context())
			_, err := client.CallContract(ctx, ethereum.CallMsg{}, big.NewInt(17))
			var native *ethguard.RevertError
			if !errors.As(err, &native) {
				t.Fatalf("adapter replaced native revert: %T %v", err, err)
			}
			wrapped := fmt.Errorf("application: %w", err)
			if !errors.Is(wrapped, native) {
				t.Fatal("native error chain is no longer reachable")
			}
			result, published, captureErr := capture.Result()
			if captureErr != nil || !published || result.Err == nil {
				t.Fatalf("missing native error capture: %#v %v %v", result, published, captureErr)
			}
			for index, sourceErr := range []error{wrapped, result.Err} {
				got, ok := ethadapter.RevertErrorData(sourceErr)
				if ok != test.ok || !bytes.Equal(got, test.want) || (test.ok && got == nil) {
					t.Fatalf("revert data=%#v,%v want %#v,%v (capture=%v)", got, ok, test.want, test.ok, index == 1)
				}
				if len(got) > 0 {
					got[0] = 0
					again, _ := ethadapter.RevertErrorData(sourceErr)
					if !bytes.Equal(again, test.want) {
						t.Fatal("helper returned mutable native revert storage")
					}
				}
			}
			var rpcCode interface{ ErrorCode() int }
			if errors.As(err, &rpcCode) {
				t.Fatal("adapter fabricated an RPC error code")
			}
		})
	}
	if data, ok := ethadapter.RevertErrorData(errors.New("not a revert")); ok || data != nil {
		t.Fatal("non-revert error acquired revert semantics")
	}
}

func TestIndependentRevertErrorDataUsesNativeData(t *testing.T) {
	for _, raw := range []string{"", `null`, `"0xdead"`, `"0XDeAd"`, `"0x"`, `"0X"`, `{"reason":"denied"}`, `"0x0"`, `"0xzz"`} {
		for _, data := range [][]byte{nil, {}, {0xbe, 0xef}} {
			t.Run(fmt.Sprintf("raw=%s/data=%#v", raw, data), func(t *testing.T) {
				native := &ethguard.RevertError{Data: bytes.Clone(data), DataRaw: json.RawMessage(raw)}
				for _, err := range []error{native, fmt.Errorf("application: %w", native)} {
					got, ok := ethadapter.RevertErrorData(err)
					if ok != (data != nil) || !bytes.Equal(got, data) || (got == nil) != (data == nil) {
						t.Fatalf("DataRaw overrode native Data: got %#v/%v, want %#v/%v", got, ok, data, data != nil)
					}
					if len(got) > 0 {
						got[0] ^= 0xff
						if !bytes.Equal(native.Data, data) || string(native.DataRaw) != raw {
							t.Fatal("helper mutation reached native error storage")
						}
					}
				}
			})
		}
	}
	var native *ethguard.RevertError
	if data, ok := ethadapter.RevertErrorData(native); ok || data != nil {
		t.Fatal("nil native error acquired revert data")
	}
}
