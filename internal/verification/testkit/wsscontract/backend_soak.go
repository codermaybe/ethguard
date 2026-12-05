package wsscontract

// Opt-in evidence, not a backend selection point. Inputs are the existing
// authorized ETHGUARD_WSS_ENDPOINTS list; no endpoint or raw error is logged.
// These scenarios are direct-only: authentication/proxy coverage is not inferred.
// ETHGUARD_WSS_SOAK_LIVE=1 enables both live tests. The long observation defaults
// to 60s; ETHGUARD_WSS_SOAK_DURATION can explicitly override it (1s through 10m).
// Even a successful 60s window is not evidence of long-term stability.

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/codermaybe/ethguard/internal/sources/transport"
	"github.com/codermaybe/ethguard/internal/sources/transport/jsonrpc/streamrpc"
	"github.com/codermaybe/ethguard/internal/verification/testkit/wstest"
)

const SoakBudget = 5 * time.Second
const SoakPacing = 5 * time.Second

type SoakPhase struct {
	State string `json:"state"`
	MS    int64  `json:"ms"` // -1 means unavailable, never a zero-duration inference.
}

type SoakDialEvidence struct {
	Scope   string    `json:"scope"`
	Failure string    `json:"failure_location"`
	TCP     SoakPhase `json:"tcp"`
	TLS     SoakPhase `json:"tls"`
	Upgrade SoakPhase `json:"upgrade"`
}

func (b *BackendSuite) backendSoakUnknownPhases(scope string) SoakDialEvidence {
	unknown := SoakPhase{"unobserved", -1}
	return SoakDialEvidence{scope, "none", unknown, unknown, unknown}
}

func (b *BackendSuite) backendSoakChain(ctx context.Context, tr *streamrpc.Transport, expected *big.Int) string {
	chain, err := tr.ChainID(ctx)
	if err != nil {
		return b.backendInteropClass(err)
	}
	if chain.Cmp(expected) != 0 {
		return "chain-mismatch"
	}
	return "ok"
}

func (b *BackendSuite) backendSoakExpected(t *testing.T) *big.Int {
	t.Helper()
	text := os.Getenv("ETHGUARD_WSS_INTEROP_CHAIN_ID")
	if text == "" {
		text = "0x1"
	}
	expected, ok := new(big.Int).SetString(text, 0)
	if !ok || expected.Sign() < 0 {
		t.Fatal("class=invalid-expected-chain-id")
	}
	return expected
}

func (b *BackendSuite) backendSoakLog(t *testing.T, value any) {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal("class=harness-evidence-encoding")
	}
	t.Logf("backend_soak=%s", data)
}

type backendSoakAttempt struct {
	Endpoint    string           `json:"endpoint"`
	Pair        int              `json:"pair"`
	Order       int              `json:"order"`
	Backend     string           `json:"backend"`
	BudgetMS    int64            `json:"budget_ms"`
	TotalMS     int64            `json:"total_ms"`
	HandshakeMS int64            `json:"handshake_ms"`
	RPCMS       int64            `json:"rpc_ms"`
	CloseMS     int64            `json:"close_ms"`
	Dial        string           `json:"dial"`
	Chain       string           `json:"chain_id"`
	Phases      SoakDialEvidence `json:"phases"`
}

func (b *BackendSuite) backendSoakAttemptOnce(ctx context.Context, cfg DialConfig, expected *big.Int) backendSoakAttempt {
	out := backendSoakAttempt{Backend: cfg.Backend, BudgetMS: SoakBudget.Milliseconds(), Chain: "not-run-dial-failed", RPCMS: -1, CloseMS: -1}
	start := time.Now()
	ctx, cancel := context.WithTimeout(ctx, SoakBudget)
	defer cancel()
	conn, class, phases := b.backendSoakDial(ctx, cfg)
	out.Dial, out.Phases, out.HandshakeMS = class, phases, time.Since(start).Milliseconds()
	if conn != nil {
		tr := streamrpc.New(conn, streamrpc.Options{})
		rpcStart := time.Now()
		out.Chain = b.backendSoakChain(ctx, tr, expected)
		out.RPCMS = time.Since(rpcStart).Milliseconds()
		closeStart := time.Now()
		tr.Close()
		out.CloseMS = time.Since(closeStart).Milliseconds()
	}
	out.TotalMS = time.Since(start).Milliseconds()
	return out
}

