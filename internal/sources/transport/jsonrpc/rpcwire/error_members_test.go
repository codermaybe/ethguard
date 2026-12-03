package rpcwire

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/codermaybe/ethguard/rpc"
)

func TestDecodeErrorMembersMatchExactMapSemantics(t *testing.T) {
	cases := []string{
		`{}`,
		`null`,
		`[]`,
		`true`,
		`1`,
		`"text"`,
		`{"code":3,"message":"m","data":null}`,
		`{"Code":3,"MESSAGE":"m","Data":null}`,
		`{"code":3,"Code":4,"message":"m","MESSAGE":"other","data":null,"Data":7}`,
		`{"co\u0064e":3,"mess\u0061ge":"m","d\u0061ta":{"x":[1,true]}}`,
		`{"\u0063\u006f\u0064\u0065":3,"\u006d\u0065\u0073\u0073\u0061\u0067\u0065":"m","\u0064\u0061\u0074\u0061":null}`,
		`{"\u0043ode":3,"\u004dessage":"m"}`,
		`{"code":"invalid","code":3,"message":7,"message":"m","data":1,"data":null}`,
		`{"code":3,"code":null,"message":"m","message":null,"data":null,"data":{"x":1}}`,
		`{"code":3,"message":"m","unknown":{"code":4,"data":[1e400,"x",{}]}}`,
		`{"code":3,"message":"m","data":{"x":1,"x":null}}`,
		`{"code":3,"message":"quote \" slash \\ brackets }],{","unknown":[{"a":"\\\"}"},[null,true,-1.2e3]],"data":"done"}`,
		`{"code":3,"message":"m","` + strings.Repeat("unknown", 1<<14) + `":{"ignored":[1,2]},"data":null}`,
		" \n{ \"code\" \t: 3 , \"message\" : \"m\", \"data\" : [ 1 , { \"x\" : 2 } ] } \n",
		`{"code":"bad","unknown":[1,]}`,
		`{"code":3,"message":"m"} null`,
		`{"code":3,"message":"m"`,
		``,
	}
	for i, raw := range cases {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			checkErrorMemberCompatibility(t, []byte(raw))
		})
	}
}

func checkErrorMemberCompatibility(t testing.TB, raw []byte) {
	t.Helper()
	var want map[string]json.RawMessage
	wantErr := json.Unmarshal(raw, &want)
	got, err := decodeErrorMembers(raw)
	if (err != nil) != (wantErr != nil) {
		t.Fatalf("selective error=%v, map error=%v", err, wantErr)
	}
	if err != nil {
		return
	}
	for _, field := range []struct {
		key string
		raw json.RawMessage
	}{{"code", got.code}, {"message", got.message}, {"data", got.data}} {
		expected, present := want[field.key]
		if (field.raw != nil) != present || !bytes.Equal(field.raw, expected) {
			t.Fatalf("%s: raw=%q present=%v, want %q present=%v", field.key, field.raw, field.raw != nil, expected, present)
		}
	}
}

func TestDecodeErrorMembersKeepStableSpans(t *testing.T) {
	large := strings.Repeat("ignored", 32<<10)
	for _, tail := range []string{
		``,
		`,"data":null,"message":null`,
		`,"code":4,"message":"last","data":[2]`,
	} {
		raw := []byte(`{"code":3,"message":"first","data":{"items":[1,"kept"]},"unknown":"` + large + `","other":["` + large + `",{"nested":"` + large + `"}]` + tail + `}`)
		checkErrorMemberCompatibility(t, raw)
		cause, err := decodeError(raw)
		if err != nil {
			t.Fatal(err)
		}
		wantCode, wantMessage, wantData := 3, "first", `{"items":[1,"kept"]}`
		switch tail {
		case `,"data":null,"message":null`:
			wantMessage, wantData = "", "null"
		case `,"code":4,"message":"last","data":[2]`:
			wantCode, wantMessage, wantData = 4, "last", "[2]"
		}
		if cause.code != wantCode || cause.message != wantMessage || string(cause.data) != wantData {
			t.Fatalf("large ignored members changed selected fields: code=%d message=%q data=%q", cause.code, cause.message, cause.data)
		}
		if cap(cause.data) != len(cause.data) {
			t.Fatalf("final data retains spare capacity: %d/%d", len(cause.data), cap(cause.data))
		}
		for i := range raw {
			raw[i] = '!'
		}
		if cause.message != wantMessage || string(cause.data) != wantData {
			t.Fatal("retained provider error aliases its input")
		}
	}
}

