package native

// These experiments never select public endpoints. Live inputs are an explicit
// authorization list supplied by the operator; loopback fixtures are harness
// evidence only, not evidence about a provider or real provider authentication.
// Each backend gets the same endpoint, at most two physical connections, three
// eth_chainId calls, one eth_subscribe(newHeads), and a bounded passive window.
// The second connection is a manual dial after local Close, NOT auto-recovery.
// No transaction, replay, retry, throughput test, or automatic reconnect occurs.
//
// Live opt-in (keep secrets in environment, not command-line arguments):
//   ETHGUARD_WSS_INTEROP_LIVE=1
//   ETHGUARD_WSS_ENDPOINTS=<comma-separated authorized unauthenticated WSS URLs>
//   ETHGUARD_WSS_AUTH_ENDPOINTS=<optional separately authorized credential URLs>
//   ETHGUARD_WSS_INTEROP_PROXY=1  (optional; existing HTTPS_PROXY/NO_PROXY only)
//   ETHGUARD_WSS_INTEROP_CHAIN_ID=0x1  (optional expected identity)
//   go test ./internal/transport/wss -run '^TestBackendInteropLive$' -count=1 -v
// Authentication URLs may carry path/query credentials. Missing auth inputs are
// explicitly uncovered, not substituted with synthetic public-provider evidence.
// URL userinfo is rejected by this harness because owned does not send Basic
// Authorization. No endpoint, path, query, credential, payload, or raw error is
// logged. Only positional IDs and finite outcome classifications leave it.
//
// Local-only harness verification:
//   go test ./internal/transport/wss -run '^TestBackendInteropLocal$' -count=1 -v

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	coder "github.com/coder/websocket"
	"github.com/codermaybe/ethguard/internal/transport"
	"github.com/codermaybe/ethguard/internal/transport/streamrpc"
	"github.com/codermaybe/ethguard/rpc"
)

const (
	backendInteropTimeout = 3 * time.Second
	backendInteropLimit   = 1 << 20
)

type backendInteropConfig struct {
	endpoint string
	backend  string
	tls      *tls.Config
	proxy    func(*http.Request) (*url.URL, error)
}

type backendInteropOutcome struct {
	stage string
	class string
}

func backendInteropClass(err error) string {
	if err == nil {
		return "ok"
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "deadline"
	}
	if errors.Is(err, context.Canceled) {
		return "canceled"
	}
	var verification *tls.CertificateVerificationError
	var unknown x509.UnknownAuthorityError
	var hostname x509.HostnameError
	var invalid x509.CertificateInvalidError
	if errors.As(err, &verification) || errors.As(err, &unknown) || errors.As(err, &hostname) || errors.As(err, &invalid) {
		return "tls-certificate"
	}
	var record tls.RecordHeaderError
	if errors.As(err, &record) {
		return "tls-protocol"
	}
	var handshake *HandshakeError
	if errors.As(err, &handshake) {
		return backendInteropHTTPClass(handshake.StatusCode)
	}
	var protocol rpc.ProtocolError
	if errors.As(err, &protocol) {
		return fmt.Sprintf("rpc-error-%d", protocol.ErrorCode())
	}
	if errors.Is(err, transport.ErrBodyTooLarge) || errors.Is(err, ErrFrameTooLarge) {
		return "read-limit"
	}
	if errors.Is(err, transport.ErrNotificationBackpressure) {
		return "notification-backpressure"
	}
	var ownedClose CloseError
	if errors.As(err, &ownedClose) {
		return fmt.Sprintf("peer-close-%d", ownedClose.Code)
	}
	if code := coder.CloseStatus(err); code != -1 {
		return fmt.Sprintf("peer-close-%d", code)
	}
	if errors.Is(err, transport.ErrConnectionClosed) {
		return "connection-closed"
	}
	var dns *net.DNSError
	if errors.As(err, &dns) {
		return "dns"
	}
	var network net.Error
	if errors.As(err, &network) && network.Timeout() {
		return "deadline"
	}
	var operation *net.OpError
	if errors.As(err, &operation) && operation.Op == "dial" {
		return "connect"
	}
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return "peer-eof"
	}
	if errors.Is(err, ErrFrameProtocol) {
		return "websocket-protocol"
	}
	return "transport-or-decode-error"
}

func backendInteropHTTPClass(status int) string {
	switch status {
	case http.StatusUnauthorized, http.StatusForbidden:
		return fmt.Sprintf("http-auth-%d", status)
	case http.StatusProxyAuthRequired:
		return "http-proxy-auth-407"
	case http.StatusTooManyRequests:
		return "http-rate-limit-429"
	default:
		return fmt.Sprintf("http-upgrade-%d", status)
	}
}

