package block

import (
	"bytes"
	"encoding/json"
	"errors"
	"github.com/codermaybe/ethguard/internal/jsonsafe"
	"github.com/codermaybe/ethguard/rpc"
	"strings"
	"testing"
)

func TestBlockAdmissionUsesExactKeysAndLegalEscapes(t *testing.T) {
	raw, req := completeBenchmarkBlock(t, 1)
	base, err := AdmitBlock(t.Context(), req, raw, true, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, input := range []json.RawMessage{
		json.RawMessage(strings.ReplaceAll(string(raw), `"0x`, `"\u0030x`)),
		json.RawMessage(string(raw[:len(raw)-1]) + `,"Transactions":[null],"vendor":{"debug":true}}`),
	} {
		before := bytes.Clone(input)
		got, err := AdmitBlock(t.Context(), req, input, true, nil)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(base.Canonical(), got.Canonical()) || !bytes.Equal(before, input) {
			t.Fatal("legal escape or unknown key changed official value/input")
		}
	}
	for _, input := range []string{
		strings.ReplaceAll(string(raw), `"0x`, `"0X`),
		strings.Replace(string(raw), `"transactions":`, `"Transactions":`, 1),
	} {
		if _, err := AdmitBlock(t.Context(), req, json.RawMessage(input), true, nil); err == nil {
			t.Fatal("invalid official shape accepted")
		}
	}
	if _, err := AdmitBlock(t.Context(), req, json.RawMessage(`{"vendor":1,"vendor":2}`), true, nil); !errors.Is(err, jsonsafe.ErrDuplicateKey) {
		t.Fatalf("whole JSON gate: %v", err)
	}
}
func TestHashOnlyRequestRequiresCompleteBlock(t *testing.T) {
	raw, req := completeBenchmarkBlock(t, 0)
	req.Params[1] = false
	if _, err := EncodeForRequest(req, raw, true); err != nil {
		t.Fatal(err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"size", "transactions", "uncles"} {
		value := fields[key]
		delete(fields, key)
		input := marshalBlockBenchmarkValue(t, fields)
		if _, err := EncodeForRequest(req, input, true); err == nil {
			t.Fatalf("missing %s accepted by ordinary block response", key)
		}
		fields[key] = value
	}
	fields["transactions"] = json.RawMessage(`false`)
	req.Params[0] = "0x" + strings.Repeat("ff", 32)
	if _, err := EncodeForRequest(req, marshalBlockBenchmarkValue(t, fields), true); !errors.Is(err, rpc.ErrAnchorMismatch) {
		t.Fatalf("binding displaced: %v", err)
	}
}
