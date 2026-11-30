package native

import (
	"bufio"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	coder "github.com/coder/websocket"
	"github.com/codermaybe/ethguard/internal/transport"
	"github.com/codermaybe/ethguard/internal/transport/streamrpc"
	"github.com/gorilla/websocket"
)

// This is a wire qualification matrix, not a claim that the libraries have the
// same protocol policy. Raw rows retain library errors; adapter rows additionally
// expose MessageConn's caller-visible sentinels and write outcomes.
type threeWireClient struct {
	read  func() ([]byte, error)
	write func() (string, error)
	close func()
}

func threeWireDial(t *testing.T, backend, layer, url string, cfg *tls.Config, limit int64) (threeWireClient, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	switch backend {
	case "owned":
		h, err := dialWebSocket(ctx, url, dialOptions{handshakeTimeout: time.Second, tlsConfig: cfg})
		if err != nil {
			return threeWireClient{}, err
		}
		c := newConn(h, limit)
		// A real transport deadline bounds intentionally incomplete frames. This is
		// not a guessed sleep: the header-only test specifically observes timeout.
		_ = c.SetReadDeadline(time.Now().Add(400 * time.Millisecond))
		return threeWireClient{c.ReadMessage, func() (string, error) { o, e := c.WriteMessage(t.Context(), []byte("probe")); return fmt.Sprint(o), e }, func() { _ = c.Close() }}, nil
	case "gorilla":
		d := websocket.Dialer{TLSClientConfig: cfg, HandshakeTimeout: time.Second}
		c, resp, err := d.DialContext(ctx, url, nil)
		if resp != nil && resp.Body != nil {
			defer resp.Body.Close()
		}
		if err != nil {
			return threeWireClient{}, err
		}
		c.SetReadLimit(limit)
		_ = c.SetReadDeadline(time.Now().Add(400 * time.Millisecond))
		if layer == "adapter" {
			return threeWireAdapter(newGorillaMessageConn(c, limit)), nil
		}
		return threeWireClient{func() ([]byte, error) { _, b, e := c.ReadMessage(); return b, e }, func() (string, error) { e := c.WriteMessage(websocket.TextMessage, []byte("probe")); return "raw", e }, func() { _ = c.Close() }}, nil
	case "coder":
		var raw net.Conn
		tr := &http.Transport{TLSClientConfig: cfg, DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
			c, e := (&net.Dialer{}).DialContext(ctx, network, address)
			raw = c
			return c, e
		}}
		// Explicitly disable redirects for every HTTP-based dial path, matching the
		// owned and Gorilla handshake policy rather than the HTTP default.
		hc := &http.Client{Transport: tr, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
		c, resp, err := coder.Dial(ctx, url, &coder.DialOptions{HTTPClient: hc, CompressionMode: coder.CompressionDisabled})
		if err != nil {
			tr.CloseIdleConnections()
			if resp != nil && resp.Body != nil {
				_ = resp.Body.Close()
			}
			return threeWireClient{}, err
		}
		c.SetReadLimit(limit)
		_ = raw.SetReadDeadline(time.Now().Add(400 * time.Millisecond))
		if layer == "adapter" {
			return threeWireAdapter(newCoderMessageConn(c, limit)), nil
		}
		return threeWireClient{func() ([]byte, error) { _, b, e := c.Read(t.Context()); return b, e }, func() (string, error) {
			ctx, cancel := context.WithTimeout(t.Context(), time.Second)
			defer cancel()
			e := c.Write(ctx, coder.MessageText, []byte("probe"))
			return "raw", e
		}, func() { _ = c.CloseNow(); tr.CloseIdleConnections() }}, nil
	}
	panic("unknown backend")
}

func threeWireAdapter(c streamrpc.MessageConn) threeWireClient {
	return threeWireClient{c.ReadMessage, func() (string, error) {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		o, e := c.WriteMessage(ctx, []byte("probe"))
		return fmt.Sprint(o), e
	}, func() { _ = c.Close() }}
}

func threeWireFrame(fin bool, opcode byte, body []byte) []byte {
	first := opcode
	if fin {
		first |= 0x80
	}
	b := []byte{first}
	if len(body) < 126 {
		b = append(b, byte(len(body)))
	} else {
		b = append(b, 126, byte(len(body)>>8), byte(len(body)))
	}
	return append(b, body...)
}

type threeWirePeerResult struct {
	Frames []string `json:"frames"`
	Error  string   `json:"error,omitempty"`
}

