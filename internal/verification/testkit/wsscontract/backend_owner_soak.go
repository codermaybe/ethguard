package wsscontract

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
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/codermaybe/ethguard/internal/sources/pool"
	"github.com/codermaybe/ethguard/internal/sources/transport"
	"github.com/codermaybe/ethguard/internal/sources/transport/jsonrpc/streamrpc"
	"github.com/codermaybe/ethguard/internal/subscription"
	"github.com/codermaybe/ethguard/internal/verification/testkit/wstest"
	"github.com/codermaybe/ethguard/rpc"
	"github.com/ethereum/go-ethereum/core/types"
)

// All observations are test-only. Source keeps its lifetime chain-ID cache;
// explicit CallContext probes still go onto the subscribed physical transport.
// The dialer has no retry loop. Only the real NewHead owner can reconnect.
type backendOwnerDialContextKey struct{}

type backendOwnerDial struct {
	Connection int32            `json:"connection"`
	AtMS       int64            `json:"at_ms"`
	Class      string           `json:"class"`
	Phases     SoakDialEvidence `json:"phases"`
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
	resources backendOwnerResources
}

type backendOwnerDialer struct {
	suite      *BackendSuite
	cfg        DialConfig
	evidence   *backendOwnerEvidence
	dials      atomic.Int32
	identities atomic.Int32
}

