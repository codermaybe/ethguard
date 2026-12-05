package coder_test

import (
	"context"
	"github.com/codermaybe/ethguard/internal/sources/transport/jsonrpc/streamrpc"
	"github.com/codermaybe/ethguard/internal/sources/transport/wss/adapters/native"
	"github.com/codermaybe/ethguard/internal/verification/testkit/wsscontract"
	"github.com/gorilla/websocket"
	"net"
	"net/http"
	"testing"
	"time"
)

const (
	DefaultReadLimit        = native.DefaultReadLimit
	maxWriteWait            = 30 * time.Second
	controlWriteTimeout     = 5 * time.Second
	opContinuation          = 0
	opText                  = 1
	opBinary                = 2
	opClose                 = 8
	opPing                  = 9
	opPong                  = 10
	closeProtocolError      = 1002
	closeInvalidPayloadData = 1007
	closeMessageTooBig      = 1009
)

func contractSuite(name string) wsscontract.ContractSuite {
	return wsscontract.ContractSuite{Name: name, Factory: func(t *testing.T, raw net.Conn, limit int64) streamrpc.MessageConn {
		if name == "coder" {
			tr := &http.Transport{DialContext: func(context.Context, string, string) (net.Conn, error) { return raw, nil }}
			t.Cleanup(tr.CloseIdleConnections)
			conn, err := dialCoderMessageContract(t.Context(), "ws://message-contract.invalid/", &http.Client{Transport: tr, CheckRedirect: rejectCoderMessageContractRedirect})
			if err != nil {
				t.Fatalf("coder pipe handshake: %v", err)
			}
			return newCoderMessageConn(conn, limit)
		}
		dialer := websocket.Dialer{HandshakeTimeout: 5 * time.Second, NetDialContext: func(context.Context, string, string) (net.Conn, error) { return raw, nil }}
		conn, response, err := dialer.DialContext(t.Context(), "ws://message-contract.invalid/", nil)
		if response != nil && response.Body != nil {
			// Gorilla's successful response body is an empty reader, separate from Conn.
			defer func() { _ = response.Body.Close() }()
		}
		if err != nil {
			t.Fatalf("Gorilla pipe handshake: %v", err)
		}
		return newGorillaMessageConn(conn, limit)
	}}
}
func TestMessageConnConsumerContract(t *testing.T) {
	for _, name := range []string{"gorilla", "coder"} {
		contractSuite(name).TestMessageConnConsumerContract(t)
	}
}
func TestMessageConnReadsOwnCompleteText(t *testing.T) {
	for _, name := range []string{"gorilla", "coder"} {
		contractSuite(name).TestMessageConnReadsOwnCompleteText(t)
	}
}
func TestMessageConnRejectsNonTextAndOversizeWithoutPartialDelivery(t *testing.T) {
	for _, name := range []string{"gorilla", "coder"} {
		contractSuite(name).TestMessageConnRejectsNonTextAndOversizeWithoutPartialDelivery(t)
	}
}
func TestMessageConnRejectsDeclaredOversizeBeforePayload(t *testing.T) {
	for _, name := range []string{"gorilla"} {
		contractSuite(name).TestMessageConnRejectsDeclaredOversizeBeforePayload(t)
	}
}