func (b *BackendSuite) TestBackendPairedDialLive(t *testing.T) {
	if os.Getenv("ETHGUARD_WSS_SOAK_LIVE") != "1" {
		t.Skip("class=live-not-authorized")
	}
	endpoints := b.backendInteropEndpoints(t, "ETHGUARD_WSS_ENDPOINTS")
	if len(endpoints) < 2 {
		t.Fatal("class=authorized-endpoint-2-missing")
	}
	expected := b.backendSoakExpected(t)
	results := make([]backendSoakAttempt, 0, 6)
	for pair := 1; pair <= 3; pair++ {
		order := [2]string{b.Backends[0], b.Backends[1]}
		if pair%2 == 0 {
			order[0], order[1] = order[1], order[0]
		}
		for position, backend := range order {
			if len(results) != 0 {
				// Deliberate provider rate-limit pacing, NOT a readiness or
				// synchronization assumption. No requests occur during this gap.
				timer := time.NewTimer(SoakPacing)
				select {
				case <-timer.C:
				case <-t.Context().Done():
					timer.Stop()
					t.Fatal("class=scenario-canceled")
				}
			}
			out := b.backendSoakAttemptOnce(t.Context(), DialConfig{Endpoint: endpoints[1], Backend: backend}, expected)
			out.Endpoint, out.Pair, out.Order = "endpoint-2", pair, position+1
			results = append(results, out)
			if out.Dial != "ok" || out.Chain != "ok" {
				t.Errorf("endpoint=endpoint-2 pair=%d order=%d backend=%s dial=%s chain_id=%s", pair, position+1, backend, out.Dial, out.Chain)
			}
		}
	}
	b.backendSoakLog(t, struct {
		Scenario string               `json:"scenario"`
		PacingMS int64                `json:"post_close_pacing_ms"`
		Coverage string               `json:"coverage"`
		Attempts []backendSoakAttempt `json:"attempts"`
	}{"paired-dial", SoakPacing.Milliseconds(), "direct-only-authentication-and-proxy-not-covered", results})
}

type backendSoakLongResult struct {
	Endpoint           string           `json:"endpoint"`
	Backend            string           `json:"backend"`
	RequestedMS        int64            `json:"requested_observation_ms"`
	ObservedMS         int64            `json:"observed_ms"`
	TotalMS            int64            `json:"total_ms"`
	Dial               string           `json:"dial"`
	Phases             SoakDialEvidence `json:"phases"`
	InitialRPC         string           `json:"initial_rpc"`
	Subscribe          string           `json:"subscribe"`
	IdleRPC            string           `json:"idle_rpc"`
	EndRPC             string           `json:"end_rpc"`
	Heads              int              `json:"head_count"`
	FirstHeadMS        int64            `json:"first_head_ms"`
	LastInterHeadGapMS int64            `json:"last_inter_head_gap_ms"`
	LastHeadAgeMS      int64            `json:"last_head_age_ms"`
	NaturalTerminal    string           `json:"natural_terminal"`
	TerminalAtMS       int64            `json:"terminal_at_ms"`
	Observation        string           `json:"observation"`
}

type backendSoakSchedule struct {
	duration time.Duration
	idle     <-chan time.Time
	end      <-chan time.Time
	// Local deterministic peer control only; live leaves this nil. Called
	// after a real notification is decoded, released, and counted.
	headAccepted func(int)
}

