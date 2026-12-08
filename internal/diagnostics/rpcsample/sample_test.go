package rpcsample

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/codermaybe/ethguard/internal/jsonsafe"
	"time"
)

func TestCollectWritesIndexedRedactedWireRecords(t *testing.T) {
	const secret = "super-secret-token"
	t.Setenv("RPC_SAMPLE_SECRET", secret)
	t.Setenv("RPC_SAMPLE_AUTH", "Bearer "+secret)
	transport := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if got := r.Header.Get("Authorization"); got != "Bearer "+secret {
			t.Errorf("authorization = %q", got)
		}
		return &http.Response{StatusCode: http.StatusOK, Status: "200 OK", Header: http.Header{"Content-Type": []string{"application/json"}}, Body: io.NopCloser(strings.NewReader(`{"jsonrpc":"2.0","id":1,"result":{"note":"` + secret + `"}}`)), Request: r}, nil
	})
	plan := Plan{Schema: PlanSchema, Network: Network{ChainID: 1, Fork: "shanghai"}, Sources: []Source{{ID: "main", Endpoint: "https://rpc.example/v3/" + secret, HeaderEnv: map[string]string{"Authorization": "RPC_SAMPLE_AUTH"}}}, Requests: []Request{{ID: "head", Method: "eth_blockNumber", Params: json.RawMessage("[]")}}, RedactEnv: []string{"RPC_SAMPLE_SECRET"}}
	out := t.TempDir()
	c := Collector{Client: &http.Client{Transport: transport}, Now: func() time.Time { return time.Unix(10, 0).UTC() }}
	idx, err := c.Collect(context.Background(), plan, out)
	if err != nil {
		t.Fatal(err)
	}
	if len(idx.Records) != 1 || idx.Records[0].ErrorKinds != nil {
		t.Fatalf("index = %+v", idx)
	}
	b, err := os.ReadFile(filepath.Join(out, "records", "head--main.json"))
	if err != nil {
		t.Fatal(err)
	}
	text := string(b)
	if strings.Contains(text, secret) {
		t.Fatalf("secret persisted: %s", text)
	}
	if !strings.Contains(text, `"endpoint":`) || !strings.Contains(text, `"body":`) || !strings.Contains(text, "[REDACTED]") {
		t.Fatalf("missing endpoint/body/redaction: %s", text)
	}
}

func TestCollectRedactsCredentialsFromErrorsAndMetadata(t *testing.T) {
	const secret = "x7"
	t.Setenv("RPC_SAMPLE_SHORT_SECRET", secret)
	transport := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusBadGateway,
			Status:     "502 " + secret,
			Header:     http.Header{"Content-Type": []string{"application/" + secret}},
			Body:       io.NopCloser(strings.NewReader(`{"jsonrpc":"2.0","id":1,"error":{"message":"` + secret + `"}}`)),
			Request:    r,
		}, nil
	})
	plan := Plan{
		Schema: PlanSchema, Network: Network{ChainID: 1, Fork: "x"},
		Sources: []Source{{ID: "s", Endpoint: "https://rpc.example/path/" + secret + "?key=" + secret,
			HeaderEnv: map[string]string{"Authorization": "RPC_SAMPLE_SHORT_SECRET"}}},
		Requests:  []Request{{ID: "x", Method: "eth_chainId", Params: json.RawMessage("[]")}},
		RedactEnv: []string{"RPC_SAMPLE_SHORT_SECRET"},
	}
	out := t.TempDir()
	if _, err := (Collector{Client: &http.Client{Transport: transport}}).Collect(context.Background(), plan, out); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(out, "records", "x--s.json"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), secret) {
		t.Fatalf("short credential persisted: %s", b)
	}
}