func TestDecodeErrorLastRecognizedMemberOwnsData(t *testing.T) {
	large := strings.Repeat("earlier", 32<<10)
	raw := []byte(`{"code":"` + large + `","message":"` + large + `","data":"` + large + `","code":3,"message":"last","data":null}`)
	cause, err := decodeError(raw)
	if err != nil {
		t.Fatal(err)
	}
	if cause.code != 3 || cause.message != "last" || string(cause.data) != "null" || cap(cause.data) != len("null") {
		t.Fatalf("earlier duplicate material survived the last values: %+v", cause)
	}
}

func TestDecodeResponseErrorInterpretationOrder(t *testing.T) {
	for _, tc := range []struct {
		name, body, detail string
		want               error
	}{
		{"syntax-before-version", `{"jsonrpc":"1.0","id":2,"error":{"code":"bad","unknown":[1,]}}`, "body is not a JSON object", ErrMalformedResponse},
		{"version-before-id", `{"jsonrpc":"1.0","id":2,"result":0,"error":{"code":"bad"}}`, "unsupported or missing jsonrpc version", ErrMalformedResponse},
		{"id-before-presence", `{"jsonrpc":"2.0","id":2,"result":0,"error":{"code":"bad"}}`, "request id", ErrIDMismatch},
		{"presence-before-code", `{"jsonrpc":"2.0","id":1,"result":null,"error":{"code":"bad"}}`, "mutually exclusive", ErrMalformedResponse},
		{"code-before-message", `{"jsonrpc":"2.0","id":1,"error":{"code":"bad","message":7}}`, "error.code is not a number", ErrMalformedResponse},
		{"null-error", `{"jsonrpc":"2.0","id":1,"error":null}`, "has no code", ErrMalformedResponse},
		{"upper-code-is-unknown", `{"jsonrpc":"2.0","id":1,"error":{"CODE":3,"message":"m"}}`, "has no code", ErrMalformedResponse},
		{"upper-message-is-unknown", `{"jsonrpc":"2.0","id":1,"error":{"code":3,"MESSAGE":"m"}}`, "has no message", ErrMalformedResponse},
		{"final-code-null", `{"jsonrpc":"2.0","id":1,"error":{"code":3,"code":null,"message":"m"}}`, "error.code is not a number", ErrMalformedResponse},
		{"final-version-null", `{"jsonrpc":"2.0","jsonrpc":null,"id":1,"result":1}`, "unsupported or missing jsonrpc version", ErrMalformedResponse},
		{"escaped-version-stays-invalid", `{"jsonrpc":"2\u002e0","id":1,"result":1}`, "unsupported or missing jsonrpc version", ErrMalformedResponse},
	} {
		t.Run(tc.name, func(t *testing.T) {
			response, err := DecodeResponse([]byte(tc.body), json.RawMessage("1"))
			if response != nil || !errors.Is(err, tc.want) || !strings.Contains(err.Error(), tc.detail) {
				t.Fatalf("response=%+v err=%v, want %v with %q", response, err, tc.want, tc.detail)
			}
		})
	}
}

func TestDecodeResponseOuterAliasesAndErrorExactKeys(t *testing.T) {
	body := []byte(`{"JSONRPC":"2.0","ID":1,"ERROR":{"code":3,"CODE":4,"mess\u0061ge":"m","MESSAGE":"other","d\u0061ta":null,"DATA":7}}`)
	response, err := DecodeResponse(body, json.RawMessage("1"))
	if err != nil {
		t.Fatal(err)
	}
	if response.Error == nil || response.Error.code != 3 || response.Error.message != "m" {
		t.Fatalf("outer alias or inner exact-key interpretation changed: %+v", response)
	}
	data, present := response.Error.ErrorDataJSON()
	if !present || string(data) != "null" {
		t.Fatalf("data=%q present=%v, want null/true", data, present)
	}
}

