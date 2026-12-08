package main

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/codermaybe/ethguard/internal/sources/transport/jsonrpc/rpcwire"
)

func TestClassifyMapsProjectSentinels(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want string
	}{
		{name: "id-mismatch", err: rpcwire.ErrIDMismatch, want: "id_mismatch"},
		{name: "malformed", err: rpcwire.ErrMalformedResponse, want: "malformed_response"},
		{name: "empty", err: rpcwire.ErrEmptyResponse, want: "empty_response"},
		{name: "other", err: errors.New("dial tcp: refused"), want: "transport_error"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := classify(tc.err); got != tc.want {
				t.Fatalf("classify = %q, want %q", got, tc.want)
			}
		})
	}
}

func okCall(name string) callResult {
	return callResult{Call: name, OK: true, Value: `"0x1"`}
}

func failCall(name, cls string) callResult {
	return callResult{Call: name, OK: false, ErrClass: cls, ErrMsg: "boom"}
}

func TestCompareVerdicts(t *testing.T) {
	calls := []string{"eth_chainId", "eth_blockNumber", "eth_getBlockByNumber", "eth_call_revert_probe"}
	mk := func(nativeFn, gethFn func(name string) callResult) providerReport {
		native := &adapterReport{}
		geth := &adapterReport{}
		for _, name := range calls {
			native.Calls = append(native.Calls, nativeFn(name))
			geth.Calls = append(geth.Calls, gethFn(name))
		}
		pr := providerReport{Adapters: map[string]*adapterReport{"native": native, "geth": geth}}
		pr.Conflicts, pr.Verdict = compare(pr)
		return pr
	}

	t.Run("identical-outcomes-are-compatible", func(t *testing.T) {
		pr := mk(func(name string) callResult { return okCall(name) },
			func(name string) callResult { return okCall(name) })
		if pr.Verdict != "compatible" || len(pr.Conflicts) != 0 {
			t.Fatalf("verdict = %s conflicts = %+v", pr.Verdict, pr.Conflicts)
		}
	})
	t.Run("identical-failures-are-unreachable", func(t *testing.T) {
		pr := mk(func(name string) callResult { return failCall(name, "transport_error") },
			func(name string) callResult { return failCall(name, "transport_error") })
		if pr.Verdict != "unreachable" || len(pr.Conflicts) != 0 {
			t.Fatalf("verdict = %s conflicts = %+v", pr.Verdict, pr.Conflicts)
		}
	})
	t.Run("geth-ok-native-fail-is-contract-conflict", func(t *testing.T) {
		pr := mk(func(name string) callResult { return failCall(name, "id_mismatch") },
			func(name string) callResult { return okCall(name) })
		if pr.Verdict != "contract_conflict" || len(pr.Conflicts) != len(calls) {
			t.Fatalf("verdict = %s conflicts = %d", pr.Verdict, len(pr.Conflicts))
		}
		if pr.Conflicts[0].Class != "id_mismatch" {
			t.Fatalf("class = %s, want id_mismatch", pr.Conflicts[0].Class)
		}
	})
	t.Run("divergent-failures-are-recorded", func(t *testing.T) {
		// Both fail, but differently: the ankr shape — geth sees a protocol
		// error on a 200 body, native rejects the null id.
		pr := mk(func(name string) callResult { return failCall(name, "id_mismatch") },
			func(name string) callResult { return failCall(name, "jsonrpc_error") })
		if pr.Verdict != "contract_conflict" {
			t.Fatalf("verdict = %s, want contract_conflict", pr.Verdict)
		}
		for _, c := range pr.Conflicts {
			if c.Class != "divergent_failure" {
				t.Fatalf("conflict class = %s, want divergent_failure", c.Class)
			}
		}
	})
	t.Run("geth-only-failure-is-not-a-contract-conflict", func(t *testing.T) {
		pr := mk(func(name string) callResult { return okCall(name) },
			func(name string) callResult { return failCall(name, "transport_error") })
		if pr.Verdict != "mixed" || len(pr.Conflicts) != len(calls) {
			t.Fatalf("verdict = %s conflicts = %d", pr.Verdict, len(pr.Conflicts))
		}
		if pr.Conflicts[0].Class != "geth_only_failure" {
			t.Fatalf("class = %s, want geth_only_failure", pr.Conflicts[0].Class)
		}
	})
}

func TestCompareSingleAdapter(t *testing.T) {
	pr := providerReport{Adapters: map[string]*adapterReport{"native": {}}}
	conflicts, verdict := compare(pr)
	if verdict != "single_adapter" || conflicts != nil {
		t.Fatalf("verdict = %s conflicts = %+v", verdict, conflicts)
	}
}

func TestTruncateSanitizesControlCharacters(t *testing.T) {
	got := truncate("line1\nline2\twith\rtab", 100)
	if got != "line1 line2 with tab" {
		t.Fatalf("truncate = %q", got)
	}
	long := truncate(strings.Repeat("a", 50), 10)
	if !strings.HasPrefix(long, "aaaaaaaaaa") || !strings.HasSuffix(long, "…") || utf8.RuneCountInString(long) != 11 {
		t.Fatalf("truncate = %q", long)
	}
}

