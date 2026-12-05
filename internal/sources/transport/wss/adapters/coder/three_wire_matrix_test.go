package coder_test

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/http"
	"testing"
	"time"

	coder "github.com/coder/websocket"
	"github.com/codermaybe/ethguard/internal/sources/transport/jsonrpc/streamrpc"
	"github.com/codermaybe/ethguard/internal/sources/transport/wss/adapters/native"
	"github.com/codermaybe/ethguard/internal/verification/testkit/wsscontract"
	"github.com/gorilla/websocket"
)

func externalWireSuite() wsscontract.WireSuite {
	return wsscontract.WireSuite{
		Backends:          []string{"gorilla", "coder"},
		Dial:              threeWireDial,
		HandshakeRejected: func(err error) bool { var rejected *native.HandshakeError; return errors.As(err, &rejected) },
		CloseStatus:       func(err error) int { return int(coder.CloseStatus(err)) },
	}
}

func threeWireDial(t *testing.T, backend, layer, endpoint string, cfg *tls.Config, limit int64) (wsscontract.WireClient, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	switch backend {
	case "gorilla":
		d := websocket.Dialer{TLSClientConfig: cfg, HandshakeTimeout: time.Second}
		c, resp, err := d.DialContext(ctx, endpoint, nil)
		if resp != nil && resp.Body != nil {
			defer func() { _ = resp.Body.Close() }()
		}
		if err != nil {
			return wsscontract.WireClient{}, err
		}
		c.SetReadLimit(limit)
		_ = c.SetReadDeadline(time.Now().Add(400 * time.Millisecond))
		if layer == "adapter" {
			return threeWireAdapter(newGorillaMessageConn(c, limit)), nil
		}
		return wsscontract.WireClient{
			Read:  func() ([]byte, error) { _, b, e := c.ReadMessage(); return b, e },
			Write: func() (string, error) { e := c.WriteMessage(websocket.TextMessage, []byte("probe")); return "raw", e },
			Close: func() { _ = c.Close() },
		}, nil
	case "coder":
		var raw net.Conn
		tr := &http.Transport{TLSClientConfig: cfg, DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
			c, e := (&net.Dialer{}).DialContext(ctx, network, address)
			raw = c
			return c, e
		}}
		hc := &http.Client{Transport: tr, CheckRedirect: rejectCoderMessageContractRedirect}
		c, resp, err := coder.Dial(ctx, endpoint, &coder.DialOptions{HTTPClient: hc, CompressionMode: coder.CompressionDisabled})
		if err != nil {
			tr.CloseIdleConnections()
			if resp != nil && resp.Body != nil {
				_ = resp.Body.Close()
			}
			return wsscontract.WireClient{}, err
		}
		c.SetReadLimit(limit)
		_ = raw.SetReadDeadline(time.Now().Add(400 * time.Millisecond))
		if layer == "adapter" {
			return threeWireAdapter(newCoderMessageConn(c, limit)), nil
		}
		return wsscontract.WireClient{
			Read: func() ([]byte, error) { _, b, e := c.Read(t.Context()); return b, e },
			Write: func() (string, error) {
				ctx, cancel := context.WithTimeout(t.Context(), time.Second)
				defer cancel()
				e := c.Write(ctx, coder.MessageText, []byte("probe"))
				return "raw", e
			},
			Close: func() { _ = c.CloseNow(); tr.CloseIdleConnections() },
		}, nil
	}
	panic("unknown backend")
}

func threeWireAdapter(c streamrpc.MessageConn) wsscontract.WireClient {
	return wsscontract.WireClient{
		Read: c.ReadMessage,
		Write: func() (string, error) {
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			o, e := c.WriteMessage(ctx, []byte("probe"))
			return fmt.Sprint(o), e
		},
		Close: func() { _ = c.Close() },
	}
}

func TestThreeWireFrames(t *testing.T)         { externalWireSuite().TestThreeWireFrames(t) }
func TestThreeWireTLSAndRedirect(t *testing.T) { externalWireSuite().TestThreeWireTLSAndRedirect(t) }
func TestThreeWireUnrequestedNegotiation(t *testing.T) {
	externalWireSuite().TestThreeWireUnrequestedNegotiation(t)
}
