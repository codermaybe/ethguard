package native

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/codermaybe/ethguard/internal/sources/transport"
	"github.com/codermaybe/ethguard/internal/sources/transport/jsonrpc/streamrpc"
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

func TestCallTimeoutPreservesIdleAndPartialFrameReader(t *testing.T) {
	for _, partial := range []bool{false, true} {
		t.Run(fmt.Sprintf("partial=%t", partial), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				client, peer := net.Pipe()
				defer func() { _ = peer.Close() }()
				conn := newConn(&handshakeResult{conn: client, br: bufio.NewReader(client)}, DefaultReadLimit)
				tr := streamrpc.New(conn, streamrpc.Options{})
				defer tr.Close()
				received := make(chan struct{})
				resume := make(chan struct{})
				peerResult := make(chan error, 1)
				go func() {
					frames := newFrameReader(bufio.NewReader(peer), serverSide, DefaultReadLimit)
					request, err := frames.readFrame()
					if err != nil {
						peerResult <- err
						return
					}
					var req struct {
						ID json.RawMessage `json:"id"`
					}
					if err := json.Unmarshal(request.payload, &req); err != nil {
						peerResult <- err
						return
					}
					late := rawServerFrame(true, opText, []byte(fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"result":"late"}`, req.ID)))
					if partial {
						if _, err := peer.Write(late[:3]); err != nil {
							peerResult <- err
							return
						}
					}
					close(received)
					select {
					case <-resume:
					case <-t.Context().Done():
						return
					}
					if partial {
						if _, err := peer.Write(late[3:]); err != nil {
							peerResult <- err
							return
						}
					}
					request, err = frames.readFrame()
					if err != nil {
						peerResult <- err
						return
					}
					if err := json.Unmarshal(request.payload, &req); err != nil {
						peerResult <- err
						return
					}
					_, err = peer.Write(rawServerFrame(true, opText, []byte(fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"result":"next"}`, req.ID))))
					peerResult <- err
				}()
				ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
				defer cancel()
				first := make(chan error, 1)
				go func() { var value string; first <- tr.Call(ctx, "eth_first").Decode(&value) }()
				awaitLifecycleSignal(t, received)
				if err := lifecycleResult(t, first); !errors.Is(err, context.DeadlineExceeded) {
					t.Fatalf("first call = %v, want deadline", err)
				}
				close(resume)
				nextCtx, nextCancel := context.WithTimeout(context.Background(), time.Second)
				defer nextCancel()
				var value string
				if err := tr.Call(nextCtx, "eth_next").Decode(&value); err != nil || value != "next" {
					t.Fatalf("next call = %q %v", value, err)
				}
				if err := lifecycleResult(t, peerResult); err != nil {
					t.Fatal(err)
				}
			})
		})
	}
}

func TestPhysicalCloseWakesPartialFrameRead(t *testing.T) {
	client, peer := net.Pipe()
	defer func() { _ = peer.Close() }()
	conn := newConn(&handshakeResult{conn: client, br: bufio.NewReader(client)}, DefaultReadLimit)
	defer func() { _ = conn.Close() }()
	result := make(chan error, 1)
	go func() { _, err := conn.ReadMessage(); result <- err }()
	// Pipe Write is the barrier: the reader consumed this incomplete frame.
	if _, err := peer.Write([]byte{0x81, 2, 'x'}); err != nil {
		t.Fatal(err)
	}
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}
	if err := lifecycleResult(t, result); err == nil {
		t.Fatal("closed partial read succeeded")
	}
}