// The peer drains actual client control frames, including masked payloads. It
// never synthesizes a pong/close observation from a library callback.
func threeWirePeerRead(r *bufio.Reader) (byte, []byte, error) {
	var h [2]byte
	if _, e := io.ReadFull(r, h[:]); e != nil {
		return 0, nil, e
	}
	n := uint64(h[1] & 127)
	if n == 126 {
		var x [2]byte
		if _, e := io.ReadFull(r, x[:]); e != nil {
			return 0, nil, e
		}
		n = uint64(binary.BigEndian.Uint16(x[:]))
	}
	if n == 127 {
		var x [8]byte
		if _, e := io.ReadFull(r, x[:]); e != nil {
			return 0, nil, e
		}
		n = binary.BigEndian.Uint64(x[:])
	}
	if n > 4096 {
		return 0, nil, fmt.Errorf("peer frame too large: %d", n)
	}
	var mask [4]byte
	if h[1]&128 != 0 {
		if _, e := io.ReadFull(r, mask[:]); e != nil {
			return 0, nil, e
		}
	}
	b := make([]byte, int(n))
	if _, e := io.ReadFull(r, b); e != nil {
		return 0, nil, e
	}
	if h[1]&128 != 0 {
		for i := range b {
			b[i] ^= mask[i%4]
		}
	}
	return h[0] & 15, b, nil
}

func threeWireServer(t *testing.T, wire []byte) (string, <-chan threeWirePeerResult) {
	t.Helper()
	done := make(chan threeWirePeerResult, 1)
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, rw, e := w.(http.Hijacker).Hijack()
		if e != nil {
			done <- threeWirePeerResult{Error: e.Error()}
			return
		}
		defer c.Close()
		_ = c.SetDeadline(time.Now().Add(3 * time.Second))
		_, e = fmt.Fprintf(rw, "HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: %s\r\n\r\n", secWebSocketAccept(r.Header.Get("Sec-WebSocket-Key")))
		if e == nil {
			_, e = rw.Write(wire)
		}
		if e == nil {
			e = rw.Flush()
		}
		result := threeWirePeerResult{}
		for e == nil {
			var op byte
			var body []byte
			op, body, e = threeWirePeerRead(rw.Reader)
			if e == nil {
				result.Frames = append(result.Frames, fmt.Sprintf("opcode=%d payload=%x", op, body))
			}
		}
		if e != nil && !errors.Is(e, io.EOF) {
			result.Error = e.Error()
		}
		done <- result
	}))
	t.Cleanup(s.Close)
	return "ws" + strings.TrimPrefix(s.URL, "http"), done
}