func (*backendOwnerDialer) SupportsBoundedSubscriptions() bool { return true }
func (d *backendOwnerDialer) DialContext(ctx context.Context, endpoint string) (transport.Transport, error) {
	ctx, cancel := context.WithTimeout(ctx, SoakBudget)
	defer cancel()
	// A low-frequency probe cannot accidentally become a recovery mechanism.
	if d.dials.Load() != 0 && ctx.Value(backendOwnerDialContextKey{}) != "owner" {
		return nil, errors.New("owner-soak: rpc cannot redial")
	}
	n := d.dials.Add(1)
	cfg := d.cfg
	cfg.Endpoint = endpoint
	var conn streamrpc.MessageConn
	var class string
	var phases SoakDialEvidence
	if cfg.Proxy == nil {
		conn, class, phases = d.suite.backendSoakDial(ctx, cfg)
	} else {
		conn, class = d.suite.backendInteropDial(ctx, cfg)
		phases = d.suite.backendSoakUnknownPhases("coder-environment-proxy-unmeasured")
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
	return &backendOwnerObservedTransport{Transport: streamrpc.New(conn, streamrpc.Options{ResponseLimit: 1 << 16}), dialer: d}, nil
}

type backendOwnerObservedTransport struct {
	*streamrpc.Transport
	dialer *backendOwnerDialer
}

func (tr *backendOwnerObservedTransport) ChainID(ctx context.Context) (*big.Int, error) {
	tr.dialer.identities.Add(1)
	return tr.Transport.ChainID(ctx)
}

func (tr *backendOwnerObservedTransport) Call(ctx context.Context, method string, args ...any) rpc.Response {
	r := &tr.dialer.evidence.resources
	r.call(1)
	defer r.call(-1)
	return tr.Transport.Call(ctx, method, args...)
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
	reserve := policy.Reserve
	policy.Reserve = func(bytes uint64) (func(), error) {
		var release func()
		if reserve != nil {
			var err error
			release, err = reserve(bytes)
			if err != nil {
				return nil, err
			}
		}
		observed, _ := s.dialer.evidence.resources.reserve(bytes)
		return func() {
			observed()
			if release != nil {
				release()
			}
		}, nil
	}
	inner, err := s.Source.SubscribeBounded(context.WithValue(ctx, backendOwnerDialContextKey{}, "owner"), policy, kind, args...)
	e := s.dialer.evidence
	e.mu.Lock()
	e.attempts = append(e.attempts, backendOwnerAttempt{epoch, s.dialer.dials.Load(), time.Since(e.start).Milliseconds(), s.dialer.suite.backendInteropClass(err)})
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
				class = s.dialer.suite.backendInteropClass(cause)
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

type backendOwnerLocalFaults struct {
	Mode                string `json:"mode"`
	Rounds              int    `json:"rounds"`
	PendingBusinessCuts int32  `json:"pending_business_cuts"`
	ControlledTCPCuts   int    `json:"controlled_tcp_cuts"`
	SlowConsumerWindows int    `json:"slow_consumer_windows"`
}

type backendOwnerResult struct {
	Endpoint       string                       `json:"endpoint"`
	Group          string                       `json:"group"`
	Backend        string                       `json:"backend"`
	RequestedMS    int64                        `json:"requested_observation_ms"`
	ObservedMS     int64                        `json:"observed_ms"`
	Setup          string                       `json:"setup"`
	InitialRPC     backendOwnerRPC              `json:"initial_rpc"`
	IdleRPC        backendOwnerRPC              `json:"idle_rpc"`
	EndRPC         backendOwnerRPC              `json:"end_rpc"`
	Heads          int                          `json:"head_count"`
	FirstHeadMS    int64                        `json:"first_head_ms"`
	LastEpoch      uint64                       `json:"last_epoch"`
	Outcome        string                       `json:"outcome"`
	Dials          []backendOwnerDial           `json:"dials"`
	Attempts       []backendOwnerAttempt        `json:"subscription_attempts"`
	Terminals      []backendOwnerTerminal       `json:"terminals"`
	IdentityProbes int32                        `json:"source_identity_probe_count"`
	Resources      []backendOwnerResourceSample `json:"resources"`
	LocalFaults    *backendOwnerLocalFaults     `json:"local_faults,omitempty"`
}

type backendOwnerSchedule struct {
	duration    time.Duration
	idle        <-chan time.Time
	end         <-chan time.Time
	retry       time.Duration
	head        func(int, *pool.Source)
	sampleEvery int
}

func (b *BackendSuite) backendOwnerSession(ctx context.Context, cfg DialConfig, expected *big.Int, schedule backendOwnerSchedule) (out backendOwnerResult) {
	e := &backendOwnerEvidence{start: time.Now()}
	d := &backendOwnerDialer{suite: b, cfg: cfg, evidence: e}
	notRun := backendOwnerRPC{Class: "not-run", AtMS: -1}
	out = backendOwnerResult{Backend: cfg.Backend, RequestedMS: schedule.duration.Milliseconds(), Setup: "not-run", InitialRPC: notRun, IdleRPC: notRun, EndRPC: notRun, FirstHeadMS: -1, Outcome: "setup-failed"}
	defer func() {
		out.Resources = append(out.Resources, e.resources.sample("after-close", out.Heads))
		e.mu.Lock()
		defer e.mu.Unlock()
		out.Dials, out.Attempts, out.Terminals = e.dials, e.attempts, e.terminals
		out.IdentityProbes = d.identities.Load()
	}()
	if !expected.IsUint64() {
		out.Setup = "unsupported-expected-chain-id"
		return out
	}
	p, err := pool.NewWithMembers(expected.Uint64(), []pool.Member{{Name: "owner-observation", URL: cfg.Endpoint, Dialer: d}})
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
		callCtx, cancel := context.WithTimeout(ctx, SoakBudget)
		defer cancel()
		raw, err := source.CallContext(callCtx, "eth_chainId")
		class := b.backendInteropClass(err)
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
	policy := subscription.HeadSubscriptionPolicy{MemoryBytes: 8 << 20, RetainedNodes: 32, MaxConcurrentRequests: 2, WireMessages: 16, WireBytes: 1 << 20, MaxMessageBytes: 1 << 18, RetryDelay: schedule.retry, RequestTimeout: SoakBudget}
	head, err := subscription.NewHead(life, ctx, func() ([]subscription.Source, error) { return []subscription.Source{source}, nil }, policy, rpc.CorroborationForwarded, subscription.RuntimeHooks{})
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
		_ = head.Close()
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
				out.Outcome = "owner-terminal-" + b.backendInteropClass(next.err)
				return out
			}
			for _, h := range next.event.Path.Appended {
				epoch := h.ObjectSupplier.Epoch
				if epoch.SourceID != source.ID() || h.Tier != subscription.Forwarded || epoch.Generation == 0 {
					out.Outcome = "invalid-supplier-epoch-or-tier"
					return out
				}
				out.Heads++
				if schedule.sampleEvery > 0 && (out.Heads == 1 || out.Heads%schedule.sampleEvery == 0) {
					out.Resources = append(out.Resources, e.resources.sample("connected-head", out.Heads))
				}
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
			out.Outcome = "scenario-" + b.backendInteropClass(ctx.Err())
			return out
		}
	}
}

