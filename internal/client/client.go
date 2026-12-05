package client

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"sync"
	"unsafe"

	"github.com/codermaybe/ethguard/config"
	"github.com/codermaybe/ethguard/internal/runtime"
	"github.com/codermaybe/ethguard/internal/sources/endpoint"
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
	adapter                 *adapterExecution
	subscriptionAdapter     *adapterSubscription
	observation             *adapterObservation
	subscriptionObservation *adapterSubscriptionObservation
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
	// MaxMemoryBytes is the nominal total reservation limit. Zero observes
	// existing lifetimes without enabling admission or changing call behavior.
	MaxMemoryBytes uint64 `yaml:"max_memory_bytes" json:"max_memory_bytes"`
	Endpoints      []string
	Upstreams      []Upstream
	ChainID        uint64
	Logger         *slog.Logger
	Recorder       observe.Recorder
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
// retains explicit internal policies while public zero values observe and
// positive values select the deterministic nominal policy.
func openWithCallMemory(cfg Config, policy *runtime.CallMemoryPolicy) (*Client, error) {
	if cfg.MaxMemoryBytes != 0 {
		if policy != nil {
			return nil, fmt.Errorf("ethguard: conflicting memory configuration: %w", ErrInvalidRequest)
		}
		if bounds, err := runtime.CheckBorrowedMemory(cfg.MaxMemoryBytes, cfg.Endpoints, cfg.Upstreams); err != nil {
			if bounds.MinimumBytes != 0 {
				return nil, fmt.Errorf("ethguard: memory capacity %d is below borrowed configuration minimum %d: %w", cfg.MaxMemoryBytes, bounds.MinimumBytes, ErrInvalidRequest)
			}
			return nil, fmt.Errorf("ethguard: memory configuration is invalid or overflows: %w", ErrInvalidRequest)
		}
		for _, value := range cfg.Endpoints {
			if endpoint.RequiresWorkingDirectory(value) {
				return nil, relativeMemoryEndpointError()
			}
		}
		for _, upstream := range cfg.Upstreams {
			if endpoint.RequiresWorkingDirectory(upstream.Endpoint) {
				return nil, relativeMemoryEndpointError()
			}
		}
	}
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
		ChainID:             cfg.ChainID,
		Upstreams:           upstreams,
		Recorder:            recorder,
		CallMemory:          policy,
		PublicMemory:        policy == nil,
		MaxMemoryBytes:      cfg.MaxMemoryBytes,
		OwnerStructureBytes: uint64(unsafe.Sizeof(owner{})) + uint64(unsafe.Sizeof(Client{})) + uint64(unsafe.Sizeof(sub.StatusTracker{})),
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

// Normalize returns the registered method's standalone comparison key for a
// raw response. The key can be a decimal number or method-specific text; it is
// distinct from canonical business JSON and the final typed value. This uses
// the method's read plan without executing a request or establishing a result
// guarantee. An unregistered method fails with ErrInvalidRequest.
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

func relativeMemoryEndpointError() error {
	return fmt.Errorf("ethguard: bounded construction requires absolute IPC paths; normalize or load configuration first: %w", ErrInvalidRequest)
}
