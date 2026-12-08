package native

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"
)

func openingResponseHeader(r *http.Request, status string, size int, terminated bool) string {
	header := "HTTP/1.1 " + status + "\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: " + secWebSocketAccept(r.Header.Get("Sec-WebSocket-Key")) + "\r\nX-Padding: "
	ending := ""
	if terminated {
		ending = "\r\n\r\n"
	}
	return header + strings.Repeat("x", size-len(header)-len(ending)) + ending
}

func TestHandshakeOpeningResponseHeaderLimit(t *testing.T) {
	for _, tc := range []struct {
		name       string
		status     string
		size       int
		terminated bool
		want       error
	}{
		{name: "exact", status: "101 Switching Protocols", size: maxHandshakeHeaderBytes, terminated: true},
		{name: "one_over", status: "101 Switching Protocols", size: maxHandshakeHeaderBytes + 1, terminated: true, want: errHandshakeHeaderTooLarge},
		{name: "unterminated", status: "101 Switching Protocols", size: maxHandshakeHeaderBytes + 1, want: errHandshakeHeaderTooLarge},
		{name: "exact_refusal", status: "403 Forbidden", size: maxHandshakeHeaderBytes, terminated: true, want: errHandshakeRejected},
		{name: "one_over_refusal", status: "403 Forbidden", size: maxHandshakeHeaderBytes + 1, terminated: true, want: errHandshakeHeaderTooLarge},
	} {
		t.Run(tc.name, func(t *testing.T) {
			peerClosed := make(chan struct{})
			srv := startRawServer(t, func(t testing.TB, r *http.Request, _ *bufio.ReadWriter, conn net.Conn) {
				_, _ = io.WriteString(conn, openingResponseHeader(r, tc.status, tc.size, tc.terminated))
				_, _ = conn.Read(make([]byte, 1))
				close(peerClosed)
			})
			ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
			defer cancel()
			result, err := dialWebSocket(ctx, wsURL(srv), dialOptions{})
			if result != nil {
				_ = result.conn.Close()
			}
			if (tc.want == nil && err != nil) || (tc.want != nil && !errors.Is(err, tc.want)) {
				t.Fatalf("opening header of %d bytes: %v, want %v", tc.size, err, tc.want)
			}
			select {
			case <-peerClosed:
			case <-time.After(time.Second):
				t.Fatal("opening response left its socket open")
			}
		})
	}
}

func TestHandshakeHeaderLimitPreservesBufferedAndLargeMessages(t *testing.T) {
	for name, size := range map[string]int{"buffered": 256, "exact": maxHandshakeHeaderBytes} {
		t.Run(name, func(t *testing.T) {
			large := strings.Repeat("m", maxHandshakeHeaderBytes+1024)
			srv := startRawServer(t, func(t testing.TB, r *http.Request, _ *bufio.ReadWriter, conn net.Conn) {
				packet := []byte(openingResponseHeader(r, "101 Switching Protocols", size, true))
				packet = append(packet, rawServerFrame(true, opText, []byte("carried"))...)
				packet = append(packet, rawServerFrame(true, opText, []byte(large))...)
				if _, err := conn.Write(packet); err != nil {
					t.Errorf("opening response and frames: %v", err)
				}
			})
			ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
			defer cancel()
			conn, err := DialRaw(ctx, wsURL(srv), time.Second, 1<<20)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = conn.Close() }()
			for _, want := range []string{"carried", large} {
				body, err := conn.ReadMessage()
				if err != nil || string(body) != want {
					t.Fatalf("post-upgrade message: bytes=%d err=%v, want bytes=%d", len(body), err, len(want))
				}
			}
		})
	}
}

func TestHandshakeHeaderLimitCancellationBeforeTerminator(t *testing.T) {
	headerSent := make(chan struct{})
	peerClosed := make(chan struct{})
	srv := startRawServer(t, func(t testing.TB, r *http.Request, _ *bufio.ReadWriter, conn net.Conn) {
		_, _ = io.WriteString(conn, openingResponseHeader(r, "101 Switching Protocols", maxHandshakeHeaderBytes-1, false))
		close(headerSent)
		_, _ = conn.Read(make([]byte, 1))
		close(peerClosed)
	})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		result, err := dialWebSocket(ctx, wsURL(srv), dialOptions{})
		if result != nil {
			_ = result.conn.Close()
		}
		done <- err
	}()
	select {
	case <-headerSent:
	case <-time.After(time.Second):
		t.Fatal("opening response header was not sent")
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("partial opening header lost caller cancellation: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("partial opening header ignored cancellation")
	}
	select {
	case <-peerClosed:
	case <-time.After(time.Second):
		t.Fatal("canceled opening response left its socket open")
	}
}