func TestMalformedFieldDiagnosticsAreBounded(t *testing.T) {
	longText := strings.Repeat("x", 1<<16)
	longNumber := strings.Repeat("9", 1<<16)
	for _, tc := range []struct {
		name, body, requestID, detail string
		want                          error
	}{
		{"version", `{"jsonrpc":"` + longText + `","id":1,"result":0}`, "1", "jsonrpc version", ErrMalformedResponse},
		{"ids", `{"jsonrpc":"2.0","id":"other` + longText + `","result":0}`, `"` + longText + `"`, "response id", ErrIDMismatch},
		{"string-code", `{"jsonrpc":"2.0","id":1,"error":{"code":"` + longText + `","message":"m"}}`, "1", "error.code is not a number", ErrMalformedResponse},
		{"integer-code", `{"jsonrpc":"2.0","id":1,"error":{"code":` + longNumber + `,"message":"m"}}`, "1", "error.code is not an integer", ErrMalformedResponse},
		{"message", `{"jsonrpc":"2.0","id":1,"error":{"code":3,"message":{"text":"` + longText + `"}}}`, "1", "error.message is not a string", ErrMalformedResponse},
		{"numeric-body", longNumber, "1", "body is not a JSON object", ErrMalformedResponse},
		{"numeric-error", `{"jsonrpc":"2.0","id":1,"error":` + longNumber + `}`, "1", "error member is not an object", ErrMalformedResponse},
	} {
		t.Run(tc.name, func(t *testing.T) {
			response, err := DecodeResponse([]byte(tc.body), json.RawMessage(tc.requestID))
			if response != nil || !errors.Is(err, tc.want) || !strings.Contains(err.Error(), tc.detail) {
				t.Fatalf("response=%+v err=%v, want %v with %q", response, err, tc.want, tc.detail)
			}
			// At most two field summaries (request/response IDs), plus fixed
			// classification text and the decimal byte-count suffixes.
			if len(err.Error()) > 2*diagnosticValueBytes+256 || strings.Contains(err.Error(), longNumber) || strings.Contains(err.Error(), longText) {
				t.Fatalf("diagnostic length=%d, want bounded summaries without full input values", len(err.Error()))
			}
			// A root number rejected by a struct/map target may already be
			// summarized as "number" by encoding/json. Actual field excerpts
			// must report how many original bytes their prefix represents.
			if tc.name != "numeric-body" && tc.name != "numeric-error" && !strings.Contains(err.Error(), " bytes)") {
				t.Fatal("truncated field diagnostic lost its original byte count")
			}
		})
	}
}

func TestLargeValidProviderErrorRemainsComplete(t *testing.T) {
	message := strings.Repeat("provider message ", 1<<12)
	data := `{"detail":"` + strings.Repeat("data ", 1<<12) + `"}`
	unknown := strings.Repeat("ignored ", 1<<15)
	body := []byte(`{"jsonrpc":"2.0","id":1,"error":{"code":3,"message":"` + message + `","data":` + data + `,"unknown":"` + unknown + `"}}`)
	decoded, err := DecodeResponse(body, json.RawMessage("1"))
	if err != nil {
		t.Fatal(err)
	}
	completed := CompleteCall(body, json.RawMessage("1"), rpc.Exchange{Progress: rpc.ExchangeCompleted})
	for i := range body {
		body[i] = '!'
	}
	if decoded.Error == nil || decoded.Error.Error() != message || string(decoded.Error.data) != data || string(decoded.ID) != "1" {
		t.Fatal("DecodeResponse truncated or borrowed valid provider error material")
	}
	if completed.Answer.Kind != rpc.AnswerProtocolError || completed.Answer.RPCError.Message != message || string(completed.Answer.RPCError.Data) != data {
		t.Fatal("CompleteCall truncated valid provider message or data")
	}
	var cause *Error
	if !errors.As(completed.Err(), &cause) || cause.message != message || string(cause.data) != data {
		t.Fatal("CompleteCall Cause lost its independent error material")
	}
	completed.Answer.RPCError.Data[0] = '!'
	if string(cause.data) != data || string(decoded.Error.data) != data {
		t.Fatal("mutating one public error changed another error's data")
	}
}

func FuzzDecodeErrorMembersMatchMap(f *testing.F) {
	for _, seed := range []string{
		`{"code":3,"message":"m","data":null}`,
		`{"Code":3,"message":"m","data":[1e400,{"x":true}]}`,
		`{"code":3,"co\u0064e":null,"data":1,"data":null}`,
		`{"message":"m","unknown":{"nested":["x",1]},"code":3}`,
		`null`, `[]`, ``,
	} {
		f.Add([]byte(seed))
	}
	f.Fuzz(func(t *testing.T, raw []byte) {
		checkErrorMemberCompatibility(t, raw)
	})
}

func BenchmarkDecodeErrorUnknownMembers(b *testing.B) {
	for _, count := range []int{1, 128} {
		var raw strings.Builder
		raw.WriteString(`{"code":3,"message":"m","data":null`)
		for i := range count {
			fmt.Fprintf(&raw, `,"unknown%d":"%s"`, i, strings.Repeat("x", (1<<20)/count))
		}
		raw.WriteByte('}')
		input := []byte(raw.String())
		b.Run(fmt.Sprintf("fields=%d", count), func(b *testing.B) {
			b.Run("selected-spans", func(b *testing.B) {
				b.ReportAllocs()
				b.SetBytes(int64(len(input)))
				for b.Loop() {
					if _, err := decodeErrorMembers(input); err != nil {
						b.Fatal(err)
					}
				}
			})
			b.Run("map-baseline", func(b *testing.B) {
				b.ReportAllocs()
				b.SetBytes(int64(len(input)))
				for b.Loop() {
					var fields map[string]json.RawMessage
					if err := json.Unmarshal(input, &fields); err != nil {
						b.Fatal(err)
					}
				}
			})
		})
	}
}
