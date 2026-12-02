package native

import (
	"bufio"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"github.com/codermaybe/ethguard/internal/sources/transport/jsonrpc/streamrpc"
	"github.com/codermaybe/ethguard/internal/verification/testkit/wsscontract"
	"net"
	"strings"
	"testing"
	"time"
)

func nativeContractSuite() wsscontract.ContractSuite {
	return wsscontract.ContractSuite{Name: "owned", Factory: func(t *testing.T, raw net.Conn, limit int64) streamrpc.MessageConn {
		if limit <= 0 {
			limit = DefaultReadLimit
		}
		return newConn(&handshakeResult{conn: raw, br: bufio.NewReader(raw)}, limit)
	}}
}
func TestMessageConnConsumerContract(t *testing.T) {
	nativeContractSuite().TestMessageConnConsumerContract(t)
}
func TestMessageConnReadsOwnCompleteText(t *testing.T) {
	nativeContractSuite().TestMessageConnReadsOwnCompleteText(t)
}
func TestMessageConnRejectsNonTextAndOversizeWithoutPartialDelivery(t *testing.T) {
	nativeContractSuite().TestMessageConnRejectsNonTextAndOversizeWithoutPartialDelivery(t)
}
func TestMessageConnRejectsDeclaredOversizeBeforePayload(t *testing.T) {
	nativeContractSuite().TestMessageConnRejectsDeclaredOversizeBeforePayload(t)
}

func nativeWireSuite() wsscontract.WireSuite {
	return wsscontract.WireSuite{
		Backends:          []string{"owned"},
		HandshakeRejected: func(err error) bool { return errors.Is(err, errHandshakeRejected) },
		CloseStatus:       func(error) int { return -1 },
		Dial: func(t *testing.T, backend, layer, url string, cfg *tls.Config, limit int64) (wsscontract.WireClient, error) {
			ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
			defer cancel()

			h, err := dialWebSocket(ctx, url, dialOptions{handshakeTimeout: time.Second, tlsConfig: cfg})
			if err != nil {
				return wsscontract.WireClient{}, err
			}
			c := newConn(h, limit)
			// A real transport deadline bounds intentionally incomplete frames. This is
			// not a guessed sleep: the header-only test specifically observes timeout.
			_ = c.SetReadDeadline(time.Now().Add(400 * time.Millisecond))
			return wsscontract.WireClient{Read: c.ReadMessage, Write: func() (string, error) { o, e := c.WriteMessage(t.Context(), []byte("probe")); return fmt.Sprint(o), e }, Close: func() { _ = c.Close() }}, nil
		},
	}
}
func TestThreeWireFrames(t *testing.T)         { nativeWireSuite().TestThreeWireFrames(t) }
func TestThreeWireTLSAndRedirect(t *testing.T) { nativeWireSuite().TestThreeWireTLSAndRedirect(t) }
func TestThreeWireUnrequestedNegotiation(t *testing.T) {
	nativeWireSuite().TestThreeWireUnrequestedNegotiation(t)
}
func nativeExperimentClass(err error) string {
	var handshake *HandshakeError
	if errors.As(err, &handshake) {
		switch handshake.StatusCode {
		case 401, 403:
			return fmt.Sprintf("http-auth-%d", handshake.StatusCode)
		case 407:
			return "http-proxy-auth-407"
		case 429:
			return "http-rate-limit-429"
		default:
			return fmt.Sprintf("http-upgrade-%d", handshake.StatusCode)
		}
	}
	if errors.Is(err, ErrFrameTooLarge) {
		return "read-limit"
	}
	var closeErr CloseError
	if errors.As(err, &closeErr) {
		return fmt.Sprintf("peer-close-%d", closeErr.Code)
	}
	if errors.Is(err, ErrFrameProtocol) {
		return "websocket-protocol"
	}
	return ""
}

func nativeBackendSuite() *wsscontract.BackendSuite {
	suite := &wsscontract.BackendSuite{Backends: []string{"owned"}, ExtraClassify: nativeExperimentClass}
	suite.InteropDial = func(ctx context.Context, cfg wsscontract.DialConfig) (streamrpc.MessageConn, string) {
		if cfg.Proxy != nil {
			return nil, "unsupported-proxy"
		}
		result, err := dialWebSocket(ctx, cfg.Endpoint, dialOptions{handshakeTimeout: wsscontract.InteropTimeout, tlsConfig: cfg.TLS})
		if err != nil {
			return nil, suite.Class(err)
		}
		return newConn(result, wsscontract.InteropLimit), "tls-verified-upgrade"
	}
	suite.SoakDial = func(ctx context.Context, cfg wsscontract.DialConfig) (streamrpc.MessageConn, string, wsscontract.SoakDialEvidence) {
		evidence := suite.UnknownPhases("production-adapter-error-wrappers-no-phase-timing")
		result, err := dialWebSocket(ctx, cfg.Endpoint, dialOptions{handshakeTimeout: wsscontract.SoakBudget, tlsConfig: cfg.TLS})
		complete := wsscontract.SoakPhase{State: "completed-unmeasured", MS: -1}
		if err == nil {
			evidence.TCP, evidence.TLS, evidence.Upgrade = complete, complete, complete
			return newConn(result, wsscontract.InteropLimit), "ok", evidence
		}
		evidence.Failure = "tcp-or-tls-or-upgrade"
		// Inspect only locally; error text may contain authorized path/query data
		// and must never be included in logs or assertion messages.
		text := err.Error()
		class := suite.Class(err)
		switch {
		case strings.Contains(text, "wss: dial tcp") || class == "dns" || class == "connect":
			evidence.Failure = "tcp"
			evidence.TCP.State = "failed-unmeasured"
		case strings.Contains(text, "wss: tls handshake") || strings.HasPrefix(class, "tls-"):
			evidence.Failure, evidence.TCP = "tls", complete
			evidence.TLS.State = "failed-unmeasured"
		case strings.Contains(text, "wss: write upgrade request"), strings.Contains(text, "wss: read handshake response"), strings.HasPrefix(class, "http-"):
			evidence.Failure, evidence.TCP, evidence.TLS = "upgrade", complete, complete
			evidence.Upgrade.State = "failed-unmeasured"
		}
		return nil, class, evidence
	}
	return suite
}
func TestBackendInteropLocal(t *testing.T)     { nativeBackendSuite().TestBackendInteropLocal(t) }
func TestBackendSoakHarnessLocal(t *testing.T) { nativeBackendSuite().TestBackendSoakHarnessLocal(t) }

func TestBackendPoolAndSubscriptionOwnerRecoverSocketCut(t *testing.T) {
	nativeBackendSuite().TestBackendPoolAndSubscriptionOwnerRecoverSocketCut(t)
}
