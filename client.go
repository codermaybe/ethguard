package ethguard

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/codermaybe/ethguard/config"
	"github.com/codermaybe/ethguard/internal/aggregator"
	"github.com/codermaybe/ethguard/internal/pool"
	"github.com/codermaybe/ethguard/internal/rpcengine"
	"github.com/codermaybe/ethguard/internal/runtime"
	"github.com/codermaybe/ethguard/observe"
	"github.com/codermaybe/ethguard/rpc"
)

// Client owns native ethapi reads, decisions, atomic subscriptions, and writes.
// Single-source reads are Forwarded; multi-source reads follow each method's
// corroboration contract. Multiple goroutines may use one Client concurrently;
// connections are owned and reused by the internal RPC management pool.
type Client struct {
	statusMu       sync.Mutex
	statusRecords  map[string]*subscriptionRecord
	statusHistory  []string
	statusSequence uint64
	statusDone     chan struct{}
	statusStop     chan struct{}
	statusWake     chan struct{}
	logger         *slog.Logger
	pool           *pool.Pool
	aggregator     *aggregator.Aggregator
	// plans are the read methods driven by explicit execution plans; their
	// Normalize capability supplies standalone comparison keys.
	plans map[string]rpcengine.ReadPlan
	// reference is the runtime-owned anchor establishment service; the facade
	// only queries it (AnchorBlockHash and friends), never replaces it.
	reference *runtime.ReferenceService
	// corrob is the construction-time adjudication rule; callers do not
	// configure its mode or support floor.
	corrob rpcengine.Corroboration
	// collectTimeout bounds each write and diagnostic fan-out; the read aggregator owns its
	// own copy supplied at construction.
	collectTimeout time.Duration
	// lifeCtx is the owner lifecycle signal: Close cancels it with the
	// ErrPoolClosed cause, every public operation's merged context watches
	// it, and in-flight network work converges without depending on what
	// the caller passed as its own context.
	lifeCtx context.Context
	// cancelLife fires the lifecycle signal exactly once.
	cancelLife context.CancelCauseFunc
	// closeOnce makes the close sequence — the closed mark, the lifecycle
	// cancellation, and the shared pool close — a single atomic step;
	// concurrent and repeated calls share the same complete close barrier.
	closeOnce sync.Once
	// closed is the closed mark new operations gate on.
	closed         atomic.Bool
	subscriptionMu sync.Mutex
	subscriptions  map[*attachedSubscription]struct{}
}

// Config configures one execution owner. Endpoints and Upstreams are mutually
// exclusive. Runtime observers are never decoded from YAML.
type Config struct {
	Endpoints []string
	Upstreams []Upstream
	ChainID   uint64
	Logger    *slog.Logger
	Recorder  observe.Recorder
}

// Upstream names a source and optionally declares its inferred transport.
type Upstream = config.Upstream

// Logger returns the logger shared by the core and its adapters.
func (c *Client) Logger() *slog.Logger {
	if c == nil {
		return nil
	}
	return c.logger
}

func open(cfg Config) (*Client, error) {
	if len(cfg.Endpoints) != 0 && len(cfg.Upstreams) != 0 {
		return nil, fmt.Errorf("ethguard: Endpoints and Upstreams are mutually exclusive: %w", ErrInvalidRequest)
	}
	static := config.Config{ChainID: cfg.ChainID, Upstreams: cfg.Upstreams}
	if len(cfg.Endpoints) != 0 {
		static.Upstreams = make([]config.Upstream, len(cfg.Endpoints))
		for i, endpoint := range cfg.Endpoints {
			static.Upstreams[i].Endpoint = endpoint
		}
	}
	normalized, err := config.Normalize(static)
	if err != nil {
		return nil, err
	}
	var logger observe.Recorder
	if cfg.Logger != nil {
		logger = observe.NewLog(cfg.Logger)
	}
	recorder := observe.Combine(logger, cfg.Recorder)
	runtimeBundle, err := runtime.Compose(runtime.Composition{
		ChainID:   normalized.ChainID,
		Upstreams: normalized.Upstreams,
		Recorder:  recorder,
	})
	if err != nil {
		return nil, fmt.Errorf("ethguard: %w", err)
	}
	lifeCtx, cancelLife := context.WithCancelCause(context.Background())
	return &Client{
		pool:           runtimeBundle.Pool,
		aggregator:     runtimeBundle.Aggregator,
		plans:          runtimeBundle.Plans,
		reference:      runtimeBundle.Reference,
		corrob:         runtimeBundle.Corroboration,
		collectTimeout: 0,
		logger:         cfg.Logger,
		lifeCtx:        lifeCtx,
		cancelLife:     cancelLife,
	}, nil
}

// VotingMembers reports the currently configured membership. It is a
// diagnostic snapshot; an invocation already in flight keeps its own basis.
func (c *Client) VotingMembers() int { return c.pool.Len() }

// Normalize reduces one raw response through the owning method's canonical
// form — the single owner of value parsing for a corroborated method.
// Typed callers use it instead of re-parsing raw JSON. Every registered
// method normalizes through its plan's resolver; an unregistered method has
// no canonical form and fails the call.
func (c *Client) Normalize(method string, raw json.RawMessage) (string, error) {
	plan, ok := c.plans[method]
	if !ok {
		return "", fmt.Errorf("ethguard: %s has no canonical normalizer: %w", method, rpc.ErrInvalidRequest)
	}
	return plan.Normalize(raw)
}

// Close stops the client: it marks the client closed, cancels the owner
// lifecycle (in-flight operations converge — their merged contexts carry a
// recognizable ErrPoolClosed cause), and closes the shared pool. New
// operations fail with ErrPoolClosed before any network contact. Results
// already delivered to a caller are never rewritten.
//
// It is safe to call from any number of goroutines: the mark and the
// cancellation happen exactly once, and every caller — first or concurrent —
// waits for the pool and every attached subscription delivery worker. It
// does not wait for callers to finish processing already received results.
func (c *Client) Close() {
	c.closeOnce.Do(func() {
		c.subscriptionMu.Lock()
		c.closed.Store(true)
		attached := make([]*attachedSubscription, 0, len(c.subscriptions))
		for entry := range c.subscriptions {
			attached = append(attached, entry)
		}
		c.subscriptions = nil
		c.subscriptionMu.Unlock()
		c.cancelLife(pool.ErrClosed)
		for _, entry := range attached {
			entry.life.Stop()
		}
		c.pool.Close()
		for _, entry := range attached {
			<-entry.done
		}
		c.statusMu.Lock()
		if c.statusStop != nil {
			close(c.statusStop)
		}
		c.statusMu.Unlock()
		// A host log handler may itself call Close. The bounded status logger
		// finishes independently; joining it here would wait on that handler.
	})
}

// isClosed reports the closed mark new operations gate on.
func (c *Client) isClosed() bool { return c.closed.Load() }

// Mode reports the internally selected adapter route. It is derived from the
// configured source count and cannot be changed by callers.
func (c *Client) Mode() rpc.CorroborationMode { return c.corrob.Mode }
