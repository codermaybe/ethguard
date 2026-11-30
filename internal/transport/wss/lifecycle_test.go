package wss

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/codermaybe/ethguard/internal/transport"
)

func requestMethod(frame []byte) string {
	var request struct {
		Method string `json:"method"`
	}
	_ = json.Unmarshal(frame, &request)
	return request.Method
}

func awaitLifecycleSignal(t *testing.T, signal <-chan struct{}) {
	t.Helper()
	select {
	case <-signal:
	case <-time.After(3 * time.Second):
		t.Fatal("lifecycle event did not complete")
	}
}

func lifecycleResult(t *testing.T, result <-chan error) error {
	t.Helper()
	select {
	case err := <-result:
		return err
	case <-time.After(3 * time.Second):
		t.Fatal("pending call did not finish")
		return nil
	}
}

func TestDialContextCancellationKeepsEstablishedConnection(t *testing.T) {
	peerURL := newScriptedPeer(t, func(peer *scriptedPeer) {
		request, ok := <-peer.requests
		if !ok {
			return
		}
		peer.respond(request, `"0x64"`)
	})
	dialCtx, cancelDial := context.WithCancel(context.Background())
	defer cancelDial()
	tr, err := NewDialer().DialContext(dialCtx, peerURL)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	t.Cleanup(tr.Close)
	cancelDial()

	callCtx, cancelCall := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancelCall()
	var value string
	if err := tr.Call(callCtx, "eth_getBalance", "0x1", "pending").Decode(&value); err != nil || value != "0x64" {
		t.Fatalf("call after dial context canceled: value=%q err=%v", value, err)
	}
}

func TestReadLimitFailsPendingCallsAndClosesTheTransport(t *testing.T) {
	peerURL := newScriptedPeer(t, func(peer *scriptedPeer) {
		request := <-peer.requests
		peer.respond(request, `"`+strings.Repeat("a", 256)+`"`)
	})
	tr := dialTestTransport(t, peerURL, 64)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	var value string
	if err := tr.Call(ctx, "eth_large").Decode(&value); !errors.Is(err, transport.ErrBodyTooLarge) {
		t.Fatalf("limit: %v", err)
	}
	if err := tr.Call(ctx, "eth_after").Decode(&value); !errors.Is(err, ErrTransportClosed) {
		t.Fatalf("read-limited socket reused: %v", err)
	}
}