func TestThreeWireFrames(t *testing.T) {
	frame := threeWireFrame
	join := func(parts ...[]byte) []byte {
		var b []byte
		for _, p := range parts {
			b = append(b, p...)
		}
		return b
	}
	good := frame(true, 1, []byte("next"))
	type testCase struct {
		name    string
		wire    []byte
		want    string
		failure bool
		limit   bool
		header  bool
		masked  bool
		pong    bool
	}
	cases := []testCase{
		{name: "exact_boundary", wire: join(frame(true, 1, []byte("12345678")), good), want: "12345678"},
		{name: "fragmented_exact_boundary", wire: join(frame(false, 1, []byte("1234")), frame(true, 0, []byte("5678")), good), want: "12345678"},
		{name: "fragmented_over_limit", wire: join(frame(false, 1, []byte("12345")), frame(true, 0, []byte("6789"))), failure: true, limit: true},
		{name: "frame_header_over_limit_without_body", wire: []byte{0x81, 126, 1, 0}, failure: true, limit: true, header: true},
		{name: "orphan_continuation", wire: frame(true, 0, []byte("x")), failure: true},
		{name: "nested_data", wire: join(frame(false, 1, []byte("x")), frame(true, 1, []byte("y"))), failure: true},
		{name: "fragmented_ping", wire: frame(false, 9, []byte("p")), failure: true},
		{name: "ping_between_fragments", wire: join(frame(false, 1, []byte("ab")), frame(true, 9, []byte("p")), frame(true, 0, []byte("cd")), good), want: "abcd", pong: true},
		{name: "unsolicited_pong", wire: join(frame(true, 10, []byte("p")), frame(true, 1, []byte("ok")), good), want: "ok"},
		{name: "close_normal_reason", wire: frame(true, 8, []byte{3, 232, 'b', 'y', 'e'}), failure: true},
		{name: "close_invalid_code", wire: frame(true, 8, []byte{3, 237}), failure: true},
		{name: "close_invalid_utf8_reason", wire: frame(true, 8, []byte{3, 232, 255}), failure: true},
		{name: "binary", wire: join(frame(true, 2, []byte("x")), good), failure: true},
		{name: "text_invalid_utf8", wire: join(frame(true, 1, []byte{255}), good), failure: true},
		{name: "server_masked", wire: []byte{0x81, 0x81, 1, 2, 3, 4, 'x' ^ 1}, failure: true, masked: true},
	}
	for _, tc := range cases {
		for _, backend := range []string{"owned", "gorilla", "coder"} {
			for _, layer := range []string{"raw", "adapter"} {
				t.Run(tc.name+"/"+backend+"/"+layer, func(t *testing.T) {
					url, done := threeWireServer(t, tc.wire)
					c, e := threeWireDial(t, backend, layer, url, nil, 8)
					if e != nil {
						t.Fatal(e)
					}
					defer c.close()
					body, first := c.read()
					difference := ""
					rawPayload := layer == "raw" && backend != "owned" && (tc.name == "binary" || tc.name == "text_invalid_utf8")
					if rawPayload {
						difference = "raw library delivers payload; MessageConn adapter enforces text contract"
						if first != nil {
							t.Errorf("raw payload acceptance changed: %v", first)
						}
					} else if backend == "coder" && tc.masked {
						// coder v1.8.15 read.go only unmasks when !c.client:
						// acceptance also leaves the server's masked byte encoded.
						difference = "coder accepts server masking and delivers undecoded payload 0x79 instead of 0x78"
						if first != nil || len(body) != 1 || body[0] != ('x'^1) {
							t.Errorf("known masking difference changed: body=%q err=%v", body, first)
						}
					} else if tc.failure {
						if first == nil {
							t.Errorf("invalid wire delivered %q", body)
						}
					} else if first != nil || string(body) != tc.want {
						t.Errorf("body=%q err=%v, want %q", body, first, tc.want)
					}
					var second error
					var next []byte
					if !tc.masked {
						next, second = c.read()
						if (!tc.failure || rawPayload) && (second != nil || string(next) != "next") {
							t.Errorf("healthy continuation: %q %v", next, second)
						}
						if tc.failure && !rawPayload && second == nil {
							t.Errorf("failed connection delivered subsequent message %q", next)
						}
					}
					if backend == "coder" && tc.header {
						difference = "coder waits for absent body until transport deadline"
						var ne net.Error
						if !errors.As(first, &ne) || !ne.Timeout() {
							t.Errorf("expected header-only timeout, got %v", first)
						}
					}
					if tc.limit && layer == "adapter" && !tc.header && !errors.Is(first, transport.ErrBodyTooLarge) {
						t.Errorf("missing caller body-too-large sentinel: %v", first)
					}
					outcome, writeErr := c.write()
					if (!tc.failure || rawPayload) && writeErr != nil {
						t.Errorf("healthy connection write failed: %v", writeErr)
					}
					c.close()
					peer := <-done
					if tc.pong {
						found := false
						for _, f := range peer.Frames {
							if f == "opcode=10 payload=70" {
								found = true
							}
						}
						if !found {
							t.Errorf("missing actual pong: %+v", peer)
						}
					}
					if tc.name == "close_normal_reason" {
						found := false
						for _, f := range peer.Frames {
							if strings.HasPrefix(f, "opcode=8 payload=03e8") {
								found = true
							}
						}
						if !found {
							t.Errorf("missing actual normal close acknowledgement: %+v", peer)
						}
					}
					if tc.name == "close_invalid_utf8_reason" {
						wantReply := "opcode=8 payload=03ef"
						if backend == "gorilla" {
							wantReply = "opcode=8 payload=03ea"
						}
						if backend == "coder" {
							// A close error is not necessarily protocol rejection. This
							// version accepts the bad reason as normal and echoes it.
							difference = "coder accepts invalid close-reason UTF-8 as normal closure and echoes invalid bytes"
							wantReply = "opcode=8 payload=03e8ff"
							if coder.CloseStatus(first) != coder.StatusNormalClosure {
								t.Errorf("known close-reason acceptance changed: %v", first)
							}
						}
						found := false
						for _, f := range peer.Frames {
							if strings.HasPrefix(f, wantReply) {
								found = true
							}
						}
						if !found {
							t.Errorf("close-reason disposition: want %s, got %+v", wantReply, peer)
						}
					}
					rejection := "none"
					if first != nil {
						rejection = "frame_protocol"
						if tc.limit {
							rejection = "message_limit"
						}
						if tc.name == "close_normal_reason" {
							rejection = "peer_close"
						}
						if layer == "adapter" && backend != "owned" && (tc.name == "binary" || tc.name == "text_invalid_utf8") {
							rejection = "message_adapter"
						}
					}
					if tc.header && backend == "coder" {
						rejection = "transport_deadline"
					}
					if tc.name == "close_invalid_utf8_reason" && backend == "coder" {
						rejection = "peer_close_not_protocol_rejection"
					}
					observation := map[string]any{"backend": backend, "layer": layer, "case": tc.name, "rejection_layer": rejection, "expected_difference": difference, "body": fmt.Sprintf("%x", body), "read_error": fmt.Sprint(first), "body_too_large": errors.Is(first, transport.ErrBodyTooLarge), "connection_closed": errors.Is(first, transport.ErrConnectionClosed), "next_read_error": fmt.Sprint(second), "write_outcome": outcome, "write_error": fmt.Sprint(writeErr), "retirement": map[string]any{"next_read_failed": second != nil, "next_read_attempted": !tc.masked, "write_failed": writeErr != nil, "physical_socket_closed_before_cleanup": "not_observed"}, "peer": peer}
					encoded, _ := json.Marshal(observation)
					t.Log(string(encoded))
				})
			}
		}
	}
}

