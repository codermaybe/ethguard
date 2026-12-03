package rpcwire

import (
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/codermaybe/ethguard/rpc"
)

func TestErrorDataJSONOwnsExactCapacity(t *testing.T) {
	for _, tc := range []struct {
		name    string
		value   *Error
		want    json.RawMessage
		present bool
	}{
		{name: "nil-error"},
		{name: "missing", value: &Error{}},
		{name: "present-nil", value: &Error{dataPresent: true}, present: true},
		{name: "present-empty", value: &Error{dataPresent: true, data: make(json.RawMessage, 0, 64)}, present: true},
		{name: "null", value: &Error{dataPresent: true, data: json.RawMessage("null")}, want: json.RawMessage("null"), present: true},
		{name: "value", value: &Error{dataPresent: true, data: json.RawMessage(`{"reason":1}`)}, want: json.RawMessage(`{"reason":1}`), present: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw, present := tc.value.ErrorDataJSON()
			if present != tc.present || !reflect.DeepEqual(raw, tc.want) || cap(raw) != len(raw) {
				t.Fatalf("raw=%q nil=%v len/cap=%d/%d present=%v, want %q nil=%v present=%v", raw, raw == nil, len(raw), cap(raw), present, tc.want, tc.want == nil, tc.present)
			}
			if len(raw) == 0 {
				return
			}
			raw[0] = '!'
			again, againPresent := tc.value.ErrorDataJSON()
			if !againPresent || !reflect.DeepEqual(again, tc.want) || !reflect.DeepEqual(tc.value.data, tc.want) {
				t.Fatal("returned bytes alias the error or a later snapshot")
			}
		})
	}
}

func TestCompleteCallErrorDataOwnership(t *testing.T) {
	for _, tc := range []struct {
		name     string
		member   string
		raw      string
		presence rpc.ErrorDataPresenceState
		decoded  any
	}{
		{name: "missing", presence: rpc.ErrorDataPresenceMissing},
		{name: "null", member: `,"data":null`, raw: "null", presence: rpc.ErrorDataPresenceNull},
		{name: "value", member: `,"data":{"reason":[1,"denied"]}`, raw: `{"reason":[1,"denied"]}`, presence: rpc.ErrorDataPresenceValue, decoded: map[string]any{"reason": []any{float64(1), "denied"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := []byte(`{"jsonrpc":"2.0","id":1,"error":{"code":3,"message":"reverted"` + tc.member + `}}`)
			response := CompleteCall(body, json.RawMessage("1"), rpc.Exchange{Progress: rpc.ExchangeCompleted})
			var cause *Error
			if response.Answer.Kind != rpc.AnswerProtocolError || !errors.As(response.Err(), &cause) || !errors.Is(response.Err(), response.Answer.Cause) {
				t.Fatalf("protocol Cause was not preserved: %+v", response)
			}
			public := response.Answer.RPCError
			if public == nil || public.Code != 3 || public.Message != "reverted" || public.DataPresence != tc.presence || string(public.Data) != tc.raw || cap(public.Data) != len(public.Data) {
				t.Fatalf("public data lost presence, content or exact capacity: %+v", public)
			}
			var decoded rpc.DataError
			if !errors.As(response.Err(), &decoded) || !reflect.DeepEqual(decoded.ErrorData(), tc.decoded) {
				t.Fatalf("decoded error capability changed: %+v", cause)
			}
			// The decoder-owned map member must survive reuse of the envelope.
			for i := range body {
				body[i] = '!'
			}
			raw, present := cause.ErrorDataJSON()
			if present != (tc.presence != rpc.ErrorDataPresenceMissing) || string(raw) != tc.raw || cap(raw) != len(raw) || string(public.Data) != tc.raw {
				t.Fatal("retained error data aliases the envelope or lost presence")
			}
			if !present && (raw != nil || public.Data != nil || cause.data != nil) {
				t.Fatal("missing data acquired a non-nil payload")
			}
			if len(raw) > 0 {
				raw[0] = '?'
				if string(public.Data) != tc.raw {
					t.Fatal("raw capability snapshot aliases public data")
				}
				public.Data[0] = '#'
			}
			if string(cause.data) != tc.raw || !reflect.DeepEqual(decoded.ErrorData(), tc.decoded) {
				t.Fatal("snapshot mutation changed Cause data or its decoded tree")
			}
		})
	}
}

func TestErrorDataDecodedViewCompatibility(t *testing.T) {
	for _, tc := range []struct {
		name string
		raw  string // Empty means the data member is absent.
		want any
	}{
		{name: "missing"},
		{name: "null", raw: "null"},
		{name: "integer-is-float64", raw: "42", want: float64(42)},
		{name: "fraction", raw: "1.25", want: float64(1.25)},
		{name: "large-integer-rounding", raw: "9007199254740993", want: float64(9007199254740992)},
		{name: "scalar-overflow", raw: "1e400"},
		{name: "partial-array-overflow", raw: `[1,1e400,"after",-1e400,2]`, want: []any{float64(1), nil, "after", nil, float64(2)}},
		{name: "partial-object-overflow", raw: `{"before":1,"overflow":1e400,"after":2}`, want: map[string]any{"before": float64(1), "overflow": nil, "after": float64(2)}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			member := ""
			if tc.raw != "" {
				member = `,"data":` + tc.raw
			}
			cause, err := decodeError(json.RawMessage(`{"code":3,"message":"reverted"` + member + `}`))
			if err != nil {
				t.Fatal(err)
			}
			want := tc.want
			if strings.Contains(tc.name, "overflow") {
				// The existing contract is encoding/json's partial result, not
				// a prescribed replacement for a number outside float64 range.
				want = nil
				_ = json.Unmarshal([]byte(tc.raw), &want)
			}
			for range 2 {
				if got := cause.ErrorData(); !reflect.DeepEqual(got, want) {
					t.Fatalf("decoded view=%#v (%T), want %#v (%T)", got, got, want, want)
				}
			}
			raw, present := cause.ErrorDataJSON()
			if string(raw) != tc.raw || present != (tc.raw != "") {
				t.Fatal("compatibility decode changed raw data or presence")
			}
		})
	}
	var absent *Error
	if absent.ErrorData() != nil {
		t.Fatal("nil error acquired a decoded view")
	}
}

func TestErrorDataDecodedViewsAreIndependent(t *testing.T) {
	const raw = `{"items":[{"value":1},2],"overflow":1e400}`
	cause, err := decodeError(json.RawMessage(`{"code":3,"message":"reverted","data":` + raw + `}`))
	if err != nil {
		t.Fatal(err)
	}
	first, ok := cause.ErrorData().(map[string]any)
	if !ok {
		t.Fatal("first view is not an object")
	}
	second := cause.ErrorData()
	items, ok := first["items"].([]any)
	if !ok || len(items) != 2 {
		t.Fatal("first view lost its nested array")
	}
	nested, ok := items[0].(map[string]any)
	if !ok {
		t.Fatal("first view lost its nested object")
	}
	nested["value"] = "changed"
	items[1] = "changed"
	delete(first, "overflow")
	var want any
	_ = json.Unmarshal([]byte(raw), &want)
	if !reflect.DeepEqual(second, want) || !reflect.DeepEqual(cause.ErrorData(), want) {
		t.Fatal("mutating one decoded view changed another or a later view")
	}
	retained, present := cause.ErrorDataJSON()
	if !present || string(retained) != raw {
		t.Fatal("mutating a decoded view changed the retained raw data")
	}
}
