package http

import (
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	nethttp "net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/codermaybe/ethguard/internal/sources/transport"
	"github.com/codermaybe/ethguard/rpc"
)

func TestCallBoundedLocalLimitAfterGzipAndConnectionReuse(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewServer(nethttp.HandlerFunc(func(w nethttp.ResponseWriter, r *nethttp.Request) {
		var req struct {
			ID     json.RawMessage
			Method string
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			return
		}
		requests.Add(1)
		w.Header().Set("Content-Type", "application/json")
		value := "0x1"
		if req.Method == "large" {
			value = strings.Repeat("a", 1024)
			w.Header().Set("Content-Encoding", "gzip")
			z := gzip.NewWriter(w)
			defer func() {
				if err := z.Close(); err != nil {
					t.Errorf("finish gzip fixture: %v", err)
				}
			}()
			if _, err := fmt.Fprintf(z, `{"jsonrpc":"2.0","id":%s,"result":%q}`, req.ID, value); err != nil {
				t.Errorf("write gzip fixture: %v", err)
			}
			return
		}
		if _, err := fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":%q}`, req.ID, value); err != nil {
			t.Errorf("write result fixture: %v", err)
		}
	}))
	defer server.Close()
	tr := newTransport(server.URL, DefaultBodyLimit)
	defer tr.Close()
	response := tr.CallBounded(t.Context(), 64, "large")
	var limit *transport.BodyLimitError
	if !errors.Is(response.Err(), rpc.ErrMemoryBudget) || !errors.Is(response.Err(), transport.ErrBodyTooLarge) || !errors.As(response.Err(), &limit) || limit.Source != transport.LocalMethodCap || response.Answer.Kind != rpc.AnswerUnassessed {
		t.Fatalf("oversized response=%+v err=%v", response, response.Err())
	}
	response = tr.CallBounded(t.Context(), 128, "small")
	if response.Err() != nil || string(response.Answer.Result) != `"0x1"` || requests.Load() != 2 {
		t.Fatalf("next call failed: %+v requests=%d", response, requests.Load())
	}
}

func TestCallBoundedStatusFailureKeepsProviderAttribution(t *testing.T) {
	for _, wireLimit := range []int64{8, 16, DefaultBodyLimit} {
		for _, size := range []int{32, maxStatusBody, maxStatusBody + 1} {
			t.Run(fmt.Sprintf("wire=%d/body=%d", wireLimit, size), func(t *testing.T) {
				server := httptest.NewServer(nethttp.HandlerFunc(func(w nethttp.ResponseWriter, r *nethttp.Request) {
					w.WriteHeader(503)
					if _, err := io.WriteString(w, strings.Repeat("x", size)); err != nil {
						t.Errorf("write status fixture: %v", err)
					}
				}))
				defer server.Close()
				tr := newTransport(server.URL, wireLimit)
				defer tr.Close()
				response := tr.CallBounded(t.Context(), 16, "m")
				var status *statusError
				oversized := size > maxStatusBody
				if response.Exchange.HTTPStatus != 503 || errors.Is(response.Err(), rpc.ErrMemoryBudget) || errors.Is(response.Err(), transport.ErrBodyTooLarge) != oversized || !errors.As(response.Err(), &status) {
					t.Fatalf("status failure=%+v err=%v", response, response.Err())
				}
				if len(status.body) != min(size, maxStatusBody) || status.truncated != oversized || response.Answer.Kind != rpc.AnswerUnassessed {
					t.Fatalf("status body=%d truncated=%t response=%+v", len(status.body), status.truncated, response)
				}
			})
		}
	}
}

func TestCallBoundedCancellationJoinsHeaderAndBodyReads(t *testing.T) {
	for _, body := range []bool{false, true} {
		t.Run(fmt.Sprintf("body=%t", body), func(t *testing.T) {
			started := make(chan struct{})
			stopped := make(chan struct{})
			releaseServer := make(chan struct{})
			server := httptest.NewServer(nethttp.HandlerFunc(func(w nethttp.ResponseWriter, r *nethttp.Request) {
				_, _ = io.Copy(io.Discard, r.Body)
				_ = r.Body.Close()
				if body {
					w.WriteHeader(200)
					if _, err := io.WriteString(w, `{"jsonrpc":"2.0","result":"`); err != nil {
						t.Errorf("write partial fixture: %v", err)
					}
					w.(nethttp.Flusher).Flush()
				}
				close(started)
				select {
				case <-r.Context().Done():
				case <-releaseServer:
				}
				close(stopped)
			}))
			defer func() { close(releaseServer); server.Close() }()
			tr := newTransport(server.URL, DefaultBodyLimit)
			defer tr.Close()
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			done := make(chan rpc.Response, 1)
			go func() { done <- tr.CallBounded(ctx, 1024, "m") }()
			select {
			case <-started:
			case <-time.After(2 * time.Second):
				t.Fatal("request did not start")
			}
			cancel()
			select {
			case response := <-done:
				if !errors.Is(response.Err(), context.Canceled) {
					t.Fatalf("cancel error=%v", response.Err())
				}
			case <-time.After(2 * time.Second):
				t.Fatal("call did not exit")
			}
			select {
			case <-stopped:
			case <-time.After(2 * time.Second):
				t.Fatal("server request still retained")
			}
		})
	}
}
