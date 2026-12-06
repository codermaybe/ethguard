package methods

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	blockobject "github.com/codermaybe/ethguard/internal/ethobject/block"
	logobject "github.com/codermaybe/ethguard/internal/ethobject/log"
	"github.com/codermaybe/ethguard/rpc"
)

// Step 1a makes canonical processing the sole production route. The former
// encode-only failures now reject processing; exact-key admission and request
// binding follow validation of the complete official shape.
func TestBlockAndLogsDeclareOnlyCanonicalProcessing(t *testing.T) {
	for _, spec := range []MethodSpec{getBlockByHashSpec(), getBlockByNumberSpec(), getLogsSpec()} {
		if spec.ProcessCanonical == nil || spec.Encode != nil {
			t.Fatalf("%s does not declare exclusively canonical processing", spec.Method)
		}
		plan := compiledPlan(t, spec.Method)
		if plan.Canonical == nil || plan.Resolver != nil || plan.Normalize == nil {
			t.Fatalf("%s compiled mixed execution or lost standalone Normalize", spec.Method)
		}
	}
}

func TestBlockHashWithoutFullTransactionsValidatesIdentity(t *testing.T) {
	spec := getBlockByHashSpec()
	raw := json.RawMessage(`{"number":"0x1","hash":"bad","transactions":false}`)
	for _, fullTx := range []any{false, json.RawMessage(`false`)} {
		req := rpc.Request{Method: MethodGetBlockByHash, Params: []any{"0x" + strings.Repeat("11", 32), fullTx}}
		result, err := processCanonicalRawForTest(t.Context(), spec.ProcessCanonical, req, raw, nil)
		if err == nil || len(result.Value()) != 0 || len(result.Evidence()) != 0 {
			t.Fatal("malformed block identity escaped canonical processing")
		}
		if _, err := blockobject.Encode(raw); err == nil {
			t.Fatal("malformed source escaped the standalone encoding check")
		}
	}
}

func TestLogsTimestampChecksOfficialShapeBeforeBinding(t *testing.T) {
	spec := getLogsSpec()
	for _, name := range []string{"blockTimestamp", "BlockTimestamp"} {
		raw := json.RawMessage(strings.Replace(canonicalLogValue(), `"removed":false`, `"removed":false,"`+name+`":"bad"`, 1))
		req := rpc.Request{Method: MethodGetLogs, Params: []any{map[string]any{}}}
		admissionErr := logobject.ValidateResponse(req, raw)
		result, err := processCanonicalRawForTest(t.Context(), spec.ProcessCanonical, req, raw, nil)
		if name == "blockTimestamp" {
			if admissionErr == nil || !errors.Is(err, rpc.ErrMalformedResponse) || len(result.Value()) != 0 {
				t.Fatalf("official timestamp accepted: %v / %v", admissionErr, err)
			}
		} else if admissionErr != nil || err != nil || bytes.Contains(result.Value(), []byte(name)) {
			t.Fatalf("unknown key altered official value: %s / %v / %v", result.Value(), admissionErr, err)
		}
		req.Params[0] = map[string]any{"blockHash": "0x" + strings.Repeat("ff", 32)}
		_, err = processCanonicalRawForTest(t.Context(), spec.ProcessCanonical, req, raw, nil)
		if err == nil {
			t.Fatal("foreign block accepted")
		}
		if name == "blockTimestamp" && strings.Contains(err.Error(), "does not match requested blockHash") {
			t.Fatalf("binding ran before complete shape: %v", err)
		}
		if name == "BlockTimestamp" && !strings.Contains(err.Error(), "does not match requested blockHash") {
			t.Fatalf("unknown key blocked binding: %v", err)
		}
	}
}

func TestBlockProcessingReusesCanonicalValueAndPreservesRequestBinding(t *testing.T) {
	raw, hash := admissionBlock(t, []json.RawMessage{})
	want, err := blockobject.Encode(raw)
	if err != nil {
		t.Fatal(err)
	}
	for _, spec := range []MethodSpec{getBlockByHashSpec(), getBlockByNumberSpec()} {
		for _, full := range []any{true, json.RawMessage(`true`), false, json.RawMessage(`false`)} {
			reference := "0x1"
			if spec.Method == MethodGetBlockByHash {
				reference = hash.Hex()
			}
			req := rpc.Request{Method: spec.Method, Params: []any{reference, full}}
			result, err := processCanonicalRawForTest(t.Context(), spec.ProcessCanonical, req, raw, nil)
			if err != nil || !bytes.Equal(result.Value(), want) || result.Evidence() != nil {
				t.Fatalf("%s full=%v: value=%s error=%v", spec.Method, full, result.Value(), err)
			}
			copy := result.Value()
			copy[0] = 'x'
			if !bytes.Equal(result.Value(), want) {
				t.Fatal("canonical result aliases its getter")
			}
			null, err := processCanonicalRawForTest(t.Context(), spec.ProcessCanonical, req, json.RawMessage(" \nnull\t"), nil)
			if err != nil || string(null.Value()) != "null" || null.Evidence() != nil {
				t.Fatalf("null block = %s, %v", null.Value(), err)
			}
		}
	}
	for _, full := range []any{true, json.RawMessage(`true`), false, json.RawMessage(`false`)} {
		req := rpc.Request{Method: MethodGetBlockByHash, Params: []any{"0x" + strings.Repeat("ff", 32), full}}
		result, err := processCanonicalRawForTest(t.Context(), getBlockByHashSpec().ProcessCanonical, req, raw, nil)
		if err == nil || len(result.Value()) != 0 {
			t.Fatalf("foreign hash accepted for full=%v", full)
		}
	}
	req := rpc.Request{Method: MethodGetBlockByNumber, Params: []any{"0x2", true}}
	if _, err := processCanonicalRawForTest(t.Context(), getBlockByNumberSpec().ProcessCanonical, req, raw, nil); !errors.Is(err, rpc.ErrMalformedResponse) {
		t.Fatalf("foreign height accepted: %v", err)
	}
}
