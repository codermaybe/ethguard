package native

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	coder "github.com/coder/websocket"
	"github.com/codermaybe/ethguard/internal/pool"
	"github.com/codermaybe/ethguard/internal/subscription"
	"github.com/codermaybe/ethguard/internal/transport"
	"github.com/codermaybe/ethguard/internal/transport/streamrpc"
	"github.com/codermaybe/ethguard/rpc"
	"github.com/ethereum/go-ethereum/core/types"
)

// All observations are test-only. Source keeps its lifetime chain-ID cache;
// explicit CallContext probes still go onto the subscribed physical transport.
// The dialer has no retry loop. Only the real NewHead owner can reconnect.
type backendOwnerDialContextKey struct{}

type backendOwnerDial struct {
	Connection int32                   `json:"connection"`
	AtMS       int64                   `json:"at_ms"`
	Class      string                  `json:"class"`
	Phases     backendSoakDialEvidence `json:"phases"`
}

type backendOwnerTerminal struct {
	Epoch          uint64 `json:"epoch"`
	AtMS           int64  `json:"at_ms"`
	Class          string `json:"class"`
	Origin         string `json:"origin"`
	RecoveredEpoch uint64 `json:"recovered_epoch"`
	RecoveryMS     int64  `json:"recovery_to_first_new_epoch_head_ms"`
}

type backendOwnerAttempt struct {
	Epoch      uint64 `json:"epoch"`
	Connection int32  `json:"connection"`
	AtMS       int64  `json:"at_ms"`
	Class      string `json:"class"`
}

type backendOwnerEvidence struct {
	mu        sync.Mutex
	start     time.Time
	localStop bool
	dials     []backendOwnerDial
	attempts  []backendOwnerAttempt
	terminals []backendOwnerTerminal
}

type backendOwnerDialer struct {
	cfg        backendInteropConfig
	evidence   *backendOwnerEvidence
	dials      atomic.Int32
	identities atomic.Int32
}

func (*backendOwnerDialer) SupportsBoundedSubscriptions() bool { return true }
func (d *backendOwnerDialer) DialContext(ctx context.Context, endpoint string) (transport.Transport, error) {
	ctx, cancel := context.WithTimeout(ctx, backendSoakBudget)
	defer cancel()
	// A low-frequency probe cannot accidentally become a recovery mechanism.
	if d.dials.Load() != 0 && ctx.Value(backendOwnerDialContextKey{}) != "owner" {
		return nil, errors.New("owner-soak: rpc cannot redial")
	}
	n := d.dials.Add(1)
	cfg := d.cfg
	cfg.endpoint = endpoint
	var conn streamrpc.MessageConn
	var class string
	var phases backendSoakDialEvidence
	if cfg.proxy == nil {
		conn, class, phases = backendSoakDial(ctx, cfg)
	} else {
		conn, class = backendInteropDial(ctx, cfg)
		phases = backendSoakUnknownPhases("coder-environment-proxy-unmeasured")
		if conn != nil {
			class = "ok"
		}
	}
	d.evidence.mu.Lock()
	d.evidence.dials = append(d.evidence.dials, backendOwnerDial{n, time.Since(d.evidence.start).Milliseconds(), class, phases})
	d.evidence.mu.Unlock()
	if conn == nil {
		return nil, fmt.Errorf("owner-soak dial: %s", class)
	}
	return &backendOwnerObservedTransport{Transport: streamrpc.New(conn, streamrpc.Options{}), dialer: d}, nil
}

type backendOwnerObservedTransport struct {
	*streamrpc.Transport
	dialer *backendOwnerDialer
}

func (tr *backendOwnerObservedTransport) ChainID(ctx context.Context) (*big.Int, error) {
	tr.dialer.identities.Add(1)
	return tr.Transport.ChainID(ctx)
}

// Exactly one reader forwards the real Err channel, preserving every error
// object and its close (including a close without a value). Events, Reserve,
// Release and Unsubscribe are not intercepted. Cleanup joins the observer only
// after the real Unsubscribe has completed, never while holding evidence.mu.
type backendOwnerObservedSubscription struct {
	transport.Subscription
	errs chan error
	done chan struct{}
}