// No default HTTP client is used: direct must ignore ambient proxies, and the
// proxy group must use precisely its configured environment-selected proxy.
// Redirects are denied rather than forwarding credentials to another endpoint.
func backendInteropDial(ctx context.Context, cfg backendInteropConfig) (streamrpc.MessageConn, string) {
	if cfg.backend == "owned" {
		if cfg.proxy != nil {
			return nil, "unsupported-proxy"
		}
		result, err := dialWebSocket(ctx, cfg.endpoint, dialOptions{handshakeTimeout: backendInteropTimeout, tlsConfig: cfg.tls})
		if err != nil {
			return nil, backendInteropClass(err)
		}
		return newConn(result, backendInteropLimit), "tls-verified-upgrade"
	}
	httpTransport := http.DefaultTransport.(*http.Transport).Clone()
	httpTransport.Proxy = cfg.proxy
	httpTransport.TLSClientConfig = cfg.tls
	httpTransport.TLSHandshakeTimeout = backendInteropTimeout
	httpTransport.ResponseHeaderTimeout = backendInteropTimeout
	defer httpTransport.CloseIdleConnections()
	client := &http.Client{
		Transport: httpTransport,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	conn, response, err := coder.Dial(ctx, cfg.endpoint, &coder.DialOptions{HTTPClient: client})
	if err != nil {
		if response != nil && response.StatusCode != http.StatusSwitchingProtocols {
			return nil, backendInteropHTTPClass(response.StatusCode)
		}
		return nil, backendInteropClass(err)
	}
	return newCoderMessageConn(conn, backendInteropLimit), "tls-verified-upgrade"
}

func backendInteropChain(ctx context.Context, tr *streamrpc.Transport, expected *big.Int) string {
	callCtx, cancel := context.WithTimeout(ctx, backendInteropTimeout)
	defer cancel()
	chain, err := tr.ChainID(callCtx)
	if err != nil {
		return backendInteropClass(err)
	}
	if chain.Cmp(expected) != 0 {
		return "chain-mismatch"
	}
	return "ok"
}

func backendInteropSession(ctx context.Context, cfg backendInteropConfig, expected *big.Int) []backendInteropOutcome {
	outcomes := make([]backendInteropOutcome, 0, 9)
	record := func(stage, class string) { outcomes = append(outcomes, backendInteropOutcome{stage, class}) }
	dialCtx, cancelDial := context.WithTimeout(ctx, backendInteropTimeout)
	conn, class := backendInteropDial(dialCtx, cfg)
	cancelDial()
	record("tls-upgrade", class)
	if conn == nil {
		return outcomes
	}
	tr := streamrpc.New(conn, streamrpc.Options{})
	defer tr.Close()
	class = backendInteropChain(ctx, tr, expected)
	record("chain-id", class)
	if class == "ok" {
		subCtx, cancelSub := context.WithTimeout(ctx, backendInteropTimeout)
		sub, err := tr.SubscribeBounded(subCtx, transport.NotificationPolicy{
			Messages: 4, Bytes: backendInteropLimit, MaxMessageBytes: backendInteropLimit / 2,
		}, "newHeads")
		cancelSub()
		record("subscribe-new-heads", backendInteropClass(err))
		if err == nil {
			// This is the same transport and socket, while its subscription is live.
			record("chain-id-with-subscription", backendInteropChain(ctx, tr, expected))
			observeCtx, cancelObserve := context.WithTimeout(ctx, backendInteropTimeout)
			class = backendInteropObserve(observeCtx, sub)
			cancelObserve()
			record("finite-observation", class)
			// Close the owner first: no extra unsubscribe request, and no chance
			// to turn local close into an implicit connection restoration.
			tr.Close()
			sub.Unsubscribe()
		}
	}
	tr.Close()
	record("after-local-close", backendInteropChain(ctx, tr, expected))

	// Intentionally create a new owner on a new physical connection. Neither
	// backend nor streamrpc performs this manual step on the caller's behalf.
	redialCtx, cancelRedial := context.WithTimeout(ctx, backendInteropTimeout)
	fresh, redialClass := backendInteropDial(redialCtx, cfg)
	cancelRedial()
	record("manual-redial-tls-upgrade", redialClass)
	if fresh != nil {
		freshTransport := streamrpc.New(fresh, streamrpc.Options{})
		record("manual-redial-chain-id", backendInteropChain(ctx, freshTransport, expected))
		freshTransport.Close()
	}
	return outcomes
}

func backendInteropObserve(ctx context.Context, sub transport.Subscription) string {
	count := 0
	for count < 2 {
		select {
		case event, ok := <-sub.Events():
			if !ok {
				return "notification-stream-ended"
			}
			var head struct {
				Number string `json:"number"`
			}
			err := json.Unmarshal(event.Result, &head)
			if event.Release != nil {
				event.Release()
			}
			if err != nil || head.Number == "" || !strings.HasPrefix(head.Number, "0x") {
				return "invalid-head-notification"
			}
			count++
		case err, ok := <-sub.Err():
			if !ok || err == nil {
				return "notification-stream-ended"
			}
			return backendInteropClass(err)
		case <-ctx.Done():
			if count == 0 {
				return "window-empty-not-proof-of-no-support"
			}
			return "observed-one-head"
		}
	}
	return "observed-two-heads"
}

func backendInteropLog(t *testing.T, outcomes []backendInteropOutcome, requireHeads bool) {
	t.Helper()
	for _, outcome := range outcomes {
		t.Logf("stage=%s class=%s", outcome.stage, outcome.class)
		want := "ok"
		switch outcome.stage {
		case "tls-upgrade", "manual-redial-tls-upgrade":
			want = "tls-verified-upgrade"
		case "after-local-close":
			want = "connection-closed"
		case "finite-observation":
			if outcome.class == "observed-two-heads" || (!requireHeads && (outcome.class == "observed-one-head" || outcome.class == "window-empty-not-proof-of-no-support")) {
				continue
			}
			want = "observed-two-heads"
		}
		if outcome.class != want {
			t.Errorf("stage=%s class=%s", outcome.stage, outcome.class)
		}
	}
}

func backendInteropEndpoints(t *testing.T, key string) []string {
	t.Helper()
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	if len(parts) > 3 {
		t.Fatal("class=endpoint-limit-three-per-group")
	}
	for _, endpoint := range parts {
		u, err := url.Parse(strings.TrimSpace(endpoint))
		if err != nil || u.Scheme != "wss" || u.Hostname() == "" || u.Fragment != "" {
			t.Fatal("class=invalid-wss-input")
		}
		if u.User != nil {
			t.Fatal("class=url-userinfo-unsupported-use-authorized-path-or-query-credentials")
		}
	}
	for i := range parts {
		parts[i] = strings.TrimSpace(parts[i])
	}
	return parts
}

func TestBackendInteropLive(t *testing.T) {
	if os.Getenv("ETHGUARD_WSS_INTEROP_LIVE") != "1" {
		t.Skip("class=live-not-authorized")
	}
	chainText := os.Getenv("ETHGUARD_WSS_INTEROP_CHAIN_ID")
	if chainText == "" {
		chainText = "0x1"
	}
	expected, ok := new(big.Int).SetString(chainText, 0)
	if !ok || expected.Sign() < 0 {
		t.Fatal("class=invalid-expected-chain-id")
	}
	groups := []struct {
		name      string
		endpoints []string
	}{
		{"direct", backendInteropEndpoints(t, "ETHGUARD_WSS_ENDPOINTS")},
		{"authentication", backendInteropEndpoints(t, "ETHGUARD_WSS_AUTH_ENDPOINTS")},
	}
	for _, group := range groups {
		t.Run(group.name, func(t *testing.T) {
			if len(group.endpoints) == 0 {
				t.Skip("class=authorized-input-missing-not-covered")
			}
			for i, endpoint := range group.endpoints {
				for _, backend := range []string{"owned", "coder"} {
					t.Run(fmt.Sprintf("endpoint-%d/%s", i+1, backend), func(t *testing.T) {
						backendInteropLog(t, backendInteropSession(t.Context(), backendInteropConfig{endpoint: endpoint, backend: backend}, expected), false)
					})
				}
			}
		})
	}
	t.Run("environment-proxy", func(t *testing.T) {
		if os.Getenv("ETHGUARD_WSS_INTEROP_PROXY") != "1" {
			t.Skip("class=proxy-not-opted-in-not-covered")
		}
		if len(groups[0].endpoints)+len(groups[1].endpoints) == 0 {
			t.Skip("class=authorized-input-missing-not-covered")
		}
		for _, group := range groups {
			for i, endpoint := range group.endpoints {
				t.Run(fmt.Sprintf("%s/endpoint-%d", group.name, i+1), func(t *testing.T) {
					// ProxyFromEnvironment uses HTTPS_PROXY for WSS's HTTPS
					// handshake and honors NO_PROXY. Never claim a bypass is proxied.
					u, _ := url.Parse(endpoint)
					u.Scheme = "https"
					proxy, err := http.ProxyFromEnvironment(&http.Request{URL: u})
					if err != nil {
						t.Fatal("class=invalid-environment-proxy")
					}
					if proxy == nil {
						t.Skip("class=environment-proxy-bypassed-or-missing-not-covered")
					}
					t.Run("owned", func(t *testing.T) { t.Skip("class=unsupported-proxy-no-proxied-owned-evidence") })
					t.Run("coder", func(t *testing.T) {
						backendInteropLog(t, backendInteropSession(t.Context(), backendInteropConfig{
							endpoint: endpoint, backend: "coder", proxy: http.ProxyURL(proxy),
						}, expected), false)
					})
				})
			}
		}
	})
}

// The TLS peer uses an actual websocket server and validates authentication
// before upgrade. Its two pushes occur only after the same subscribed socket
// receives an ordinary RPC: no timer/sleep guesses readiness or event ordering.
// A synthetic query token proves only this harness's auth transport path.
type backendInteropPeer struct {
	server     *httptest.Server
	tls        *tls.Config
	upgrades   atomic.Int64
	coexisting atomic.Int64
	invalid    atomic.Int64
}

func backendInteropNewPeer(t *testing.T, authenticate bool) *backendInteropPeer {
	t.Helper()
	peer := &backendInteropPeer{}
	peer.server = httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.TLS == nil {
			peer.invalid.Add(1)
			http.Error(w, "TLS required", http.StatusBadRequest)
			return
		}
		if authenticate && r.URL.Query().Get("token") != "loopback-only-fixture" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		conn, err := coder.Accept(w, r, &coder.AcceptOptions{CompressionMode: coder.CompressionDisabled})
		if err != nil {
			peer.invalid.Add(1)
			return
		}
		defer conn.CloseNow()
		peer.upgrades.Add(1)
		ctx, cancel := context.WithTimeout(r.Context(), 8*backendInteropTimeout)
		defer cancel()
		subscribed := false
		for {
			kind, body, err := conn.Read(ctx)
			if err != nil {
				return
			}
			var request struct {
				JSONRPC string            `json:"jsonrpc"`
				ID      json.RawMessage   `json:"id"`
				Method  string            `json:"method"`
				Params  []json.RawMessage `json:"params"`
			}
			if kind != coder.MessageText || json.Unmarshal(body, &request) != nil || request.JSONRPC != "2.0" || len(request.ID) == 0 {
				peer.invalid.Add(1)
				return
			}
			var result any
			switch request.Method {
			case "eth_chainId":
				result = "0x1"
			case "eth_subscribe":
				if len(request.Params) != 1 || string(request.Params[0]) != `"newHeads"` || subscribed {
					peer.invalid.Add(1)
					return
				}
				subscribed = true
				result = "loopback-subscription"
			default:
				peer.invalid.Add(1)
				return
			}
			response, _ := json.Marshal(struct {
				JSONRPC string          `json:"jsonrpc"`
				ID      json.RawMessage `json:"id"`
				Result  any             `json:"result"`
			}{"2.0", request.ID, result})
			if conn.Write(ctx, coder.MessageText, response) != nil {
				return
			}
			if subscribed && request.Method == "eth_chainId" {
				peer.coexisting.Add(1)
				for _, number := range []string{"0x1", "0x2"} {
					notification := `{"jsonrpc":"2.0","method":"eth_subscription","params":{"subscription":"loopback-subscription","result":{"number":"` + number + `"}}}`
					if conn.Write(ctx, coder.MessageText, []byte(notification)) != nil {
						return
					}
				}
			}
		}
	}))
	peer.server.Config.ErrorLog = log.New(io.Discard, "", 0)
	peer.server.StartTLS()
	t.Cleanup(peer.server.Close)
	roots := x509.NewCertPool()
	roots.AddCert(peer.server.Certificate())
	peer.tls = &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}
	return peer
}

