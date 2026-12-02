package wss

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/codermaybe/ethguard/internal/sources/transport"
	"github.com/codermaybe/ethguard/internal/verification/testkit/wstest"
	"github.com/codermaybe/ethguard/rpc"
)

func TestResponseOnlyTracksTheCurrentRequest(t *testing.T) {
	peerURL := newScriptedPeer(t, func(peer *scriptedPeer) {
		<-peer.requests
		peer.writeFrame([]byte(`{"jsonrpc":"2.0","id":999999,"result":"unrelated"}`))
		peer.writeFrame(notificationFrame("sub-1", `1`))
		peer.respond(<-peer.requests, `null`)
	})
	tr, stream := openNotificationTestStream(t, peerURL, t.Context(), 2)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan rpc.Response, 1)
	go func() { done <- tr.Call(ctx, "eth_wait") }()
	select {
	case <-stream.Events():
	case <-time.After(3 * time.Second):
		t.Fatal("notification not processed")
	}
	cancel()
	response := <-done
	if !errors.Is(response.Err(), context.Canceled) || response.Exchange.Progress != rpc.ExchangeStarted || response.Answer.Kind != rpc.AnswerUnassessed {
		t.Fatalf("unrelated traffic became an answer: %+v", response)
	}
	followup := tr.Call(t.Context(), "eth_followup")
	if followup.Err() != nil || followup.Exchange.Progress != rpc.ExchangeCompleted || followup.Answer.Kind != rpc.AnswerResult || string(followup.Answer.Result) != "null" {
		t.Fatalf("socket after cancellation: %+v", followup)
	}
}

func TestResponseRetainsProtocolAndInvalidAnswerKinds(t *testing.T) {
	for _, tc := range []struct {
		name, payload string
		kind          rpc.AnswerKind
	}{
		{"null", `"result":null`, rpc.AnswerResult},
		{"protocol", `"error":{"code":-32000,"message":"rejected","data":null}`, rpc.AnswerProtocolError},
		{"invalid", `"error":null`, rpc.AnswerInvalid},
	} {
		t.Run(tc.name, func(t *testing.T) {
			peerURL := newScriptedPeer(t, func(peer *scriptedPeer) {
				req := <-peer.requests
				peer.writeFrame([]byte(fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,%s}`, requestID(req), tc.payload)))
			})
			tr := dialTestTransport(t, peerURL, 0)
			response := tr.Call(t.Context(), "eth_test")
			if err := response.Validate(); err != nil {
				t.Fatal(err)
			}
			if response.Exchange.Progress != rpc.ExchangeCompleted || response.Exchange.Cause != nil || response.Answer.Kind != tc.kind {
				t.Fatalf("response = %+v", response)
			}
		})
	}
}

func TestResponseRequiresFinalMessageFragment(t *testing.T) {
	for _, fin := range []bool{true, false} {
		t.Run(map[bool]string{true: "complete", false: "unfinished"}[fin], func(t *testing.T) {
			peerDone := make(chan struct{})
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				defer close(peerDone)
				conn, rw, err := w.(http.Hijacker).Hijack()
				if err != nil {
					t.Errorf("hijack: %v", err)
					return
				}
				defer conn.Close() //nolint:errcheck // End the stream before a continuation can arrive.
				if err := conn.SetDeadline(time.Now().Add(3 * time.Second)); err != nil {
					t.Errorf("peer deadline: %v", err)
					return
				}
				if _, err := fmt.Fprintf(rw, "HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: %s\r\n\r\n", wstest.Accept(r.Header.Get("Sec-WebSocket-Key"))); err != nil {
					t.Errorf("upgrade: %v", err)
					return
				}
				if err := rw.Flush(); err != nil {
					t.Errorf("flush upgrade: %v", err)
					return
				}
				_, request, err := wstest.NewFrameReader(rw.Reader, DefaultReadLimit).ReadMessage()
				if err != nil {
					t.Errorf("read request: %v", err)
					return
				}
				// Identical valid JSON and request ownership: only FIN differs.
				body := []byte(fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"result":"0x1b4"}`, requestID(request)))
				if _, err := conn.Write(wstest.ServerFrame(fin, 1, body)); err != nil {
					t.Errorf("response frame: %v", err)
				}
			}))
			t.Cleanup(srv.Close)
			tr := dialTestTransport(t, "ws"+strings.TrimPrefix(srv.URL, "http"), 0)
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			response := tr.Call(ctx, "eth_blockNumber")
			if err := response.Validate(); err != nil {
				t.Fatal(err)
			}
			if fin {
				if response.Err() != nil || response.Exchange.Progress != rpc.ExchangeCompleted || response.Answer.Kind != rpc.AnswerResult || string(response.Answer.Result) != `"0x1b4"` {
					t.Fatalf("complete response=%+v err=%v", response, response.Err())
				}
			} else {
				if !errors.Is(response.Err(), transport.ErrConnectionClosed) || response.Exchange.Progress != rpc.ExchangeStarted || response.Answer.Kind != rpc.AnswerUnassessed || response.Answer.Result != nil {
					t.Fatalf("unfinished JSON became an answer: %+v err=%v", response, response.Err())
				}
				if err := tr.Call(ctx, "eth_after").Err(); !errors.Is(err, ErrTransportClosed) {
					t.Fatalf("unfinished message connection reused: %v", err)
				}
			}
			awaitLifecycleSignal(t, peerDone)
		})
	}
}