func (s *backendOwnerObservedSubscription) Err() <-chan error { return s.errs }
func (s *backendOwnerObservedSubscription) Unsubscribe() {
	s.Subscription.Unsubscribe()
	<-s.done
}

type backendOwnerSource struct {
	*pool.Source
	dialer *backendOwnerDialer
	epoch  uint64 // SubscribeBounded has exactly one caller: the NewHead owner.
}

func (s *backendOwnerSource) SubscribeBounded(ctx context.Context, policy transport.NotificationPolicy, kind string, args ...any) (transport.Subscription, error) {
	s.epoch++
	epoch := s.epoch
	inner, err := s.Source.SubscribeBounded(context.WithValue(ctx, backendOwnerDialContextKey{}, "owner"), policy, kind, args...)
	e := s.dialer.evidence
	e.mu.Lock()
	e.attempts = append(e.attempts, backendOwnerAttempt{epoch, s.dialer.dials.Load(), time.Since(e.start).Milliseconds(), backendInteropClass(err)})
	e.mu.Unlock()
	if err != nil {
		return inner, err
	}
	out := &backendOwnerObservedSubscription{Subscription: inner, errs: make(chan error, 1), done: make(chan struct{})}
	go func() {
		defer close(out.done)
		defer close(out.errs)
		observed := false
		record := func(cause error) {
			e.mu.Lock()
			defer e.mu.Unlock()
			origin := "natural"
			if e.localStop {
				origin = "window-local-close"
				if cause != nil {
					// A queued real error observed after the local stop cut is not
					// proof of either a natural in-window failure or a local close.
					origin = "window-boundary-terminal-origin-unresolved"
				}
			}
			class := "stream-ended-without-error"
			if cause != nil {
				class = backendInteropClass(cause)
			}
			e.terminals = append(e.terminals, backendOwnerTerminal{Epoch: epoch, AtMS: time.Since(e.start).Milliseconds(), Class: class, Origin: origin, RecoveryMS: -1})
		}
		for cause := range inner.Err() {
			if !observed {
				record(cause)
				observed = true
			}
			out.errs <- cause
		}
		if !observed {
			record(nil)
		}
	}()
	return out, nil
}

type backendOwnerRPC struct {
	Class      string `json:"class"`
	Connection int32  `json:"connection"`
	SameSocket bool   `json:"same_socket"`
	AtMS       int64  `json:"at_ms"`
}

type backendOwnerResult struct {
	Endpoint       string                 `json:"endpoint"`
	Group          string                 `json:"group"`
	Backend        string                 `json:"backend"`
	RequestedMS    int64                  `json:"requested_observation_ms"`
	ObservedMS     int64                  `json:"observed_ms"`
	Setup          string                 `json:"setup"`
	InitialRPC     backendOwnerRPC        `json:"initial_rpc"`
	IdleRPC        backendOwnerRPC        `json:"idle_rpc"`
	EndRPC         backendOwnerRPC        `json:"end_rpc"`
	Heads          int                    `json:"head_count"`
	FirstHeadMS    int64                  `json:"first_head_ms"`
	LastEpoch      uint64                 `json:"last_epoch"`
	Outcome        string                 `json:"outcome"`
	Dials          []backendOwnerDial     `json:"dials"`
	Attempts       []backendOwnerAttempt  `json:"subscription_attempts"`
	Terminals      []backendOwnerTerminal `json:"terminals"`
	IdentityProbes int32                  `json:"source_identity_probe_count"`
}

type backendOwnerSchedule struct {
	duration time.Duration
	idle     <-chan time.Time
	end      <-chan time.Time
	retry    time.Duration
	head     func(int, *pool.Source)
}

