package memorybench_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/codermaybe/ethguard/internal/verification/testkit/wstest"
)

// Serve business calls on the WebSocket and keep measurement controls on HTTP.
func mcWSHandler(t *testing.T, httpHandler http.Handler, heads []json.RawMessage, reply func(mcWireRequest) json.RawMessage) http.Handler {
	var mu sync.Mutex
	var stream *wstest.ServerConn
	ready := make(chan struct{})
	var registered sync.Once
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		const id = "memorybench-head"
		if r.URL.Path == "/__memorybench_head" && r.Method == http.MethodPost {
			i, err := strconv.Atoi(r.URL.Query().Get("index"))
			if err != nil || i < 0 || i >= len(heads) {
				http.Error(w, "invalid head index", http.StatusBadRequest)
				return
			}
			select {
			case <-ready:
			case <-r.Context().Done():
				return
			}
			mu.Lock()
			conn := stream
			mu.Unlock()
			if conn == nil || conn.WriteTextContext(r.Context(), fmt.Appendf(nil, `{"jsonrpc":"2.0","method":"eth_subscription","params":{"subscription":%q,"result":%s}}`, id, heads[i])) != nil {
				http.Error(w, "could not send head", http.StatusConflict)
				return
			}
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if !strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
			httpHandler.ServeHTTP(w, r)
			return
		}
		conn, err := wstest.Upgrade(t, w, r)
		if err != nil {
			t.Errorf("WebSocket setup: %v", err)
			return
		}
		defer func() {
			mu.Lock()
			if stream == conn {
				stream = nil
			}
			mu.Unlock()
			_ = conn.Close()
		}()
		for {
			body, err := conn.ReadMessage()
			if err != nil {
				return
			}
			var req mcWireRequest
			if err := json.Unmarshal(body, &req); err != nil {
				t.Errorf("decode fixture request: %v", err)
				return
			}
			var value json.RawMessage
			switch req.Method {
			case "eth_subscribe":
				value = fmt.Appendf(nil, "%q", id)
			case "eth_unsubscribe":
				value = json.RawMessage("true")
			default:
				value = reply(req)
			}
			if value != nil {
				body = fmt.Appendf(nil, `{"jsonrpc":"2.0","id":%s,"result":%s}`, req.ID, value)
			} else {
				body = fmt.Appendf(nil, `{"jsonrpc":"2.0","id":%s,"error":{"code":-32601,"message":"unconfigured memory benchmark fixture route"}}`, req.ID)
			}
			if err := conn.WriteText(body); err != nil {
				return
			}
			if req.Method == "eth_subscribe" {
				mu.Lock()
				stream = conn
				mu.Unlock()
				registered.Do(func() { close(ready) })
			}
		}
	})
}
