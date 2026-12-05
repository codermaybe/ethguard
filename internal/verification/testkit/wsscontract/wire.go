package wsscontract

import (
	"crypto/tls"
	"crypto/x509"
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

	"github.com/codermaybe/ethguard/internal/sources/transport"
	"github.com/codermaybe/ethguard/internal/verification/testkit/wstest"
)

// This is a wire qualification matrix, not a claim that the libraries have the
// same protocol policy. Raw rows retain library errors; adapter rows additionally
// expose MessageConn's caller-visible sentinels and write outcomes.
type WireClient struct {
	Read  func() ([]byte, error)
	Write func() (string, error)
	Close func()
}

type WireSuite struct {
	Backends          []string
	Dial              func(*testing.T, string, string, string, *tls.Config, int64) (WireClient, error)
	HandshakeRejected func(error) bool
	CloseStatus       func(error) int
}

type threeWirePeerResult struct {
	Frames []string `json:"frames"`
	Error  string   `json:"error,omitempty"`
}

// The peer drains actual client control frames, including masked payloads. It
// never synthesizes a pong/close observation from a library callback.

func (s WireSuite) threeWireServer(t *testing.T, wire []byte) (string, <-chan threeWirePeerResult) {
	t.Helper()
	done := make(chan threeWirePeerResult, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, rw, e := w.(http.Hijacker).Hijack()
		if e != nil {
			done <- threeWirePeerResult{Error: e.Error()}
			return
		}
		defer func() { _ = c.Close() }()
		_ = c.SetDeadline(time.Now().Add(3 * time.Second))
		_, e = fmt.Fprintf(rw, "HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: %s\r\n\r\n", wstest.Accept(r.Header.Get("Sec-WebSocket-Key")))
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
			observed, readErr := wstest.NewFrameReader(rw.Reader, 4096).ReadFrame()
			op, body, e = observed.Opcode, observed.Payload, readErr
			if e == nil {
				result.Frames = append(result.Frames, fmt.Sprintf("opcode=%d payload=%x", op, body))
			}
		}
		if e != nil && !errors.Is(e, io.EOF) {
			result.Error = e.Error()
		}
		done <- result
	}))
	t.Cleanup(server.Close)
	return "ws" + strings.TrimPrefix(server.URL, "http"), done
}

func (s WireSuite) TestThreeWireFrames(t *testing.T) {
	frame := wstest.ServerFrame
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
		for _, backend := range s.Backends {
			for _, layer := range []string{"raw", "adapter"} {
				t.Run(tc.name+"/"+backend+"/"+layer, func(t *testing.T) {
					url, done := s.threeWireServer(t, tc.wire)
					c, e := s.Dial(t, backend, layer, url, nil, 8)
					if e != nil {
						t.Fatal(e)
					}
					defer c.Close()
					body, first := c.Read()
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
						next, second = c.Read()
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
					outcome, writeErr := c.Write()
					if (!tc.failure || rawPayload) && writeErr != nil {
						t.Errorf("healthy connection write failed: %v", writeErr)
					}
					c.Close()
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
							if s.CloseStatus(first) != 1000 {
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

func (s WireSuite) TestThreeWireTLSAndRedirect(t *testing.T) {
	// Identical trust roots and ServerName overrides reach each real dialer.
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/redirect" {
			http.Redirect(w, r, "/socket", http.StatusTemporaryRedirect)
			return
		}
		c, rw, e := w.(http.Hijacker).Hijack()
		if e != nil {
			return
		}
		defer func() { _ = c.Close() }()
		_, _ = fmt.Fprintf(rw, "HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: %s\r\n\r\n", wstest.Accept(r.Header.Get("Sec-WebSocket-Key")))
		_ = rw.Flush()
		// Client closure, not a sleep, releases this handler.
		_, _ = io.Copy(io.Discard, rw)
	}))
	defer server.Close()
	roots := x509.NewCertPool()
	roots.AddCert(server.Certificate())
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
		for _, backend := range s.Backends {
			t.Run(tc.name+"/"+backend, func(t *testing.T) {
				c, e := s.Dial(t, backend, "raw", "wss"+strings.TrimPrefix(server.URL, "https")+tc.path, tc.cfg.Clone(), 8)
				if e == nil {
					c.Close()
				}
				if (e == nil) != tc.accept {
					t.Errorf("accepted=%v want=%v: %v", e == nil, tc.accept, e)
				}
				layer := "none"
				if e != nil {
					layer = "handshake"
				}
				b, _ := json.Marshal(map[string]any{"case": tc.name, "backend": backend, "rejection_layer": layer, "error": fmt.Sprint(e), "handshake_sentinel": s.HandshakeRejected(e)})
				t.Log(string(b))
			})
		}
	}
}

// No extension or subprotocol is offered by any client. A successful Gorilla
// upgrade here is a recorded acceptance difference, not protocol equivalence.
func (s WireSuite) TestThreeWireUnrequestedNegotiation(t *testing.T) {
	for _, tc := range []struct {
		name, header  string
		gorillaAccept bool
	}{
		{"extension", "Sec-WebSocket-Extensions: ethguard-probe\r\n", true},
		{"compression_missing_parameters", "Sec-WebSocket-Extensions: permessage-deflate\r\n", false},
		{"subprotocol", "Sec-WebSocket-Protocol: unsolicited\r\n", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				c, rw, err := w.(http.Hijacker).Hijack()
				if err != nil {
					return
				}
				defer func() { _ = c.Close() }()
				_ = c.SetDeadline(time.Now().Add(2 * time.Second))
				_, _ = fmt.Fprintf(rw, "HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: %s\r\n%s\r\n", wstest.Accept(r.Header.Get("Sec-WebSocket-Key")), tc.header)
				_ = rw.Flush()
			}))
			defer server.Close()
			for _, backend := range s.Backends {
				for _, layer := range []string{"raw", "adapter"} {
					t.Run(backend+"/"+layer, func(t *testing.T) {
						c, err := s.Dial(t, backend, layer, "ws"+strings.TrimPrefix(server.URL, "http"), nil, 8)
						if err == nil {
							c.Close()
						}
						wantAccept := backend == "gorilla" && tc.gorillaAccept
						if (err == nil) != wantAccept {
							t.Errorf("accepted=%v want=%v: %v", err == nil, wantAccept, err)
						}
						rejection := "handshake"
						if err == nil {
							rejection = "none"
						}
						b, _ := json.Marshal(map[string]any{"case": "unrequested_" + tc.name, "backend": backend, "layer": layer, "accepted": err == nil, "rejection_layer": rejection, "error": fmt.Sprint(err), "handshake_sentinel": s.HandshakeRejected(err), "expected_difference": "Gorilla accepts unknown extension/subprotocol but rejects malformed compression negotiation"})
						t.Log(string(b))
					})
				}
			}
		})
	}
}