func (b *BackendSuite) backendSoakLongSession(ctx context.Context, cfg DialConfig, expected *big.Int, schedule backendSoakSchedule) (out backendSoakLongResult) {
	start := time.Now()
	out = backendSoakLongResult{Backend: cfg.Backend, RequestedMS: schedule.duration.Milliseconds(),
		InitialRPC: "not-run", Subscribe: "not-run", IdleRPC: "not-run", EndRPC: "not-run",
		FirstHeadMS: -1, LastInterHeadGapMS: -1, LastHeadAgeMS: -1, TerminalAtMS: -1,
		NaturalTerminal: "none-observed", Observation: "setup-failed"}
	defer func() { out.TotalMS = time.Since(start).Milliseconds() }()
	dialCtx, cancel := context.WithTimeout(ctx, SoakBudget)
	conn, class, phases := b.backendSoakDial(dialCtx, cfg)
	cancel()
	out.Dial, out.Phases = class, phases
	if conn == nil {
		return out
	}
	tr := streamrpc.New(conn, streamrpc.Options{})
	defer tr.Close()
	call := func() string {
		callCtx, cancel := context.WithTimeout(ctx, SoakBudget)
		defer cancel()
		return b.backendSoakChain(callCtx, tr, expected)
	}
	out.InitialRPC = call()
	if out.InitialRPC != "ok" {
		return out
	}
	subCtx, cancel := context.WithTimeout(ctx, SoakBudget)
	sub, err := tr.SubscribeBounded(subCtx, transport.NotificationPolicy{Messages: 16, Bytes: InteropLimit, MaxMessageBytes: InteropLimit / 2}, "newHeads")
	cancel()
	out.Subscribe = b.backendInteropClass(err)
	if err != nil {
		return out
	}
	defer func() { tr.Close(); sub.Unsubscribe() }() // no extra unsubscribe RPC
	observationStart := time.Now()
	var lastHead time.Time
	defer func() {
		out.ObservedMS = time.Since(observationStart).Milliseconds()
		if !lastHead.IsZero() {
			out.LastHeadAgeMS = time.Since(lastHead).Milliseconds()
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
	events, errs := sub.Events(), sub.Err()
	terminal := func(err error, ok bool) {
		out.NaturalTerminal = "notification-stream-ended-without-error"
		if ok && err != nil {
			out.NaturalTerminal = b.backendInteropClass(err)
		}
		out.TerminalAtMS = time.Since(observationStart).Milliseconds()
		out.Observation = "natural-terminal-before-local-close"
	}
	for {
		select {
		case event, ok := <-events:
			if !ok {
				events = nil
				continue
			} // Err owns terminal classification.
			var head struct {
				Number string `json:"number"`
			}
			err := json.Unmarshal(event.Result, &head)
			if event.Release != nil {
				event.Release()
			}
			_, valid := new(big.Int).SetString(strings.TrimPrefix(head.Number, "0x"), 16)
			if err != nil || !strings.HasPrefix(head.Number, "0x") || !valid {
				out.Observation = "invalid-head-notification"
				return out
			}
			now := time.Now()
			if out.Heads == 0 {
				out.FirstHeadMS = now.Sub(observationStart).Milliseconds()
			}
			if !lastHead.IsZero() {
				out.LastInterHeadGapMS = now.Sub(lastHead).Milliseconds()
			}
			lastHead = now
			out.Heads++
			if schedule.headAccepted != nil {
				schedule.headAccepted(out.Heads)
			}
		case err, ok := <-errs:
			terminal(err, ok)
			return out
		case <-idle:
			idle = nil // exactly one idle RPC, on the subscribed socket
			out.IdleRPC = call()
		case <-end:
			// A queued peer failure is not reclassified as our own local stop.
			select {
			case err, ok := <-errs:
				terminal(err, ok)
				return out
			default:
			}
			out.EndRPC = call()
			select {
			case err, ok := <-errs:
				terminal(err, ok)
				return out
			default:
			}
			out.Observation = "window-complete-local-close"
			if out.Heads == 0 {
				out.Observation = "window-empty-not-proof-of-no-support"
			}
			return out
		case <-ctx.Done():
			out.Observation = "scenario-" + b.backendInteropClass(ctx.Err())
			return out
		}
	}
}

func (b *BackendSuite) TestBackendLongConnectionLive(t *testing.T) {
	if os.Getenv("ETHGUARD_WSS_SOAK_LIVE") != "1" {
		t.Skip("class=live-not-authorized")
	}
	endpoints := b.backendInteropEndpoints(t, "ETHGUARD_WSS_ENDPOINTS")
	if len(endpoints) != 3 {
		t.Fatal("class=three-authorized-endpoints-required")
	}
	duration := 60 * time.Second
	if text := os.Getenv("ETHGUARD_WSS_SOAK_DURATION"); text != "" {
		parsed, err := time.ParseDuration(text)
		if err != nil || parsed < time.Second || parsed > 10*time.Minute {
			t.Fatal("class=invalid-soak-duration-range-1s-to-10m")
		}
		duration = parsed
	}
	expected := b.backendSoakExpected(t)
	results := make([]backendSoakLongResult, 6)
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i, endpoint := range endpoints {
		for j, backend := range b.Backends {
			wg.Add(1)
			go func(index, endpointID int, endpoint, backend string) {
				defer wg.Done()
				<-start
				out := b.backendSoakLongSession(t.Context(), DialConfig{Endpoint: endpoint, Backend: backend}, expected, backendSoakSchedule{duration: duration})
				out.Endpoint = fmt.Sprintf("endpoint-%d", endpointID)
				results[index] = out
			}(i*2+j, i+1, endpoint, backend)
		}
	}
	close(start)
	wg.Wait()
	b.backendSoakLog(t, struct {
		Scenario string                  `json:"scenario"`
		Coverage string                  `json:"coverage"`
		Sessions []backendSoakLongResult `json:"sessions"`
	}{"long-connection", "six-parallel-direct-sessions-no-redial-no-long-term-stability-claim-authentication-and-proxy-not-covered", results})
	for _, out := range results {
		if out.Dial != "ok" || out.InitialRPC != "ok" || out.Subscribe != "ok" || out.IdleRPC != "ok" || out.EndRPC != "ok" || out.Heads == 0 || out.Observation != "window-complete-local-close" {
			t.Errorf("endpoint=%s backend=%s dial=%s initial_rpc=%s subscribe=%s idle_rpc=%s end_rpc=%s observation=%s natural_terminal=%s", out.Endpoint, out.Backend, out.Dial, out.InitialRPC, out.Subscribe, out.IdleRPC, out.EndRPC, out.Observation, out.NaturalTerminal)
		}
	}
}

// The peer's two heads are gated by the actual idle RPC on the same accepted
// socket. Local end is gated by both notifications being decoded by the harness,
// not a sleep. The natural-terminal variant closes remotely after those heads.
func (b *BackendSuite) TestBackendSoakHarnessLocal(t *testing.T) {
	for _, backend := range b.Backends {
		t.Run(backend+"/dial-evidence", func(t *testing.T) {
			peer := b.backendInteropNewPeer(t, false)
			out := b.backendSoakAttemptOnce(t.Context(), DialConfig{Endpoint: peer.endpoint(false), Backend: backend, TLS: peer.tls}, big.NewInt(1))
			if out.Dial != "ok" || out.Chain != "ok" || peer.upgrades.Load() != 1 || peer.invalid.Load() != 0 {
				t.Fatalf("class=paired-harness-production-path dial=%s chain=%s", out.Dial, out.Chain)
			}
			for _, phase := range []SoakPhase{out.Phases.TCP, out.Phases.TLS, out.Phases.Upgrade} {
				if backend == "owned" {
					if phase.State != "completed-unmeasured" || phase.MS != -1 {
						t.Error("class=owned-phase-timing-fabricated")
					}
				} else if phase.MS < 0 || (phase.State != "completed" && phase.State != "validated") {
					t.Error("class=coder-real-socket-phase-not-observed")
				}
			}
		})
		for _, natural := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/natural-%t", backend, natural), func(t *testing.T) {
				b.backendSoakLocalSession(t, backend, natural)
			})
		}
	}
}

