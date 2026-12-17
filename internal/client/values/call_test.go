package values

import (
	"bytes"
	"encoding/json"
	"errors"
	"reflect"
	"testing"

	"github.com/codermaybe/ethguard/internal/jsonsafe"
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
				if len(revert.Data) > 0 {
					revert.Data[0] ^= 0xff
					if string(revert.DataRaw) != tc.raw || !bytes.Equal(raw, []byte(envelope)) {
						t.Fatal("decoded bytes share storage with retained or input JSON")
					}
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

func TestDecodeCallRevertUsesExactMemberNames(t *testing.T) {
	for _, entry := range []struct {
		name   string
		decode func(json.RawMessage) ([]byte, *Revert, error)
	}{
		{name: "raw", decode: DecodeCallResult},
		{name: "decision", decode: func(raw json.RawMessage) ([]byte, *Revert, error) {
			return DecodeCallDecision(rpc.Decision{Value: raw, Status: rpc.Corroborated, Revert: &rpc.RevertContext{Code: 3, Message: "selected context"}})
		}},
	} {
		for _, tc := range []struct {
			name    string
			members string
			wantRaw string
			want    []byte
		}{
			{name: "official before alias", members: `"data":"0xdead","Data":"0xbeef"`, wantRaw: `"0xdead"`, want: []byte{0xde, 0xad}},
			{name: "official after alias", members: `"Data":"0xbeef","data":"0xdead"`, wantRaw: `"0xdead"`, want: []byte{0xde, 0xad}},
			{name: "wrong type alias before", members: `"DATA":false,"data":"0xdead"`, wantRaw: `"0xdead"`, want: []byte{0xde, 0xad}},
			{name: "wrong type alias after", members: `"data":"0xdead","Data":{"secret":1}`, wantRaw: `"0xdead"`, want: []byte{0xde, 0xad}},
			{name: "only hex alias withheld", members: `"Data":"0xdeadbeef"`},
			{name: "only nonhex alias withheld", members: `"Data":{"secret":1}`},
			{name: "only null alias withheld", members: `"DATA":null`},
			{name: "null official cannot be filled", members: `"data":null,"Data":"0xbeef"`, wantRaw: `null`},
			{name: "nonhex official retained", members: `"data":{"reason":1},"Data":"0xbeef"`, wantRaw: `{"reason":1}`},
			{name: "escaped official", members: `"d\u0061ta":"0xdead","Data":"0xbeef"`, wantRaw: `"0xdead"`, want: []byte{0xde, 0xad}},
		} {
			t.Run(entry.name+"/"+tc.name, func(t *testing.T) {
				raw := json.RawMessage(`{"code":3,"message":"official","Code":false,"Message":17,` + tc.members + `}`)
				data, revert, err := entry.decode(raw)
				if err != nil || data != nil || revert == nil {
					t.Fatalf("accepted revert = %x / %+v / %v", data, revert, err)
				}
				wantMessage := "official"
				if entry.name == "decision" {
					wantMessage = "selected context"
				}
				if revert.Message != wantMessage || !reflect.DeepEqual(revert.Data, tc.want) || string(revert.DataRaw) != tc.wantRaw {
					t.Fatalf("revert = %+v, want message=%q data=%#v raw=%s", revert, wantMessage, tc.want, tc.wantRaw)
				}
				for i := range raw {
					raw[i] = ' '
				}
				if string(revert.DataRaw) != tc.wantRaw {
					t.Fatalf("public raw data borrowed caller storage: %s", revert.DataRaw)
				}
			})
		}
	}
}

func TestDecodeCallResultUsesExactRevertContext(t *testing.T) {
	for _, tc := range []struct {
		name string
		raw  string
		want string
	}{
		{name: "message alias before", raw: `{"Message":"alias","code":3,"message":"official"}`, want: "official"},
		{name: "message alias after", raw: `{"code":3,"message":"official","MESSAGE":"alias"}`, want: "official"},
		{name: "alias cannot supply missing message", raw: `{"code":3,"Message":"alias"}`},
		{name: "escaped context", raw: `{"co\u0064e":3,"mess\u0061ge":"official","data":"0x"}`, want: "official"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, revert, err := DecodeCallResult(json.RawMessage(tc.raw))
			if err != nil || revert == nil || revert.Message != tc.want {
				t.Fatalf("revert = %+v / %v, want message %q", revert, err, tc.want)
			}
		})
	}
	for _, raw := range []string{
		`{"Code":3,"Message":"alias","data":"0xdead"}`,
		`{"Code":3,"message":"","data":"0xdead"}`,
		`{"code":"invalid","Code":3,"message":"official"}`,
		`{"code":3,"message":false,"Message":"alias"}`,
	} {
		data, revert, err := DecodeCallResult(json.RawMessage(raw))
		if !errors.Is(err, rpc.ErrMalformedResponse) || data != nil || revert != nil {
			t.Fatalf("invalid context accepted: %s => %x / %+v / %v", raw, data, revert, err)
		}
	}
}

func TestDecodeCallDecisionRejectsUnsafeRevertData(t *testing.T) {
	for _, raw := range []string{
		`{"code":3,"message":"execution reverted","data":{"reason":1,"reason":2}}`,
		`{"data":{"reason":1,"reas\u006fn":2}}`,
	} {
		data, revert, err := DecodeCallDecision(rpc.Decision{Value: json.RawMessage(raw), Revert: &rpc.RevertContext{Code: 3, Message: "selected"}})
		if !errors.Is(err, rpc.ErrMalformedResponse) || data != nil || revert != nil {
			t.Fatalf("unsafe data surfaced: %s => %x / %+v / %v", raw, data, revert, err)
		}
	}
}

func TestDecodeCallResultChecksFinalJSONSafety(t *testing.T) {
	oversized := bytes.Repeat([]byte{' '}, int(jsonsafe.MaxBodyBytes)+1)
	copy(oversized[len(oversized)-4:], `"0x"`)
	for _, entry := range []struct {
		name   string
		decode func(json.RawMessage) ([]byte, *Revert, error)
	}{
		{name: "raw", decode: DecodeCallResult},
		{name: "decision", decode: func(raw json.RawMessage) ([]byte, *Revert, error) {
			return DecodeCallDecision(rpc.Decision{Value: raw})
		}},
	} {
		t.Run(entry.name, func(t *testing.T) {
			data, revert, err := entry.decode(oversized[1:])
			if err != nil || revert != nil || data == nil || len(data) != 0 {
				t.Fatalf("at-limit empty DATA = %#v / %+v / %v", data, revert, err)
			}
			data, revert, err = entry.decode(oversized)
			if data != nil || revert != nil || !errors.Is(err, rpc.ErrMalformedResponse) || !errors.Is(err, jsonsafe.ErrTooLarge) {
				t.Fatalf("oversized padded DATA = %#v / %+v / %v", data, revert, err)
			}
			for _, raw := range []string{`"0x" null`, `"0x" {`, "\v\"0x\""} {
				data, revert, err := entry.decode(json.RawMessage(raw))
				if data != nil || revert != nil || !errors.Is(err, rpc.ErrMalformedResponse) {
					t.Fatalf("unsafe DATA %q = %#v / %+v / %v", raw, data, revert, err)
				}
			}
		})
	}
}