func TestThreeWireTLSAndRedirect(t *testing.T) {
	// Identical trust roots and ServerName overrides reach each real dialer.
	s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/redirect" {
			http.Redirect(w, r, "/socket", http.StatusTemporaryRedirect)
			return
		}
		c, rw, e := w.(http.Hijacker).Hijack()
		if e != nil {
			return
		}
		defer c.Close()
		_, _ = fmt.Fprintf(rw, "HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: %s\r\n\r\n", secWebSocketAccept(r.Header.Get("Sec-WebSocket-Key")))
		_ = rw.Flush()
		// Client closure, not a sleep, releases this handler.
		_, _ = io.Copy(io.Discard, rw)
	}))
	defer s.Close()
	roots := x509.NewCertPool()
	roots.AddCert(s.Certificate())
	for _, tc := range []struct {
		name, path string
		cfg        *tls.Config
		accept     bool
	}{
		{"trusted", "/socket", &tls.Config{RootCAs: roots}, true},
		{"untrusted", "/socket", &tls.Config{RootCAs: x509.NewCertPool()}, false},
		{"hostname_mismatch", "/socket", &tls.Config{RootCAs: roots, ServerName: "wrong.invalid"}, false},
		{"redirect_rejected", "/redirect", &tls.Config{RootCAs: roots}, false},
	} {
		for _, backend := range []string{"owned", "gorilla", "coder"} {
			t.Run(tc.name+"/"+backend, func(t *testing.T) {
				c, e := threeWireDial(t, backend, "raw", "wss"+strings.TrimPrefix(s.URL, "https")+tc.path, tc.cfg.Clone(), 8)
				if e == nil {
					c.close()
				}
				if (e == nil) != tc.accept {
					t.Errorf("accepted=%v want=%v: %v", e == nil, tc.accept, e)
				}
				layer := "none"
				if e != nil {
					layer = "handshake"
				}
				b, _ := json.Marshal(map[string]any{"case": tc.name, "backend": backend, "rejection_layer": layer, "error": fmt.Sprint(e), "handshake_sentinel": errors.Is(e, errHandshakeRejected)})
				t.Log(string(b))
			})
		}
	}
}

// No extension or subprotocol is offered by any client. A successful Gorilla
// upgrade here is a recorded acceptance difference, not protocol equivalence.
func TestThreeWireUnrequestedNegotiation(t *testing.T) {
	for _, tc := range []struct {
		name, header  string
		gorillaAccept bool
	}{
		{"extension", "Sec-WebSocket-Extensions: ethguard-probe\r\n", true},
		{"compression_missing_parameters", "Sec-WebSocket-Extensions: permessage-deflate\r\n", false},
		{"subprotocol", "Sec-WebSocket-Protocol: unsolicited\r\n", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				c, rw, err := w.(http.Hijacker).Hijack()
				if err != nil {
					return
				}
				defer c.Close()
				_ = c.SetDeadline(time.Now().Add(2 * time.Second))
				_, _ = fmt.Fprintf(rw, "HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: %s\r\n%s\r\n", secWebSocketAccept(r.Header.Get("Sec-WebSocket-Key")), tc.header)
				_ = rw.Flush()
			}))
			defer s.Close()
			for _, backend := range []string{"owned", "gorilla", "coder"} {
				for _, layer := range []string{"raw", "adapter"} {
					t.Run(backend+"/"+layer, func(t *testing.T) {
						c, err := threeWireDial(t, backend, layer, "ws"+strings.TrimPrefix(s.URL, "http"), nil, 8)
						if err == nil {
							c.close()
						}
						wantAccept := backend == "gorilla" && tc.gorillaAccept
						if (err == nil) != wantAccept {
							t.Errorf("accepted=%v want=%v: %v", err == nil, wantAccept, err)
						}
						rejection := "handshake"
						if err == nil {
							rejection = "none"
						}
						b, _ := json.Marshal(map[string]any{"case": "unrequested_" + tc.name, "backend": backend, "layer": layer, "accepted": err == nil, "rejection_layer": rejection, "error": fmt.Sprint(err), "handshake_sentinel": errors.Is(err, errHandshakeRejected), "expected_difference": "Gorilla accepts unknown extension/subprotocol but rejects malformed compression negotiation"})
						t.Log(string(b))
					})
				}
			}
		})
	}
}
