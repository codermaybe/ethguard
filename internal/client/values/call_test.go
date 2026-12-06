package values

import (
	"bytes"
	"encoding/json"
	"errors"
	"reflect"
	"testing"

	"github.com/codermaybe/ethguard/rpc"
)

func TestDecodeRevertDataPreservesMethodContract(t *testing.T) {
	for _, entry := range []struct {
		name   string
		decode func(json.RawMessage) ([]byte, *Revert, error)
	}{
		{name: "raw envelope", decode: DecodeCallResult},
		{name: "decision", decode: func(raw json.RawMessage) ([]byte, *Revert, error) {
			return DecodeCallDecision(rpc.Decision{Value: raw, Revert: &rpc.RevertContext{Code: 3, Message: "execution reverted"}})
		}},
	} {
		for _, tc := range []struct {
			name string
			raw  string
			want []byte
		}{
			{name: "missing"},
			{name: "null", raw: `null`},
			{name: "empty", raw: `"0x"`, want: []byte{}},
			{name: "uppercase empty", raw: `"0X"`, want: []byte{}},
			{name: "lowercase", raw: `"0xdead"`, want: []byte{0xde, 0xad}},
			{name: "uppercase digits", raw: `"0xDEAD"`, want: []byte{0xde, 0xad}},
			{name: "uppercase prefix", raw: `"0XDeAd"`, want: []byte{0xde, 0xad}},
			{name: "escaped", raw: `"\u0030X\u0044eAd"`, want: []byte{0xde, 0xad}},
			{name: "invalid hex", raw: `"0xzz"`},
			{name: "odd length", raw: `"0x0"`},
			{name: "no prefix", raw: `"dead"`},
			{name: "empty text", raw: `""`},
			{name: "number", raw: `1`},
			{name: "structured", raw: `{ "reason": "nope" }`},
		} {
			t.Run(entry.name+"/"+tc.name, func(t *testing.T) {
				envelope := `{"code":3,"message":"execution reverted"`
				if tc.raw != "" {
					envelope += `,"data":` + tc.raw
				}
				envelope += `}`
				raw := json.RawMessage(envelope)
				data, revert, err := entry.decode(raw)
				if err != nil || data != nil || revert == nil || revert.Message != "execution reverted" {
					t.Fatalf("accepted revert changed: data=%x revert=%+v err=%v", data, revert, err)
				}
				if !reflect.DeepEqual(revert.Data, tc.want) || string(revert.DataRaw) != tc.raw {
					t.Fatalf("revert data=%#v raw=%s, want %#v raw=%s", revert.Data, revert.DataRaw, tc.want, tc.raw)
				}
				if !bytes.Equal(raw, []byte(envelope)) {
					t.Fatalf("revert decoding rewrote original input: %s", raw)
				}
			})
		}
	}
}

func TestDecodeCallSuccessRejectsRevertOnlyHexSpellings(t *testing.T) {
	for _, raw := range []string{`"0X"`, `"0xDEAD"`, `"0XDeAd"`, `"\u0030X\u0044eAd"`} {
		data, revert, err := DecodeCallResult(json.RawMessage(raw))
		if !errors.Is(err, rpc.ErrMalformedResponse) || data != nil || revert != nil {
			t.Fatalf("nonofficial success DATA accepted: %s data=%x revert=%+v err=%v", raw, data, revert, err)
		}
	}
	data, revert, err := DecodeCallResult(json.RawMessage(`"\u0030xdead"`))
	if err != nil || revert != nil || !bytes.Equal(data, []byte{0xde, 0xad}) {
		t.Fatalf("legal success DATA escape rejected: data=%x revert=%+v err=%v", data, revert, err)
	}
}