func (b *BackendSuite) TestBackendOwnerLongConnectionLive(t *testing.T) {
	if os.Getenv("ETHGUARD_WSS_SOAK_LIVE") != "1" {
		t.Skip("class=live-not-authorized")
	}
	endpoints := b.backendInteropEndpoints(t, "ETHGUARD_WSS_ENDPOINTS")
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
	if auth := b.backendInteropEndpoints(t, "ETHGUARD_WSS_AUTH_ENDPOINTS"); len(auth) != 0 {
		groups = append(groups, group{"authentication", auth})
		authCoverage = "authorized-auth-inputs-observed-separately"
	}
	type scenario struct {
		endpoint, group string
		cfg             DialConfig
	}
	var scenarios []scenario
	proxyCoverage := "not-covered-proxy-not-opted-in-or-HTTPS_PROXY-missing"
	proxyEnabled := os.Getenv("ETHGUARD_WSS_INTEROP_PROXY") == "1" && os.Getenv("HTTPS_PROXY") != ""
	for _, g := range groups {
		for i, endpoint := range g.endpoints {
			id := fmt.Sprintf("endpoint-%d", i+1)
			for _, backend := range b.Backends {
				scenarios = append(scenarios, scenario{id, g.name + "-direct", DialConfig{Endpoint: endpoint, Backend: backend}})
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
				scenarios = append(scenarios, scenario{id, g.name + "-proxy", DialConfig{Endpoint: endpoint, Backend: "coder", Proxy: http.ProxyURL(proxy)}})
			}
		}
	}
	expected := b.backendSoakExpected(t)
	results := make([]backendOwnerResult, len(scenarios))
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i, sc := range scenarios {
		wg.Add(1)
		go func(i int, sc scenario) {
			defer wg.Done()
			<-start
			out := b.backendOwnerSession(t.Context(), sc.cfg, expected, backendOwnerSchedule{duration: duration, retry: SoakPacing})
			out.Endpoint, out.Group = sc.endpoint, sc.group
			results[i] = out
		}(i, sc)
	}
	close(start)
	wg.Wait()
	b.backendSoakLog(t, struct {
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

// One owner and Source survive every real loopback TCP cut. The ordinary three
// cuts and opt-in runs of at most four cuts interrupt a non-replayable business
// request and check slow-consumer isolation on every connection. Longer opt-in
// runs keep those business/slow-consumer checks in the first and final windows,
// and close the real peer directly after each intermediate delivered head.
// This keeps every physical reconnect and epoch transition without turning a
// lifecycle soak into an unbroken failed-unary/adaptive-pacing stress test.
// Long runs are opt-in; the ordinary race suite uses three cuts per backend.
// Example scaled check: ETHGUARD_WSS_SOAK_LOCAL=1 ETHGUARD_WSS_OWNER_SOAK_ROUNDS=4
// go test -race ./internal/sources/transport/wss/adapters/coder -run '^TestBackendOwnerSoakLocal$' -count=1 -v
// Explicit long observation: use 100000 rounds and -timeout=24h instead.
// JSON evidence grows with terminal/dial counts; process heap also includes
// that retained evidence, the test peer, and unrelated runtime activity.
func (b *BackendSuite) TestBackendOwnerSoakLocal(t *testing.T) {
	rounds := 3
	if text := os.Getenv("ETHGUARD_WSS_OWNER_SOAK_ROUNDS"); text != "" {
		parsed, err := strconv.Atoi(text)
		if os.Getenv("ETHGUARD_WSS_SOAK_LOCAL") != "1" || err != nil || parsed < 1 || parsed > 100000 {
			t.Fatal("class=local-soak-rounds-require-opt-in-and-range-1-to-100000")
		}
		rounds = parsed
	}
	for _, backend := range b.Backends {
		t.Run(backend, func(t *testing.T) {
			budget := 8 * time.Second
			if os.Getenv("ETHGUARD_WSS_SOAK_LOCAL") == "1" {
				budget = time.Duration(rounds+1) * SoakBudget
			}
			ctx, cancel := context.WithTimeout(t.Context(), budget)
			defer cancel()
			var connections, chains, subscriptions, invalid, businessFirst, businessSecond atomic.Int32
			var slow backendOwnerResources
			// Short runs retain the original dense pending/slow-consumer workload.
			controlled := os.Getenv("ETHGUARD_WSS_SOAK_LOCAL") == "1" && rounds > 4
			faultMode := "per-round-pending-and-slow"
			wantBusiness, wantSlow, wantControlled := rounds, rounds+1, 0
			if controlled {
				faultMode = "representative-business-and-slow-with-controlled-tcp-cuts"
				wantBusiness, wantSlow, wantControlled = 1, 2, rounds-1
			}
			baseline := slow.sample("before-connect", 0)
			idle, end := make(chan time.Time, 1), make(chan time.Time, 1)
			accepted := make(chan *wstest.ServerConn, 1)
			controlledCuts, slowWindows := 0, 0
			var headerMu sync.Mutex
			var parent *types.Header
			nextHeader := func() json.RawMessage {
				headerMu.Lock()
				defer headerMu.Unlock()
				h := &types.Header{Number: big.NewInt(100), Difficulty: big.NewInt(1), GasLimit: 30_000_000}
				if parent != nil {
					h.Number = new(big.Int).Add(parent.Number, big.NewInt(1))
					h.ParentHash = parent.Hash()
				}
				raw, err := json.Marshal(h)
				if err != nil {
					t.Error("class=local-header-encoding")
					return nil
				}
				var fields map[string]json.RawMessage
				if json.Unmarshal(raw, &fields) != nil {
					t.Error("class=local-header-object")
					return nil
				}
				// Model an official response, which omits inactive fork fields.
				for _, name := range []string{"baseFeePerGas", "withdrawalsRoot", "blobGasUsed", "excessBlobGas", "parentBeaconBlockRoot", "requestsHash", "blockAccessListHash", "slotNumber"} {
					if string(fields[name]) == "null" {
						delete(fields, name)
					}
				}
				fields["hash"] = json.RawMessage(fmt.Sprintf("%q", h.Hash().Hex()))
				encoded, err := json.Marshal(fields)
				if err != nil {
					t.Error("class=local-header-hash-encoding")
					return nil
				}
				parent = h
				return encoded
			}
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				conn, err := wstest.Upgrade(t, w, r)
				if err != nil {
					invalid.Add(1)
					return
				}
				defer func() { _ = conn.Close() }()
				n := connections.Add(1)
				if n > int32(rounds+1) {
					invalid.Add(1)
					return
				}
				select {
				case accepted <- conn:
				case <-ctx.Done():
					return
				}
				isSubscribed, slowSubscribed := false, false
				preSubscribeChains, subscribedChains := 0, 0
				for {
					kind, body, err := conn.ReadData(ctx)
					if err != nil {
						return
					}
					var req struct {
						ID     json.RawMessage   `json:"id"`
						Method string            `json:"method"`
						Params []json.RawMessage `json:"params"`
					}
					if kind != byte(1) || json.Unmarshal(body, &req) != nil || len(req.ID) == 0 {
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
						if len(req.Params) != 1 || string(req.Params[0]) != `"newHeads"` {
							invalid.Add(1)
							return
						}
						if isSubscribed {
							if slowSubscribed {
								invalid.Add(1)
								return
							}
							slowSubscribed = true
							result = fmt.Sprintf(`"slow-%d"`, n)
							break
						}
						if n == 1 && preSubscribeChains == 0 {
							invalid.Add(1)
							return
						}
						isSubscribed = true
						subscriptions.Add(1)
						result = fmt.Sprintf(`"owner-%d"`, n)
						if n == 1 {
							send = 0
						} else {
							send = int(n)
						}
					case "eth_getBalance":
						if n <= int32(rounds) && isSubscribed && (n > 1 || subscribedChains == 1) && (!controlled || n == 1) {
							businessFirst.Add(1)
							return // Physical socket cut; pending request gets no response.
						}
						businessSecond.Add(1)
						invalid.Add(1)
						return
					case "eth_soakFlood":
						for range 4 {
							if conn.WriteTextContext(ctx, []byte(fmt.Sprintf(`{"jsonrpc":"2.0","method":"eth_subscription","params":{"subscription":"slow-%d","result":{"number":"0x1"}}}`, n))) != nil {
								return
							}
						}
					case "eth_unsubscribe":
					default:
						invalid.Add(1)
						return
					}
					if conn.WriteTextContext(ctx, []byte(fmt.Sprintf(`{"jsonrpc":"2.0","id":%s,"result":%s}`, req.ID, result))) != nil {
						return
					}
					if send >= 0 && conn.WriteTextContext(ctx, []byte(fmt.Sprintf(`{"jsonrpc":"2.0","method":"eth_subscription","params":{"subscription":"owner-%d","result":%s}}`, n, nextHeader()))) != nil {
						return
					}
				}
			}))
			defer srv.Close()
			out := b.backendOwnerSession(ctx, DialConfig{Endpoint: "ws" + strings.TrimPrefix(srv.URL, "http"), Backend: backend}, big.NewInt(1), backendOwnerSchedule{
				duration: time.Second, idle: idle, end: end, retry: time.Millisecond, sampleEvery: max(1, rounds/20),
				head: func(n int, source *pool.Source) {
					if n == 1 {
						idle <- time.Now()
						return
					}
					var conn *wstest.ServerConn
					select {
					case conn = <-accepted:
					case <-ctx.Done():
						return
					}
					if !controlled || n == 2 || n == rounds+2 {
						if err := backendOwnerSlowConsumer(ctx, source, &slow); err != nil {
							t.Errorf("class=slow-consumer-contract err=%v", err)
							cancel()
							return
						}
						slowWindows++
					}
					switch {
					case n <= rounds+1 && (!controlled || n == 2):
						_, err := source.CallContext(ctx, "eth_getBalance", "0x1", "latest")
						if !errors.Is(err, transport.ErrConnectionClosed) {
							t.Errorf("class=pending-call-did-not-fail-on-cut err=%v", err)
							cancel()
						}
					case n <= rounds+1:
						if err := conn.Close(); err != nil {
							t.Errorf("class=controlled-tcp-cut err=%v", err)
							cancel()
							return
						}
						controlledCuts++
					default:
						end <- time.Now()
					}
				},
			})
			out.LocalFaults = &backendOwnerLocalFaults{faultMode, rounds, businessFirst.Load(), controlledCuts, slowWindows}
			if out.Setup != "ok" || out.InitialRPC.Class != "ok" || out.IdleRPC.Class != "ok" || !out.IdleRPC.SameSocket || out.IdleRPC.Connection != 1 || out.EndRPC.Class != "ok" || !out.EndRPC.SameSocket || out.EndRPC.Connection != int32(rounds+1) || out.Heads != rounds+2 || out.Outcome != "natural-terminal-recovered-window-local-close" {
				t.Fatalf("class=local-owner-observation setup=%s idle=%+v end=%+v heads=%d epoch=%d outcome=%s", out.Setup, out.IdleRPC, out.EndRPC, out.Heads, out.LastEpoch, out.Outcome)
			}
			if connections.Load() != int32(rounds+1) || chains.Load() != out.IdentityProbes+3 || subscriptions.Load() != int32(rounds+1) || invalid.Load() != 0 || businessFirst.Load() != int32(wantBusiness) || businessSecond.Load() != 0 || len(out.Dials) != rounds+1 || controlledCuts != wantControlled || slowWindows != wantSlow {
				t.Fatalf("class=socket-reuse-probes-or-replay connections=%d chains=%d identity_probes=%d subscriptions=%d invalid=%d business=%d/%d controlled_cuts=%d slow_windows=%d", connections.Load(), chains.Load(), out.IdentityProbes, subscriptions.Load(), invalid.Load(), businessFirst.Load(), businessSecond.Load(), controlledCuts, slowWindows)
			}
			var established int32
			for i, attempt := range out.Attempts {
				if attempt.Epoch != uint64(i+1) {
					t.Fatalf("class=subscription-attempt-epoch attempt=%+v", attempt)
				}
				if attempt.Class == "ok" {
					established++
				} else if attempt.Class != "connection-closed" {
					t.Fatalf("class=unexpected-subscription-attempt attempt=%+v", attempt)
				}
				if attempt.Connection != established {
					t.Fatalf("class=subscription-physical-connection attempt=%+v established=%d", attempt, established)
				}
			}
			if established != int32(rounds+1) || len(out.Attempts) == 0 || out.LastEpoch != out.Attempts[len(out.Attempts)-1].Epoch || out.Attempts[len(out.Attempts)-1].Class != "ok" {
				t.Fatalf("class=final-subscription-epoch established=%d epoch=%d", established, out.LastEpoch)
			}
			natural, local := 0, 0
			for _, terminal := range out.Terminals {
				if terminal.Origin == "natural" {
					natural++
					if terminal.Epoch == 0 || terminal.RecoveredEpoch <= terminal.Epoch || terminal.RecoveredEpoch > uint64(len(out.Attempts)) || terminal.RecoveryMS < 0 || terminal.RecoveryMS > out.ObservedMS {
						t.Fatalf("class=natural-terminal-recovery-not-proven terminal=%+v", terminal)
					}
					before, after := out.Attempts[terminal.Epoch-1], out.Attempts[terminal.RecoveredEpoch-1]
					if before.Class != "ok" || after.Class != "ok" || after.Connection != before.Connection+1 {
						t.Fatalf("class=natural-terminal-physical-recovery terminal=%+v before=%+v after=%+v", terminal, before, after)
					}
				} else {
					local++
				}
			}
			if natural != rounds || local != 1 {
				t.Fatalf("class=terminal-origin-count natural=%d local=%d", natural, local)
			}
			final := out.Resources[len(out.Resources)-1]
			slowFinal := slow.sample("slow-consumer-after-close", rounds+1)
			if final.Messages != 0 || final.Bytes != 0 || final.Inflight != 0 || final.PeakInflight == 0 || slowFinal.Messages != 0 || slowFinal.Bytes != 0 || slowFinal.PeakMessages != 2 {
				t.Fatalf("class=resources-not-settled owner=%+v slow=%+v", final, slowFinal)
			}
			out.Resources = append([]backendOwnerResourceSample{baseline}, out.Resources...)
			out.Resources = append(out.Resources, slowFinal)
			b.backendSoakLog(t, out)
		})
	}
}