func (b *BackendSuite) backendSoakLocalSession(t *testing.T, backend string, natural bool) {
	t.Helper()
	var upgrades, chains, subscriptions, invalid atomic.Int64
	subscribed := make(chan struct{}, 1)
	idle := make(chan time.Time, 1)
	end := make(chan time.Time, 1)
	accepted := make(chan int, 2)
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := wstest.Upgrade(t, w, r)
		if err != nil {
			invalid.Add(1)
			return
		}
		defer func() { _ = conn.Close() }()
		upgrades.Add(1)
		ctx, cancel := context.WithTimeout(r.Context(), 4*SoakBudget)
		defer cancel()
		isSubscribed := false
		chainCount := 0
		for {
			kind, body, err := conn.ReadData(ctx)
			if err != nil {
				return
			}
			var request struct {
				JSONRPC string            `json:"jsonrpc"`
				ID      json.RawMessage   `json:"id"`
				Method  string            `json:"method"`
				Params  []json.RawMessage `json:"params"`
			}
			if kind != byte(1) || json.Unmarshal(body, &request) != nil || request.JSONRPC != "2.0" || len(request.ID) == 0 {
				invalid.Add(1)
				return
			}
			var result string
			switch request.Method {
			case "eth_chainId":
				chainCount++
				chains.Add(1)
				if (chainCount == 1 && isSubscribed) || (chainCount > 1 && !isSubscribed) || chainCount > 3 {
					invalid.Add(1)
					return
				}
				result = "0x1"
			case "eth_subscribe":
				if chainCount != 1 || isSubscribed || len(request.Params) != 1 || string(request.Params[0]) != `"newHeads"` {
					invalid.Add(1)
					return
				}
				isSubscribed = true
				subscriptions.Add(1)
				result = "soak-local-subscription"
			default:
				invalid.Add(1)
				return
			}
			response, _ := json.Marshal(struct {
				JSONRPC string          `json:"jsonrpc"`
				ID      json.RawMessage `json:"id"`
				Result  string          `json:"result"`
			}{"2.0", request.ID, result})
			if conn.WriteTextContext(ctx, response) != nil {
				return
			}
			if request.Method == "eth_subscribe" {
				subscribed <- struct{}{}
			}
			if request.Method == "eth_chainId" && chainCount == 2 {
				for _, number := range []string{"0xa", "0xb"} {
					message := `{"jsonrpc":"2.0","method":"eth_subscription","params":{"subscription":"soak-local-subscription","result":{"number":"` + number + `"}}}`
					if conn.WriteTextContext(ctx, []byte(message)) != nil {
						return
					}
				}
				if natural {
					_ = conn.WriteClose(ctx, 1001, "local fixture ended")
					return
				}
			}
		}
	}))
	server.Config.ErrorLog = log.New(io.Discard, "", 0)
	server.StartTLS()
	defer server.Close()
	roots := x509.NewCertPool()
	roots.AddCert(server.Certificate())
	cfg := DialConfig{Endpoint: "wss" + strings.TrimPrefix(server.URL, "https"), Backend: backend,
		TLS: &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}}
	ctx, cancel := context.WithTimeout(t.Context(), 3*SoakBudget)
	defer cancel()
	result := make(chan backendSoakLongResult, 1)
	go func() {
		result <- b.backendSoakLongSession(ctx, cfg, big.NewInt(1), backendSoakSchedule{
			duration: time.Minute, idle: idle, end: end,
			headAccepted: func(count int) { accepted <- count },
		})
	}()
	select {
	case <-subscribed:
		idle <- time.Now()
	case <-ctx.Done():
		t.Fatal("class=local-subscribe-deadline")
	}
	for want := 1; want <= 2; want++ {
		select {
		case got := <-accepted:
			if got != want {
				t.Fatalf("class=local-head-statistics-order got=%d want=%d", got, want)
			}
		case <-ctx.Done():
			t.Fatal("class=local-notification-deadline")
		}
	}
	if !natural {
		end <- time.Now()
	}
	var out backendSoakLongResult
	select {
	case out = <-result:
	case <-ctx.Done():
		t.Fatal("class=local-session-deadline")
	}
	if out.Dial != "ok" || out.InitialRPC != "ok" || out.Subscribe != "ok" || out.IdleRPC != "ok" || out.Heads != 2 || out.FirstHeadMS < 0 || out.LastInterHeadGapMS < 0 || out.LastHeadAgeMS < 0 || out.ObservedMS < out.FirstHeadMS {
		t.Errorf("class=local-statistics-or-same-line-rpc-invariant dial=%s initial=%s subscribe=%s idle=%s heads=%d first_ms=%d gap_ms=%d age_ms=%d observed_ms=%d", out.Dial, out.InitialRPC, out.Subscribe, out.IdleRPC, out.Heads, out.FirstHeadMS, out.LastInterHeadGapMS, out.LastHeadAgeMS, out.ObservedMS)
	}
	wantChains := int64(3)
	if natural {
		wantChains = 2
		if out.NaturalTerminal != "peer-close-1001" || out.TerminalAtMS < 0 || out.Observation != "natural-terminal-before-local-close" || out.EndRPC != "not-run" {
			t.Errorf("class=natural-terminal-misclassified terminal=%s observation=%s end_rpc=%s", out.NaturalTerminal, out.Observation, out.EndRPC)
		}
	} else if out.NaturalTerminal != "none-observed" || out.TerminalAtMS != -1 || out.Observation != "window-complete-local-close" || out.EndRPC != "ok" {
		t.Errorf("class=local-window-misclassified terminal=%s observation=%s end_rpc=%s", out.NaturalTerminal, out.Observation, out.EndRPC)
	}
	if upgrades.Load() != 1 || chains.Load() != wantChains || subscriptions.Load() != 1 || invalid.Load() != 0 {
		t.Errorf("class=local-no-redial-or-rpc-order-invariant upgrades=%d chains=%d subscriptions=%d invalid=%d", upgrades.Load(), chains.Load(), subscriptions.Load(), invalid.Load())
	}
}