func TestCollectAllowsShortEndpointQueryValues(t *testing.T) {
	transport := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		return &http.Response{
			StatusCode: http.StatusOK,
			Status:     "200 OK",
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(`{"jsonrpc":"2.0","id":1,"result":{"note":"x7"}}`)),
			Request:    r,
		}, nil
	})
	for _, queryName := range []string{"key", "API_KEY", "token", "apikey"} {
		t.Run(queryName, func(t *testing.T) {
			plan := Plan{
				Schema:  PlanSchema,
				Network: Network{ChainID: 1, Fork: "x"},
				Sources: []Source{{ID: "s", Endpoint: "https://rpc.example?chainId=1&x=1&" + queryName + "=x7"}},
				Requests: []Request{{
					ID:     "chain",
					Method: "eth_chainId",
					Params: json.RawMessage("[]"),
				}},
			}
			out := t.TempDir()
			idx, err := (Collector{Client: &http.Client{Transport: transport}}).Collect(context.Background(), plan, out)
			if err != nil {
				t.Fatal(err)
			}
			if len(idx.Records) != 1 || idx.Records[0].ErrorKinds != nil {
				t.Fatalf("index = %+v", idx)
			}
			data, err := os.ReadFile(filepath.Join(out, "records", "chain--s.json"))
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(string(data), "x7") {
				t.Fatalf("short query credential persisted: %s", data)
			}
			var record Record
			if err := json.Unmarshal(data, &record); err != nil {
				t.Fatal(err)
			}
			if record.Network.ChainID != 1 || record.Source.Endpoint != "https://rpc.example" {
				t.Fatalf("metadata = %+v, source = %+v", record.Network, record.Source)
			}
			for name, body := range map[string]string{"request": record.Request, "response": record.Response.Body} {
				var wire struct {
					ID int `json:"id"`
				}
				if err := json.Unmarshal([]byte(body), &wire); err != nil {
					t.Errorf("saved %s is not valid wire JSON: %v: %s", name, err, body)
					continue
				}
				if wire.ID != 1 {
					t.Errorf("saved %s ID = %d, want 1", name, wire.ID)
				}
			}
			if strings.Contains(record.Response.Body, "x7") || !strings.Contains(record.Response.Body, "[REDACTED]") {
				t.Fatalf("short query credential not redacted: %s", record.Response.Body)
			}
		})
	}
}