func backendOwnerSession(ctx context.Context, cfg backendInteropConfig, expected *big.Int, schedule backendOwnerSchedule) (out backendOwnerResult) {
	e := &backendOwnerEvidence{start: time.Now()}
	d := &backendOwnerDialer{cfg: cfg, evidence: e}
	notRun := backendOwnerRPC{Class: "not-run", AtMS: -1}
	out = backendOwnerResult{Backend: cfg.backend, RequestedMS: schedule.duration.Milliseconds(), Setup: "not-run", InitialRPC: notRun, IdleRPC: notRun, EndRPC: notRun, FirstHeadMS: -1, Outcome: "setup-failed"}
	defer func() {
		e.mu.Lock()
		defer e.mu.Unlock()
		out.Dials, out.Attempts, out.Terminals = e.dials, e.attempts, e.terminals
		out.IdentityProbes = d.identities.Load()
	}()
	if !expected.IsUint64() {
		out.Setup = "unsupported-expected-chain-id"
		return out
	}
	p, err := pool.NewWithMembers(expected.Uint64(), []pool.Member{{Name: "owner-observation", URL: cfg.endpoint, Dialer: d}})
	if err != nil {
		out.Setup = "pool-setup-failed"
		return out
	}
	defer p.Close()
	sources, err := p.SubscriptionSources()
	if err != nil || len(sources) != 1 {
		out.Setup = "bounded-source-missing"
		return out
	}
	source := &backendOwnerSource{Source: sources[0], dialer: d}
	call := func(initial bool) backendOwnerRPC {
		before := d.dials.Load()
		e.mu.Lock()
		pending := false
		for _, terminal := range e.terminals {
			pending = pending || terminal.Origin == "natural" && terminal.RecoveredEpoch == 0
		}
		e.mu.Unlock()
		if pending && !initial {
			return backendOwnerRPC{Class: "not-run-owner-recovery-pending", Connection: before, AtMS: time.Since(e.start).Milliseconds()}
		}
		callCtx, cancel := context.WithTimeout(ctx, backendSoakBudget)
		defer cancel()
		raw, err := source.CallContext(callCtx, "eth_chainId")
		class := backendInteropClass(err)
		if err == nil {
			var text string
			if json.Unmarshal(raw, &text) != nil {
				class = "invalid-chain-id"
			} else if value, ok := new(big.Int).SetString(text, 0); !ok || value.Cmp(expected) != 0 {
				class = "chain-mismatch"
			}
		}
		after := d.dials.Load()
		return backendOwnerRPC{Class: class, Connection: after, SameSocket: !initial && before == after && before != 0, AtMS: time.Since(e.start).Milliseconds()}
	}
	out.InitialRPC = call(true)
	if out.InitialRPC.Class != "ok" {
		out.Setup = "initial-rpc-failed"
		return out
	}
	life, cancel := context.WithCancel(ctx)
	defer cancel()
	policy := subscription.HeadSubscriptionPolicy{MemoryBytes: 8 << 20, RetainedNodes: 32, MaxConcurrentRequests: 2, WireMessages: 16, WireBytes: 1 << 20, MaxMessageBytes: 1 << 18, RetryDelay: schedule.retry, RequestTimeout: backendSoakBudget}
	head, err := subscription.NewHead(life, ctx, func() ([]subscription.Source, error) { return []subscription.Source{source}, nil }, policy, rpc.CorroborationForwarded)
	if err != nil {
		out.Setup = "owner-setup-failed"
		return out
	}
	out.Setup = "ok"
	observationStart := time.Now()
	type delivery struct {
		event subscription.HeadEvent
		at    time.Time
		err   error
	}
	deliveries := make(chan delivery)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			event, err := head.Next(life)
			select {
			case deliveries <- delivery{event, time.Now(), err}:
			case <-life.Done():
				return
			}
			if err != nil {
				return
			}
		}
	}()
	defer func() {
		out.ObservedMS = time.Since(observationStart).Milliseconds()
		e.mu.Lock()
		e.localStop = true
		e.mu.Unlock()
		cancel()
		head.Close()
		<-done
		if out.Outcome == "window-local-close" {
			natural, pending, boundary := false, false, false
			e.mu.Lock()
			for _, terminal := range e.terminals {
				boundary = boundary || terminal.Origin == "window-boundary-terminal-origin-unresolved"
				if terminal.Origin == "natural" {
					natural = true
					pending = pending || terminal.RecoveredEpoch == 0
				}
			}
			e.mu.Unlock()
			switch {
			case boundary:
				out.Outcome = "window-boundary-terminal-origin-unresolved"
			case pending:
				out.Outcome = "natural-terminal-unrecovered-in-window"
			case natural:
				out.Outcome = "natural-terminal-recovered-window-local-close"
			default:
				out.Outcome = "no-natural-terminal-window-local-close"
			}
		}
	}()
	idle, end := schedule.idle, schedule.end
	if idle == nil {
		timer := time.NewTimer(schedule.duration / 2)
		defer timer.Stop()
		idle = timer.C
	}
	if end == nil {
		timer := time.NewTimer(schedule.duration)
		defer timer.Stop()
		end = timer.C
	}
	for {
		select {
		case next := <-deliveries:
			if next.err != nil {
				out.Outcome = "owner-terminal-" + backendInteropClass(next.err)
				return out
			}
			for _, h := range next.event.Path.Appended {
				epoch := h.ObjectSupplier.Epoch
				if epoch.SourceID != source.ID() || h.Tier != subscription.Forwarded || epoch.Generation == 0 {
					out.Outcome = "invalid-supplier-epoch-or-tier"
					return out
				}
				out.Heads++
				out.LastEpoch = epoch.Generation
				if out.FirstHeadMS < 0 {
					out.FirstHeadMS = next.at.Sub(observationStart).Milliseconds()
				}
				e.mu.Lock()
				for i := range e.terminals {
					terminal := &e.terminals[i]
					at := next.at.Sub(e.start).Milliseconds()
					if terminal.Origin == "natural" && terminal.RecoveredEpoch == 0 && epoch.Generation > terminal.Epoch && at >= terminal.AtMS {
						terminal.RecoveredEpoch, terminal.RecoveryMS = epoch.Generation, at-terminal.AtMS
					}
				}
				e.mu.Unlock()
				if schedule.head != nil {
					schedule.head(out.Heads, source.Source)
				}
			}
		case <-idle:
			idle = nil
			out.IdleRPC = call(false)
		case <-end:
			out.EndRPC = call(false)
			out.Outcome = "window-local-close"
			return out
		case <-ctx.Done():
			out.Outcome = "scenario-" + backendInteropClass(ctx.Err())
			return out
		}
	}
}