func TestRedactProviderURL(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{name: "userinfo-query-path", in: "https://user:secret@example.invalid/rpc/key?api_key=topsecret&chain=1#frag", want: "https://example.invalid/%3Credacted%3E"},
		{name: "plain-host", in: "https://example.invalid", want: "https://example.invalid"},
		{name: "invalid", in: "://bad", want: "[invalid-url]"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := redactProviderURL(tc.in); got != tc.want {
				t.Fatalf("redactProviderURL = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestRedactErrorRemovesProviderURL(t *testing.T) {
	raw := "https://user:secret@example.invalid/rpc/key?api_key=topsecret"
	err := errors.New("Post \"" + raw + "\": connection refused")
	got := redactError(raw, err)
	if strings.Contains(got, "secret") || strings.Contains(got, "topsecret") || strings.Contains(got, raw) {
		t.Fatalf("redactError leaked provider URL: %q", got)
	}
	if !strings.Contains(got, "example.invalid") {
		t.Fatalf("redactError removed provider identity: %q", got)
	}
}

func TestSmokeAdapterRedactsProtocolErrorEndpoint(t *testing.T) {
	var endpoint string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			ID json.RawMessage `json:"id"`
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Errorf("decode request: %v", err)
			return
		}
		response := struct {
			JSONRPC string          `json:"jsonrpc"`
			ID      json.RawMessage `json:"id"`
			Error   struct {
				Code    int    `json:"code"`
				Message string `json:"message"`
				Data    string `json:"data"`
			} `json:"error"`
		}{JSONRPC: "2.0", ID: request.ID}
		response.Error.Code = -32603
		response.Error.Message = "request to " + endpoint + " rejected"
		response.Error.Data = endpoint
		if err := json.NewEncoder(w).Encode(response); err != nil {
			t.Errorf("write response: %v", err)
		}
	}))
	defer server.Close()
	endpoint = server.URL + "/private-token?api_key=endpoint-credential"
	for _, adapter := range []string{"native", "geth"} {
		t.Run(adapter, func(t *testing.T) {
			report := smokeAdapter(endpoint, adapter, time.Second)
			if report.DialErr != "" || len(report.Calls) != 4 {
				t.Fatalf("missing protocol observations: %+v", report)
			}
			for _, call := range report.Calls {
				if call.OK || call.ErrClass != "jsonrpc_error" {
					t.Fatalf("lost protocol error: %+v", call)
				}
				if adapter == "native" && !call.DataPresent {
					t.Fatalf("lost native protocol error data: %+v", call)
				}
				texts := []string{call.ErrMsg}
				if call.DataPresent {
					texts = append(texts, call.DataRaw)
				}
				for _, text := range texts {
					if strings.Contains(text, "private-token") || strings.Contains(text, "endpoint-credential") {
						t.Fatalf("protocol observation leaked endpoint: %s", text)
					}
					if !strings.Contains(text, "127.0.0.1") {
						t.Fatalf("protocol observation lost provider identity: %s", text)
					}
				}
			}
		})
	}
}

func TestSmokeAdapterRedactsEscapedProtocolErrorData(t *testing.T) {
	for _, form := range []string{"standard", "slashes", "unicode", "nested", "object-key"} {
		t.Run(form, func(t *testing.T) {
			var endpoint string
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var request struct {
					ID json.RawMessage `json:"id"`
				}
				if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
					t.Errorf("decode request: %v", err)
					return
				}
				encoded, err := json.Marshal(endpoint)
				if err != nil {
					t.Errorf("encode endpoint: %v", err)
					return
				}
				data := string(encoded)
				switch form {
				case "slashes":
					data = strings.ReplaceAll(data, "/", `\/`)
				case "unicode":
					data = strings.ReplaceAll(data, "http", `\u0068ttp`)
				case "nested":
					data = `[{"endpoint":` + data + `},9007199254740993,true,null]`
				case "object-key":
					data = `{` + data + `:"keep","count":9007199254740993}`
				}
				response := struct {
					JSONRPC string          `json:"jsonrpc"`
					ID      json.RawMessage `json:"id"`
					Error   struct {
						Code    int             `json:"code"`
						Message string          `json:"message"`
						Data    json.RawMessage `json:"data"`
					} `json:"error"`
				}{JSONRPC: "2.0", ID: request.ID}
				response.Error.Code = -32603
				response.Error.Message = "request to " + endpoint + " rejected"
				response.Error.Data = json.RawMessage(data)
				if err := json.NewEncoder(w).Encode(response); err != nil {
					t.Errorf("write response: %v", err)
				}
			}))
			defer server.Close()
			endpoint = server.URL + "/private-token?api_key=endpoint-credential&region=test"
			report := smokeAdapter(endpoint, "native", time.Second)
			if report.DialErr != "" || len(report.Calls) != 4 {
				t.Fatalf("missing protocol observations: %+v", report)
			}
			for _, call := range report.Calls {
				if call.OK || call.ErrClass != "jsonrpc_error" || call.ErrCode == nil || *call.ErrCode != -32603 || !call.DataPresent {
					t.Fatalf("lost protocol error facts: %+v", call)
				}
				encoded, err := json.Marshal(call)
				if err != nil {
					t.Fatal(err)
				}
				if strings.Contains(string(encoded), "private-token") || strings.Contains(string(encoded), "endpoint-credential") {
					t.Fatalf("saved protocol observation leaked endpoint: %s", encoded)
				}
				if !json.Valid([]byte(call.DataRaw)) || !strings.Contains(call.DataRaw, "127.0.0.1") {
					t.Fatalf("lost JSON data or provider identity: %s", call.DataRaw)
				}
				if (form == "nested" || form == "object-key") && !strings.Contains(call.DataRaw, "9007199254740993") {
					t.Fatalf("redaction changed a non-sensitive integer: %s", call.DataRaw)
				}
			}
		})
	}
}