func (p *backendInteropPeer) endpoint(auth bool) string {
	endpoint := "wss" + strings.TrimPrefix(p.server.URL, "https")
	if auth {
		endpoint += "?token=loopback-only-fixture"
	}
	return endpoint
}

// Only the loopback peer's exact authority can be CONNECTed. Two copy loops
// are joined after either side closes; deadlines bound teardown even on error.
func backendInteropProxy(t *testing.T, target string) (*url.URL, *atomic.Int64) {
	t.Helper()
	var connects atomic.Int64
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodConnect || r.Host != target {
			http.Error(w, "refused", http.StatusForbidden)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), backendInteropTimeout)
		defer cancel()
		upstream, err := (&net.Dialer{}).DialContext(ctx, "tcp", target)
		if err != nil {
			http.Error(w, "unavailable", http.StatusBadGateway)
			return
		}
		defer upstream.Close()
		client, buffered, err := w.(http.Hijacker).Hijack()
		if err != nil {
			return
		}
		defer client.Close()
		deadline := time.Now().Add(8 * backendInteropTimeout)
		_ = client.SetDeadline(deadline)
		_ = upstream.SetDeadline(deadline)
		if _, err := buffered.WriteString("HTTP/1.1 200 Connection Established\r\n\r\n"); err != nil {
			return
		}
		if buffered.Flush() != nil {
			return
		}
		connects.Add(1)
		done := make(chan struct{}, 2)
		go func() { _, _ = io.Copy(upstream, buffered); done <- struct{}{} }()
		go func() { _, _ = io.Copy(client, upstream); done <- struct{}{} }()
		<-done
		_ = client.Close()
		_ = upstream.Close()
		<-done
	}))
	t.Cleanup(proxy.Close)
	proxyURL, err := url.Parse(proxy.URL)
	if err != nil {
		t.Fatal("class=invalid-loopback-proxy")
	}
	return proxyURL, &connects
}

