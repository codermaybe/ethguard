package client

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"sync"

	"github.com/codermaybe/ethguard/config"
	"github.com/codermaybe/ethguard/internal/runtime"
	sub "github.com/codermaybe/ethguard/internal/subscription"
	"github.com/codermaybe/ethguard/internal/subscription/bridge"
	"github.com/codermaybe/ethguard/observe"
	"github.com/codermaybe/ethguard/rpc"
)

// Client owns native ethapi reads, decisions, atomic subscriptions, and writes.
// Single-source reads are Forwarded; multi-source reads follow each method's
// corroboration contract. Multiple goroutines may use one Client concurrently;
// connections are owned and reused by the internal RPC management pool.
type Client struct {
	*owner
	adapter             *adapterExecution
	subscriptionAdapter *adapterSubscription
}

// owner is shared by the public client and every short-lived adapter view.
// Its locks, registry and lifecycle are never copied into an execution view.
type owner struct {
	subscriptionStatus *sub.StatusTracker
	delivery           bridge.Registry
	logger             *slog.Logger
	runtime            *runtime.Runtime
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
	return openWithCallMemory(cfg, nil)
}

// openWithCallMemory is the sole construction body. The private policy seam
// permits internal lifecycle experiments without extending the public Config
// alias or enabling an uncalibrated budget by default.
func openWithCallMemory(cfg Config, policy *runtime.CallMemoryPolicy) (*Client, error) {
	if len(cfg.Endpoints) != 0 && len(cfg.Upstreams) != 0 {
		return nil, fmt.Errorf("ethguard: Endpoints and Upstreams are mutually exclusive: %w", ErrInvalidRequest)
	}
	upstreams := cfg.Upstreams
	if len(cfg.Endpoints) != 0 {
		upstreams = make([]Upstream, len(cfg.Endpoints))
		for i, endpoint := range cfg.Endpoints {
			upstreams[i].Endpoint = endpoint
		}
	}
	var logger observe.Recorder
	if cfg.Logger != nil {
		logger = observe.NewLog(cfg.Logger)
	}
	recorder := observe.Combine(logger, cfg.Recorder)
	engine, err := runtime.Compose(runtime.Composition{
		ChainID:    cfg.ChainID,
		Upstreams:  upstreams,
		Recorder:   recorder,
		CallMemory: policy,
	})
	if err != nil {
		return nil, err
	}
	lifeCtx, cancelLife := context.WithCancelCause(context.Background())
	return &Client{owner: &owner{
		runtime:            engine,
		logger:             cfg.Logger,
		subscriptionStatus: sub.NewStatusTracker(lifeCtx, cfg.Logger, statusError),
		lifeCtx:            lifeCtx,
		cancelLife:         cancelLife,
	}}, nil
}

// VotingMembers reports the currently configured membership. It is a
// diagnostic snapshot; an invocation already in flight keeps its own basis.
func (c *Client) VotingMembers() int { return c.runtime.VotingMembers() }

// Normalize reduces one raw response through the owning method's canonical
// form — the single owner of value parsing for a corroborated method.
// Typed callers use it instead of re-parsing raw JSON. Every registered
// method normalizes through its plan's resolver; an unregistered method has
// no canonical form and fails the call.
func (c *Client) Normalize(method string, raw json.RawMessage) (string, error) {
	return c.runtime.Normalize(method, raw)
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
// does not wait for ordinary calls to finish typed projection or publication.
// Such calls retain their reservations until their own cleanup completes.
func (c *Client) Close() {
	c.closeOnce.Do(func() {
		stopDelivery, waitDelivery := c.delivery.Seal()
		c.cancelLife(ErrPoolClosed)
		stopDelivery()
		c.runtime.Close()
		waitDelivery()
		if c.subscriptionStatus != nil {
			c.subscriptionStatus.Close()
		}
	})
}

// isClosed reports the closed mark new operations gate on.
func (c *Client) isClosed() bool { return c.delivery.Closed() }

// Mode reports the internally selected adapter route. It is derived from the
// configured source count and cannot be changed by callers.
func (c *Client) Mode() rpc.CorroborationMode { return c.runtime.Mode() }