func TestBackendOwnerLongConnectionLive(t *testing.T) {
	if os.Getenv("ETHGUARD_WSS_SOAK_LIVE") != "1" {
		t.Skip("class=live-not-authorized")
	}
	endpoints := backendInteropEndpoints(t, "ETHGUARD_WSS_ENDPOINTS")
	if len(endpoints) != 3 {
		t.Fatal("class=three-authorized-endpoints-required")
	}
	duration := 180 * time.Second
	if text := os.Getenv("ETHGUARD_WSS_OWNER_SOAK_DURATION"); text != "" {
		parsed, err := time.ParseDuration(text)
		if err != nil || parsed < time.Second {
			t.Fatal("class=invalid-owner-soak-duration-minimum-1s")
		}
		duration = parsed
	}
	type group struct {
		name      string
		endpoints []string
	}
	groups := []group{{"authorized", endpoints}}
	authCoverage := "not-covered-auth-env-missing"
	if auth := backendInteropEndpoints(t, "ETHGUARD_WSS_AUTH_ENDPOINTS"); len(auth) != 0 {
		groups = append(groups, group{"authentication", auth})
		authCoverage = "authorized-auth-inputs-observed-separately"
	}
	type scenario struct {
		endpoint, group string
		cfg             backendInteropConfig
	}
	var scenarios []scenario
	proxyCoverage := "not-covered-proxy-not-opted-in-or-HTTPS_PROXY-missing"
	proxyEnabled := os.Getenv("ETHGUARD_WSS_INTEROP_PROXY") == "1" && os.Getenv("HTTPS_PROXY") != ""
	for _, g := range groups {
		for i, endpoint := range g.endpoints {
			id := fmt.Sprintf("endpoint-%d", i+1)
			for _, backend := range []string{"owned", "coder"} {
				scenarios = append(scenarios, scenario{id, g.name + "-direct", backendInteropConfig{endpoint: endpoint, backend: backend}})
			}
			if proxyEnabled {
				u, _ := url.Parse(endpoint)
				u.Scheme = "https"
				proxy, err := http.ProxyFromEnvironment(&http.Request{URL: u})
				if err != nil {
					t.Fatal("class=invalid-environment-proxy")
				}
				if proxy == nil {
					proxyCoverage = "partial-or-none-NO_PROXY-bypassed-endpoints-not-proxied"
					continue
				}
				if proxyCoverage == "not-covered-proxy-not-opted-in-or-HTTPS_PROXY-missing" {
					proxyCoverage = "coder-only-environment-selected-proxy-owned-unsupported"
				}
				scenarios = append(scenarios, scenario{id, g.name + "-proxy", backendInteropConfig{endpoint: endpoint, backend: "coder", proxy: http.ProxyURL(proxy)}})
			}
		}
	}
	expected := backendSoakExpected(t)
	results := make([]backendOwnerResult, len(scenarios))
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i, sc := range scenarios {
		wg.Add(1)
		go func(i int, sc scenario) {
			defer wg.Done()
			<-start
			out := backendOwnerSession(t.Context(), sc.cfg, expected, backendOwnerSchedule{duration: duration, retry: backendSoakPacing})
			out.Endpoint, out.Group = sc.endpoint, sc.group
			results[i] = out
		}(i, sc)
	}
	close(start)
	wg.Wait()
	backendSoakLog(t, struct {
		Scenario       string               `json:"scenario"`
		Authentication string               `json:"authentication_coverage"`
		Proxy          string               `json:"proxy_coverage"`
		Sessions       []backendOwnerResult `json:"sessions"`
	}{"owner-long-connection", authCoverage, proxyCoverage, results})
	for _, out := range results {
		if out.Setup != "ok" || out.Heads == 0 || out.InitialRPC.Class != "ok" || out.IdleRPC.Class != "ok" || !out.IdleRPC.SameSocket || out.EndRPC.Class != "ok" || !out.EndRPC.SameSocket || (out.Outcome != "no-natural-terminal-window-local-close" && out.Outcome != "natural-terminal-recovered-window-local-close") {
			t.Errorf("endpoint=%s group=%s backend=%s class=owner-observation-failed outcome=%s", out.Endpoint, out.Group, out.Backend, out.Outcome)
		}
	}
}