func TestBackendInteropLocal(t *testing.T) {
	for _, backend := range []string{"owned", "coder"} {
		t.Run(backend, func(t *testing.T) {
			t.Run("tls-direct", func(t *testing.T) {
				peer := backendInteropNewPeer(t, false)
				backendInteropLog(t, backendInteropSession(t.Context(), backendInteropConfig{
					endpoint: peer.endpoint(false), backend: backend, tls: peer.tls,
				}, big.NewInt(1)), true)
				if peer.upgrades.Load() != 2 || peer.coexisting.Load() != 1 || peer.invalid.Load() != 0 {
					t.Error("class=loopback-session-invariant")
				}
			})
			t.Run("tls-untrusted", func(t *testing.T) {
				peer := backendInteropNewPeer(t, false)
				ctx, cancel := context.WithTimeout(t.Context(), backendInteropTimeout)
				defer cancel()
				conn, class := backendInteropDial(ctx, backendInteropConfig{
					endpoint: peer.endpoint(false), backend: backend,
					tls: &tls.Config{RootCAs: x509.NewCertPool(), MinVersion: tls.VersionTLS12},
				})
				if conn != nil {
					_ = conn.Close()
				}
				if conn != nil || class != "tls-certificate" || peer.upgrades.Load() != 0 {
					t.Errorf("class=%s", class)
				}
			})
			t.Run("authentication", func(t *testing.T) {
				peer := backendInteropNewPeer(t, true)
				ctx, cancel := context.WithTimeout(t.Context(), backendInteropTimeout)
				conn, class := backendInteropDial(ctx, backendInteropConfig{
					endpoint: peer.endpoint(false), backend: backend, tls: peer.tls,
				})
				cancel()
				if conn != nil {
					_ = conn.Close()
				}
				if conn != nil || class != "http-auth-401" {
					t.Errorf("class=%s", class)
				}
				backendInteropLog(t, backendInteropSession(t.Context(), backendInteropConfig{
					endpoint: peer.endpoint(true), backend: backend, tls: peer.tls,
				}, big.NewInt(1)), true)
				if peer.upgrades.Load() != 2 || peer.coexisting.Load() != 1 || peer.invalid.Load() != 0 {
					t.Error("class=loopback-auth-session-invariant")
				}
			})
			t.Run("connect-proxy", func(t *testing.T) {
				if backend == "owned" {
					t.Skip("class=unsupported-proxy-no-proxied-owned-evidence")
				}
				peer := backendInteropNewPeer(t, true)
				target, _ := url.Parse(peer.server.URL)
				proxyURL, connects := backendInteropProxy(t, target.Host)
				backendInteropLog(t, backendInteropSession(t.Context(), backendInteropConfig{
					endpoint: peer.endpoint(true), backend: backend, tls: peer.tls, proxy: http.ProxyURL(proxyURL),
				}, big.NewInt(1)), true)
				if connects.Load() != 2 || peer.upgrades.Load() != 2 || peer.coexisting.Load() != 1 || peer.invalid.Load() != 0 {
					t.Error("class=loopback-connect-session-invariant")
				}
			})
		})
	}
}
