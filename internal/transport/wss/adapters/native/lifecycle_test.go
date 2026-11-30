package native

import (
	"context"
	"errors"
	"net"
	"sync/atomic"
	"testing"
	"time"

	"github.com/codermaybe/ethguard/internal/transport"
	"github.com/codermaybe/ethguard/internal/transport/jsonrpc/streamrpc"
)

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

var errInjectedFrameWrite = errors.New("injected frame write failure")

type failingWriteConn struct {
	net.Conn
	fail atomic.Bool
}

func (c *failingWriteConn) Write(body []byte) (int, error) {
	if c.fail.Load() {
		return 0, errInjectedFrameWrite
	}
	return c.Conn.Write(body)
}

func TestFrameWriteFailureAbortsOtherPendingCalls(t *testing.T) {
	received := make(chan struct{})
	peerURL := newScriptedPeer(t, func(peer *scriptedPeer) {
		<-peer.requests
		close(received)
		for range peer.requests {
		}
	})
	var network *failingWriteConn
	result, err := dialWebSocket(context.Background(), peerURL, dialOptions{})
	if err != nil {
		t.Fatal(err)
	}
	network = &failingWriteConn{Conn: result.conn}
	result.conn = network
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	tr := streamrpc.New(newConn(result, DefaultReadLimit), streamrpc.Options{})
	t.Cleanup(tr.Close)
	stream, err := tr.OpenNotificationStream(ctx, "source", 1, 1)
	if err != nil {
		t.Fatal(err)
	}
	result1 := make(chan error, 1)
	go func() { var value string; result1 <- tr.Call(ctx, "eth_pending").Decode(&value) }()
	awaitLifecycleSignal(t, received)
	network.fail.Store(true)
	var value string
	if err := tr.Call(ctx, "eth_write").Decode(&value); !errors.Is(err, transport.ErrConnectionClosed) || !errors.Is(err, errInjectedFrameWrite) {
		t.Fatalf("frame write lost its causes: %v", err)
	}
	if err := lifecycleResult(t, result1); !errors.Is(err, transport.ErrConnectionClosed) || !errors.Is(err, errInjectedFrameWrite) {
		t.Fatalf("other pending lost its causes: %v", err)
	}
	if err := lifecycleResult(t, stream.Err()); !errors.Is(err, transport.ErrConnectionClosed) || !errors.Is(err, errInjectedFrameWrite) {
		t.Fatalf("subscription lost its causes: %v", err)
	}
	if err := tr.Call(ctx, "eth_after").Decode(&value); !errors.Is(err, streamrpc.ErrTransportClosed) {
		t.Fatalf("failed writer reused: %v", err)
	}
}
