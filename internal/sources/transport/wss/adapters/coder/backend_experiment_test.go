package coder_test

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	coder "github.com/coder/websocket"
	"github.com/codermaybe/ethguard/internal/sources/transport/jsonrpc/streamrpc"
	"github.com/codermaybe/ethguard/internal/sources/transport/wss/adapters/native"
	"github.com/codermaybe/ethguard/internal/verification/testkit/wsscontract"
	"net/http"
	"net/http/httptrace"
	"strings"
	"sync"
	"testing"
	"time"
)

func externalExperimentClass(err error) string {
	var handshake *native.HandshakeError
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
	if errors.Is(err, native.ErrFrameTooLarge) {
		return "read-limit"
	}
	var closeErr native.CloseError
	if errors.As(err, &closeErr) {
		return fmt.Sprintf("peer-close-%d", closeErr.Code)
	}
	if errors.Is(err, native.ErrFrameProtocol) {
		return "websocket-protocol"
	}
	if code := coder.CloseStatus(err); code != -1 {
		return fmt.Sprintf("peer-close-%d", code)
	}
	return ""
}

func externalBackendSuite(backends ...string) *wsscontract.BackendSuite {
	suite := &wsscontract.BackendSuite{Backends: backends, ExtraClassify: externalExperimentClass}
	suite.InteropDial = func(ctx context.Context, cfg wsscontract.DialConfig) (streamrpc.MessageConn, string) {
		if cfg.Backend == "owned" {
			if cfg.Proxy != nil {
				return nil, "unsupported-proxy"
			}
			result, err := native.DialRaw(ctx, cfg.Endpoint, wsscontract.InteropTimeout, wsscontract.InteropLimit)
			if err != nil {
				return nil, suite.Class(err)
			}
			return result, "tls-verified-upgrade"
		}
		httpTransport := http.DefaultTransport.(*http.Transport).Clone()
		httpTransport.Proxy = cfg.Proxy
		httpTransport.TLSClientConfig = cfg.TLS
		httpTransport.TLSHandshakeTimeout = wsscontract.InteropTimeout
		httpTransport.ResponseHeaderTimeout = wsscontract.InteropTimeout
		defer httpTransport.CloseIdleConnections()
		client := &http.Client{
			Transport: httpTransport,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		}
		conn, response, err := coder.Dial(ctx, cfg.Endpoint, &coder.DialOptions{HTTPClient: client}) //nolint:bodyclose // coder v1.8.15 owns the response body: failure closes it; success transfers it to Conn and returns nil Body.
		if err != nil {
			if response != nil && response.StatusCode != http.StatusSwitchingProtocols {
				return nil, suite.HTTPClass(response.StatusCode)
			}
			return nil, suite.Class(err)
		}
		return newCoderMessageConn(conn, wsscontract.InteropLimit), "tls-verified-upgrade"
	}
	suite.SoakDial = func(ctx context.Context, cfg wsscontract.DialConfig) (streamrpc.MessageConn, string, wsscontract.SoakDialEvidence) {
		if cfg.Backend == "owned" {
			evidence := suite.UnknownPhases("production-adapter-error-wrappers-no-phase-timing")
			result, err := native.DialRaw(ctx, cfg.Endpoint, wsscontract.SoakBudget, wsscontract.InteropLimit)
			complete := wsscontract.SoakPhase{State: "completed-unmeasured", MS: -1}
			if err == nil {
				evidence.TCP, evidence.TLS, evidence.Upgrade = complete, complete, complete
				return result, "ok", evidence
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

		evidence := suite.UnknownPhases("coder-production-library-httptrace-test-adapter")
		var mu sync.Mutex
		var tcpStart, tlsStart, upgradeStart time.Time
		trace := &httptrace.ClientTrace{
			ConnectStart: func(_, _ string) {
				mu.Lock()
				defer mu.Unlock()
				if tcpStart.IsZero() {
					tcpStart = time.Now()
				}
				evidence.TCP.State = "started"
			},
			ConnectDone: func(_, _ string, err error) {
				mu.Lock()
				defer mu.Unlock()
				evidence.TCP = wsscontract.SoakPhase{State: "completed", MS: time.Since(tcpStart).Milliseconds()}
				if err != nil {
					evidence.TCP.State = "attempt-failed"
				}
			},
			TLSHandshakeStart: func() {
				mu.Lock()
				defer mu.Unlock()
				tlsStart = time.Now()
				evidence.TLS.State = "started"
			},
			TLSHandshakeDone: func(_ tls.ConnectionState, err error) {
				mu.Lock()
				defer mu.Unlock()
				evidence.TLS = wsscontract.SoakPhase{State: "completed", MS: time.Since(tlsStart).Milliseconds()}
				if err != nil {
					evidence.TLS.State = "failed"
				} else {
					upgradeStart = time.Now()
				}
			},
			WroteRequest: func(info httptrace.WroteRequestInfo) {
				mu.Lock()
				defer mu.Unlock()
				if upgradeStart.IsZero() {
					upgradeStart = time.Now()
				}
				evidence.Upgrade.State = "request-written"
				if info.Err != nil {
					evidence.Upgrade.State = "request-write-failed"
				}
			},
			GotFirstResponseByte: func() {
				mu.Lock()
				defer mu.Unlock()
				evidence.Upgrade.State = "response-started"
			},
		}
		httpTransport := http.DefaultTransport.(*http.Transport).Clone()
		httpTransport.Proxy = nil // Never silently exercise an ambient proxy.
		httpTransport.TLSClientConfig = cfg.TLS
		httpTransport.TLSHandshakeTimeout = wsscontract.SoakBudget
		httpTransport.ResponseHeaderTimeout = wsscontract.SoakBudget
		defer httpTransport.CloseIdleConnections()
		client := &http.Client{Transport: httpTransport, CheckRedirect: rejectCoderMessageContractRedirect}
		conn, response, err := coder.Dial(httptrace.WithClientTrace(ctx, trace), cfg.Endpoint, &coder.DialOptions{ //nolint:bodyclose // coder v1.8.15 owns the response body and transfers the upgraded stream to Conn.
			HTTPClient: client, CompressionMode: coder.CompressionDisabled,
		})
		mu.Lock()
		defer mu.Unlock()
		if !upgradeStart.IsZero() {
			evidence.Upgrade.MS = time.Since(upgradeStart).Milliseconds()
		}
		if err == nil {
			evidence.Upgrade.State = "validated"
			return newCoderMessageConn(conn, wsscontract.InteropLimit), "ok", evidence
		}
		class := suite.Class(err)
		if response != nil && response.StatusCode != http.StatusSwitchingProtocols {
			class = suite.HTTPClass(response.StatusCode)
		}
		switch {
		case evidence.TLS.State == "completed":
			evidence.Failure = "upgrade"
		case evidence.TLS.State != "unobserved":
			evidence.Failure = "tls"
		default:
			evidence.Failure = "dns-or-tcp"
		}
		return nil, class, evidence
	}
	return suite
}
func TestBackendInteropLive(t *testing.T) {
	externalBackendSuite("owned", "coder").TestBackendInteropLive(t)
}
func TestBackendInteropLocal(t *testing.T) { externalBackendSuite("coder").TestBackendInteropLocal(t) }
func TestBackendPairedDialLive(t *testing.T) {
	externalBackendSuite("owned", "coder").TestBackendPairedDialLive(t)
}
func TestBackendLongConnectionLive(t *testing.T) {
	externalBackendSuite("owned", "coder").TestBackendLongConnectionLive(t)
}
func TestBackendSoakHarnessLocal(t *testing.T) {
	externalBackendSuite("coder").TestBackendSoakHarnessLocal(t)
}
func TestBackendOwnerLongConnectionLive(t *testing.T) {
	externalBackendSuite("owned", "coder").TestBackendOwnerLongConnectionLive(t)
}
func TestBackendOwnerSoakLocal(t *testing.T) {
	externalBackendSuite("owned", "coder").TestBackendOwnerSoakLocal(t)
}
func TestBackendPoolAndSubscriptionOwnerRecoverSocketCut(t *testing.T) {
	externalBackendSuite("owned", "coder").TestBackendPoolAndSubscriptionOwnerRecoverSocketCut(t)
}
