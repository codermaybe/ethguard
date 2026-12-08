package block

import (
	"bytes"
	"context"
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
	if _, err := EncodeForRequest(req, marshalBlockBenchmarkValue(t, fields), true); !errors.Is(err, rpc.ErrMalformedResponse) || errors.Is(err, rpc.ErrAnchorMismatch) {
		t.Fatalf("request binding overtook complete block shape: %v", err)
	}
}

func TestBlockRequestShapePrecedesHashBinding(t *testing.T) {
	raw, req := completeBenchmarkBlock(t, 0)
	var original map[string]json.RawMessage
	if err := json.Unmarshal(raw, &original); err != nil {
		t.Fatal(err)
	}
	for _, fullTx := range []bool{false, true} {
		name := "hash-only"
		if fullTx {
			name = "full"
		}
		t.Run(name, func(t *testing.T) {
			request := req
			request.Params = []any{"0x" + strings.Repeat("ff", 32), fullTx}
			for _, fault := range []string{"size", "transactions", "uncles", "header", "binding"} {
				t.Run(fault, func(t *testing.T) {
					fields := make(map[string]json.RawMessage, len(original))
					for key, value := range original {
						fields[key] = value
					}
					switch fault {
					case "size", "transactions", "uncles":
						delete(fields, fault)
					case "header":
						fields["hash"] = json.RawMessage(`"0x` + strings.Repeat("00", 32) + `"`)
						delete(fields, "size")
					}
					input := marshalBlockBenchmarkValue(t, fields)
					var err error
					calls := 0
					if fullTx {
						_, err = AdmitBlock(t.Context(), request, input, true, func(context.Context, string, []any) (json.RawMessage, error) {
							calls++
							return nil, nil
						})
					} else {
						_, err = EncodeForRequest(request, input, true)
					}
					if fault == "binding" && !fullTx {
						if !errors.Is(err, rpc.ErrAnchorMismatch) {
							t.Fatalf("valid shape lost binding failure: %v", err)
						}
						return
					}
					if !errors.Is(err, rpc.ErrMalformedResponse) || errors.Is(err, rpc.ErrAnchorMismatch) {
						t.Fatalf("wrong failure class: %v", err)
					}
					want := "missing required field " + fault
					if fault == "header" {
						want = "block header"
					} else if fault == "binding" {
						want = "block hash does not match requested hash"
					}
					if !strings.Contains(err.Error(), want) || calls != 0 {
						t.Fatalf("wrong failure stage or dependency dispatch: %v, calls=%d", err, calls)
					}
				})
			}
		})
	}
}
