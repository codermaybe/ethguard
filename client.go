package ethguard

import (
	"context"
	"encoding/json"
	"log/slog"

	"github.com/codermaybe/ethguard/internal/client"
	"github.com/codermaybe/ethguard/observe"
	"github.com/codermaybe/ethguard/rpc"
)

// Client provides native Ethereum RPC reads, writes, and subscriptions.
type Client struct {
	impl *client.Client
}

// Config configures one execution owner. Endpoints and Upstreams are mutually
// exclusive. Runtime observers are assigned in Go after loading YAML.
type Config struct {
	Endpoints []string
	Upstreams []Upstream
	ChainID   uint64
	Logger    *slog.Logger
	Recorder  observe.Recorder
}

// Upstream names an endpoint and optionally declares its transport.
type Upstream = client.Upstream

// Dial constructs a lazy client from distinct endpoints. One endpoint selects
// Forwarded operation. Multiple endpoints retain a fixed majority.
func Dial(endpoints ...string) (*Client, error) {
	return Open(Config{Endpoints: endpoints})
}

// DialContext checks cancellation at entry. Later calls use their own contexts.
func DialContext(ctx context.Context, endpoints ...string) (*Client, error) {
	return OpenContext(ctx, Config{Endpoints: endpoints})
}

// Open validates the configuration and constructs a lazy client.
func Open(cfg Config) (*Client, error) {
	return wrapClient(client.Open(client.Config(cfg)))
}

// OpenContext checks cancellation at entry without binding the client's lifetime.
func OpenContext(ctx context.Context, cfg Config) (*Client, error) {
	return wrapClient(client.OpenContext(ctx, client.Config(cfg)))
}

func wrapClient(impl *client.Client, err error) (*Client, error) {
	if err != nil {
		return nil, err
	}
	return &Client{impl: impl}, nil
}

// LoadConfig loads static YAML configuration for use with Open.
func LoadConfig(path string) (Config, error) {
	cfg, err := client.LoadConfig(path)
	return Config(cfg), err
}

// Logger returns the logger shared by the native client and its adapters.
func (c *Client) Logger() *slog.Logger {
	if c == nil {
		return nil
	}
	return c.impl.Logger()
}

// Status reads cached source health and subscription progress.
func (c *Client) Status() StatusReport {
	var impl *client.Client
	if c != nil {
		impl = c.impl
	}
	return impl.Status()
}

// VotingMembers reports the currently configured membership. It is a
// diagnostic snapshot; an invocation already in flight keeps its own basis.
func (c *Client) VotingMembers() int {
	return c.impl.VotingMembers()
}

// Normalize reduces one raw response through the owning method's canonical
// form — the single owner of value parsing for a corroborated method.
// Typed callers use it instead of re-parsing raw JSON. Every registered
// method normalizes through its plan's resolver; an unregistered method has
// no canonical form and fails the call.
func (c *Client) Normalize(method string, raw json.RawMessage) (string, error) {
	return c.impl.Normalize(method, raw)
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
	c.impl.Close()
}

// Mode reports the internally selected adapter route. It is derived from the
// configured source count and cannot be changed by callers.
func (c *Client) Mode() rpc.CorroborationMode {
	return c.impl.Mode()
}

// Sources returns configured members in construction order, including members
// currently paused by scheduling gates. Each call owns its returned slice.
func (c *Client) Sources() []SourceSnapshot {
	return c.impl.Sources()
}

// Sample sends one raw diagnostic request to each currently eligible source.
// It uses the collection timeout and the default cooldown and latest-tip gates,
// accounts transport health, and returns source order without method admission,
// reference establishment, or adjudication. Evidence is empty. Observations are
// retained when collection also returns an error.
//
// Parameters are frozen before dispatch. Returned result and protocol-error
// bytes are complete and caller-owned; error causes are immutable shared values.
func (c *Client) Sample(ctx context.Context, method string, params ...any) ([]rpc.Observation, error) {
	return c.impl.Sample(ctx, method, params...)
}