func TestCollectRecordsJSONRPCAndHTTPErrors(t *testing.T) {
	transport := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusBadGateway, Status: "502 Bad Gateway", Body: io.NopCloser(strings.NewReader(`{"jsonrpc":"2.0","id":1,"error":{"code":-32000,"message":"nope"}}`)), Request: r}, nil
	})
	plan := Plan{Schema: PlanSchema, Network: Network{ChainID: 17000, Fork: "pectra"}, Sources: []Source{{ID: "s", Endpoint: "https://rpc.example"}}, Requests: []Request{{ID: "x", Method: "eth_chainId", Params: json.RawMessage("[]")}}}
	idx, err := (Collector{Client: &http.Client{Transport: transport}}).Collect(context.Background(), plan, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if len(idx.Records[0].ErrorKinds) != 2 || idx.Records[0].ErrorKinds[0] != "http" || idx.Records[0].ErrorKinds[1] != "jsonrpc" {
		t.Fatalf("error kinds = %#v", idx.Records[0].ErrorKinds)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestLoadPlanRejectsUnsafeIDs(t *testing.T) {
	path := filepath.Join(t.TempDir(), "plan.json")
	if err := os.WriteFile(path, []byte(`{"schema":"`+PlanSchema+`","network":{"chain_id":1,"fork":"x"},"sources":[{"id":"../escape","endpoint":"http://localhost"}],"requests":[{"id":"r","method":"x","params":[]}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadPlan(path); err == nil {
		t.Fatal("expected unsafe id error")
	}
}

// countingReader yields n bytes of 'x' one chunk at a time without
// materializing them, so a bound test can exercise multi-megabyte limits
// cheaply.
type countingReader struct{ remaining int64 }

func (r *countingReader) Read(p []byte) (int, error) {
	if r.remaining <= 0 {
		return 0, errEOF
	}
	n := int64(len(p))
	if n > r.remaining {
		n = r.remaining
	}
	for i := int64(0); i < n; i++ {
		p[i] = 'x'
	}
	r.remaining -= n
	return int(n), nil
}

var errEOF = errors.New("eof")

// TestReadBodyBoundsUnconfiguredLimit pins the capture-safety contract: a
// non-positive MaxResponseBytes means "unconfigured", not "unbounded" — the
// read falls back to the cross-package body bound so a hostile endpoint
// cannot stream an unbounded response into memory.
func TestReadBodyBoundsUnconfiguredLimit(t *testing.T) {
	body, truncated, err := readBody(&countingReader{remaining: jsonsafe.MaxBodyBytes + 1}, 0)
	if err != nil && !errors.Is(err, errEOF) {
		t.Fatalf("readBody: %v", err)
	}
	if int64(len(body)) != jsonsafe.MaxBodyBytes {
		t.Fatalf("unconfigured read = %d bytes, want the %d cross-package bound", len(body), jsonsafe.MaxBodyBytes)
	}
	if !truncated {
		t.Fatal("body exceeding the bound must be reported truncated")
	}
	// An explicit limit keeps its exact behavior: over the limit means
	// truncated with the capped bytes, under it means untouched.
	small, truncated, err := readBody(strings.NewReader("hello capture"), 4)
	if err != nil || !truncated || string(small) != "hell" {
		t.Fatalf("explicit over-limit read changed: %q truncated=%v err=%v", small, truncated, err)
	}
	whole, truncated, err := readBody(strings.NewReader("tiny"), 4)
	if err != nil || truncated || string(whole) != "tiny" {
		t.Fatalf("explicit under-limit read changed: %q truncated=%v err=%v", whole, truncated, err)
	}
}

func TestCollectDoesNotReplaceExistingEvidence(t *testing.T) {
	var calls int
	c := Collector{Client: &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		calls++
		body := `{"jsonrpc":"2.0","id":1,"result":"0x1"}`
		if calls > 1 {
			body = `{"jsonrpc":"2.0","id":1,"result":"0x2"}`
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
	})}}
	plan := Plan{Schema: PlanSchema, Network: Network{ChainID: 1, Fork: "test"}, Sources: []Source{{ID: "s1", Endpoint: "https://rpc.example"}}, Requests: []Request{{ID: "head", Method: "eth_blockNumber", Params: json.RawMessage(`[]`)}}}
	out := t.TempDir()
	if _, err := c.Collect(context.Background(), plan, out); err != nil {
		t.Fatal(err)
	}
	before := make(map[string]string)
	for _, name := range []string{"index.json", "records/head--s1.json"} {
		raw, err := os.ReadFile(filepath.Join(out, name))
		if err != nil {
			t.Fatal(err)
		}
		before[name] = string(raw)
	}
	for _, requestID := range []string{"head", "other-head"} {
		plan.Requests[0].ID = requestID
		if _, err := c.Collect(context.Background(), plan, out); !errors.Is(err, os.ErrExist) {
			t.Fatalf("existing evidence collection error = %v, want ErrExist", err)
		}
		for name, want := range before {
			raw, err := os.ReadFile(filepath.Join(out, name))
			if err != nil || string(raw) != want {
				t.Fatalf("existing %s changed: %v", name, err)
			}
		}
	}
	_, records, err := LoadBatch(out)
	if err != nil || records[0].Response.Body != `{"jsonrpc":"2.0","id":1,"result":"0x1"}` {
		t.Fatalf("original replay = %+v, %v", records, err)
	}
	for _, dir := range []string{out, filepath.Join(out, "records")} {
		matches, err := filepath.Glob(filepath.Join(dir, ".*.tmp-*"))
		if err != nil || len(matches) != 0 {
			t.Fatalf("temporary output remains: %v, %v", matches, err)
		}
	}
}