// A real loopback TCP cut follows a pending, non-replayable business request.
// Head acceptance gates the idle probe and the cut; a new-epoch child gates the
// end probe. There are no sleeps or timer-based synchronization assumptions.
func TestBackendOwnerSoakLocal(t *testing.T) {
	for _, backend := range []string{"owned", "coder"} {
		t.Run(backend, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
			defer cancel()
			var connections, chains, subscriptions, invalid, businessFirst, businessSecond atomic.Int32
			idle, end := make(chan time.Time, 1), make(chan time.Time, 1)
			failed := make(chan error, 1)
			headers := make([]json.RawMessage, 3)
			var parent *types.Header
			for i := range headers {
				h := &types.Header{Number: big.NewInt(int64(100 + i)), Difficulty: big.NewInt(1), GasLimit: 30_000_000}
				if parent != nil {
					h.ParentHash = parent.Hash()
				}
				raw, err := json.Marshal(h)
				if err != nil {
					t.Fatal("class=local-header-encoding")
				}
				var fields map[string]json.RawMessage
				if json.Unmarshal(raw, &fields) != nil {
					t.Fatal("class=local-header-object")
				}
				fields["hash"] = json.RawMessage(fmt.Sprintf("%q", h.Hash().Hex()))
				headers[i], err = json.Marshal(fields)
				if err != nil {
					t.Fatal("class=local-header-hash-encoding")
				}
				parent = h
			}
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				conn, err := coder.Accept(w, r, &coder.AcceptOptions{CompressionMode: coder.CompressionDisabled})
				if err != nil {
					invalid.Add(1)
					return
				}
				defer conn.CloseNow()
				n := connections.Add(1)
				if n > 2 {
					invalid.Add(1)
					return
				}
				isSubscribed := false
				preSubscribeChains, subscribedChains := 0, 0
				for {
					kind, body, err := conn.Read(ctx)
					if err != nil {
						return
					}
					var req struct {
						ID     json.RawMessage   `json:"id"`
						Method string            `json:"method"`
						Params []json.RawMessage `json:"params"`
					}
					if kind != coder.MessageText || json.Unmarshal(body, &req) != nil || len(req.ID) == 0 {
						invalid.Add(1)
						return
					}
					result := `true`
					send := -1
					switch req.Method {
					case "eth_chainId":
						chains.Add(1)
						if isSubscribed {
							subscribedChains++
						} else {
							preSubscribeChains++
						}
						result = `"0x1"`
						if n == 1 && subscribedChains == 1 && isSubscribed {
							send = 1
						} else if subscribedChains > 1 {
							invalid.Add(1)
							return
						}
					case "eth_subscribe":
						if isSubscribed || len(req.Params) != 1 || string(req.Params[0]) != `"newHeads"` || n == 1 && preSubscribeChains == 0 {
							invalid.Add(1)
							return
						}
						isSubscribed = true
						subscriptions.Add(1)
						result = fmt.Sprintf(`"owner-%d"`, n)
						if n == 1 {
							send = 0
						} else {
							send = 2
						}
					case "eth_getBalance":
						if n == 1 && isSubscribed && subscribedChains == 1 {
							businessFirst.Add(1)
							return // Physical socket cut; pending request gets no response.
						}
						businessSecond.Add(1)
						invalid.Add(1)
						return
					case "eth_unsubscribe":
					default:
						invalid.Add(1)
						return
					}
					if conn.Write(ctx, coder.MessageText, []byte(fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"result":%s}`, req.ID, result))) != nil {
						return
					}
					if send >= 0 && conn.Write(ctx, coder.MessageText, []byte(fmt.Sprintf(`{"jsonrpc":"2.0","method":"eth_subscription","params":{"subscription":"owner-%d","result":%s}}`, n, headers[send]))) != nil {
						return
					}
				}
			}))
			defer srv.Close()
			out := backendOwnerSession(ctx, backendInteropConfig{endpoint: "ws" + strings.TrimPrefix(srv.URL, "http"), backend: backend}, big.NewInt(1), backendOwnerSchedule{
				duration: time.Second, idle: idle, end: end, retry: time.Millisecond,
				head: func(n int, source *pool.Source) {
					switch n {
					case 1:
						idle <- time.Now()
					case 2:
						go func() { _, err := source.CallContext(ctx, "eth_getBalance", "0x1", "latest"); failed <- err }()
					case 3:
						end <- time.Now()
					}
				},
			})
			if out.Setup != "ok" || out.InitialRPC.Class != "ok" || out.IdleRPC.Class != "ok" || !out.IdleRPC.SameSocket || out.IdleRPC.Connection != 1 || out.EndRPC.Class != "ok" || !out.EndRPC.SameSocket || out.EndRPC.Connection != 2 || out.Heads != 3 || out.LastEpoch <= 1 || out.Outcome != "natural-terminal-recovered-window-local-close" {
				t.Fatalf("class=local-owner-observation setup=%s idle=%+v end=%+v heads=%d epoch=%d outcome=%s", out.Setup, out.IdleRPC, out.EndRPC, out.Heads, out.LastEpoch, out.Outcome)
			}
			select {
			case err := <-failed:
				if !errors.Is(err, transport.ErrConnectionClosed) {
					t.Fatal("class=pending-call-did-not-fail-on-cut")
				}
			case <-ctx.Done():
				t.Fatal("class=pending-call-not-joined")
			}
			if connections.Load() != 2 || chains.Load() != out.IdentityProbes+3 || subscriptions.Load() != 2 || invalid.Load() != 0 || businessFirst.Load() != 1 || businessSecond.Load() != 0 || len(out.Dials) != 2 {
				t.Fatalf("class=socket-reuse-probes-or-replay connections=%d chains=%d identity_probes=%d subscriptions=%d invalid=%d business=%d/%d", connections.Load(), chains.Load(), out.IdentityProbes, subscriptions.Load(), invalid.Load(), businessFirst.Load(), businessSecond.Load())
			}
			natural, local := 0, 0
			for _, terminal := range out.Terminals {
				if terminal.Origin == "natural" {
					natural++
					if terminal.Epoch != 1 || terminal.RecoveredEpoch != out.LastEpoch || terminal.RecoveryMS < 0 || terminal.RecoveryMS > out.ObservedMS {
						t.Fatalf("class=natural-terminal-recovery-not-proven terminal=%+v", terminal)
					}
				} else {
					local++
				}
			}
			if natural != 1 || local != 1 {
				t.Fatalf("class=terminal-origin-count natural=%d local=%d", natural, local)
			}
			backendSoakLog(t, out)
		})
	}
}
