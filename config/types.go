package config

import "github.com/codermaybe/ethguard/internal/sources/endpoint"

// Config is the top-level EthGuard configuration. The same fields are
// available to YAML users and are mapped to ethguard.Config by LoadConfig.
type Config struct {
	// MaxMemoryBytes scales heavy call and subscription concurrency. Zero uses
	// the default slot counts. This setting does not cap heap usage or RSS.
	MaxMemoryBytes uint64 `yaml:"max_memory_bytes" json:"max_memory_bytes"`
	// ChainID optionally constrains upstreams to one Ethereum network. Zero
	// leaves chain identity validation to the caller.
	ChainID uint64 `yaml:"chain_id" json:"chain_id"`
	// Upstreams is the list of Ethereum JSON-RPC providers to manage.
	Upstreams []Upstream `yaml:"upstreams" json:"upstreams"`
}

// Transport selects a source's raw-call adapter at construction.
type Transport string

const (
	TransportNativeHTTP Transport = endpoint.TransportNativeHTTP
	TransportWSS        Transport = endpoint.TransportWSS
	TransportIPC        Transport = endpoint.TransportIPC
)

// Upstream describes a single RPC provider.
type Upstream struct {
	// ID is a configured display name for diagnostics and metrics, not the
	// canonical endpoint identity in rpc.SourceRef.ID. Empty programmatic
	// values and omitted YAML values receive an unused rpc-N name.
	ID string `yaml:"id" json:"id"`
	// Endpoint is a network URL or an explicit local IPC path. Configuration
	// loading freezes relative paths to an absolute target against process cwd.
	Endpoint string `yaml:"endpoint" json:"endpoint"`
	// Transport is inferred when empty. An explicit selection must match Endpoint.
	Transport Transport `yaml:"transport,omitempty" json:"transport,omitempty"`
}
