package client

import (
	"context"
	"fmt"

	"github.com/codermaybe/ethguard/config"
)

// Dial constructs a lazy client from distinct endpoints. One endpoint selects
// explicit Forwarded operation; multiple endpoints retain a fixed majority.
func Dial(endpoints ...string) (*Client, error) { return Open(Config{Endpoints: endpoints}) }

// DialContext checks cancellation at entry without binding the client lifetime.
func DialContext(ctx context.Context, endpoints ...string) (*Client, error) {
	return OpenContext(ctx, Config{Endpoints: endpoints})
}

// Open validates the complete configuration and constructs a lazy client.
func Open(cfg Config) (*Client, error) { return open(cfg) }

// OpenContext checks cancellation at entry. Later operations use their own
// contexts; this context is never retained as the client's lifetime.
func OpenContext(ctx context.Context, cfg Config) (*Client, error) {
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("ethguard: construction canceled at entry: %w", err)
	}
	return open(cfg)
}

// LoadConfig strictly loads static YAML fields. Runtime observers can be
// assigned to the returned value before Open validates and constructs it.
func LoadConfig(path string) (Config, error) {
	cfg, err := config.LoadFile(path)
	if err != nil {
		return Config{}, err
	}
	return Config{ChainID: cfg.ChainID, Upstreams: cfg.Upstreams, MaxMemoryBytes: cfg.MaxMemoryBytes}, nil
}
