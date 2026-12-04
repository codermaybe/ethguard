package runtime

// The production composition root. The ethguard facade parses business
// options; this package assembles them into the running execution graph: the
// source pool with its transport dialers, the library-owned corroboration
// policy, the reference establishment resolver, the method catalog, and the
// aggregate execution pipeline. Concrete transport knowledge is deliberately
// owned here, so no other package links a concrete transport.

import (
	"fmt"
	"time"

	"github.com/codermaybe/ethguard/config"
	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/internal/sources/endpoint"
	"github.com/codermaybe/ethguard/internal/sources/pool"
	"github.com/codermaybe/ethguard/internal/sources/transport"
	nativehttp "github.com/codermaybe/ethguard/internal/sources/transport/http"
	"github.com/codermaybe/ethguard/internal/sources/transport/ipc"
	"github.com/codermaybe/ethguard/internal/sources/transport/wss"
	"github.com/codermaybe/ethguard/observe"
	"github.com/codermaybe/ethguard/rpc"
)

// Composition is the business configuration one client runtime is composed
// from: the source fleet with its per-source transport, the freshness sampler,
// the observability sink, and the establishment strategy.
type Composition struct {
	PublicMemory        bool
	MaxMemoryBytes      uint64
	OwnerStructureBytes uint64
	// ChainID optionally constrains upstreams to one Ethereum network. Zero
	// leaves chain identity validation to the pool.
	ChainID uint64
	// Upstreams is the configured source fleet. Compose normalizes it before
	// assembling the runtime.
	Upstreams []config.Upstream
	// Recorder receives one event per aggregate decision. Nil degrades to a
	// silent sink — the facade resolves its logger fallback before composing.
	Recorder observe.Recorder
	// CollectTimeout bounds each aggregate collection and write fan-out.
	CollectTimeout time.Duration
	// CallMemory is available only to internal construction experiments.
	// Public client configuration never exposes these uncalibrated values.
	CallMemory *CallMemoryPolicy
	// FullCoreDiagnostics is an internal diagnostic mode. A controlled
	// runtime also requires explicit limits in each configured workset.
	FullCoreDiagnostics bool
}

// Compose assembles one client runtime from business configuration: the
// source pool with its transport dialers, the library-owned corroboration
// policy (majority with a support floor of two, forwarded with no floor for a
// single-source fleet — decisions 0029 and 0030), the reference establishment
// resolver, the method catalog, and the aggregate execution pipeline. Dialing
// each source is deferred until its first call. Configuration errors are returned
// directly; errors after configuration admission carry the ethguard prefix.
func Compose(in Composition) (_ *Runtime, err error) {
	if in.CallMemory != nil {
		if err := validateDuplexMemory(in.CallMemory.Duplex); err != nil {
			return nil, err
		}
	}
	normalized, err := config.Normalize(config.Config{Upstreams: in.Upstreams})
	if err != nil {
		return nil, err
	}
	in.Upstreams = normalized.Upstreams
	var publicPlan MemoryPlan
	var planOverflow bool
	if in.PublicMemory {
		topology, overflow := configuredMemoryTopology(in.Upstreams, in.OwnerStructureBytes)
		var planErr error
		publicPlan, planErr = DefaultMemoryPlan(topology)
		planOverflow = overflow || planErr != nil
		if in.MaxMemoryBytes != 0 {
			if planOverflow {
				return nil, fmt.Errorf("ethguard: memory configuration is invalid or overflows: %w", rpc.ErrInvalidRequest)
			}
			if in.MaxMemoryBytes < publicPlan.MinimumBytes {
				return nil, fmt.Errorf("ethguard: memory capacity %d is below normalized configuration minimum %d: %w", in.MaxMemoryBytes, publicPlan.MinimumBytes, rpc.ErrInvalidRequest)
			}
			publicPlan.Policy.CapacityBytes = in.MaxMemoryBytes
			in.CallMemory = &publicPlan.Policy
		}
	}
	var observed *Runtime
	httpDialer := nativehttp.NewDialer()
	if in.PublicMemory && in.MaxMemoryBytes != 0 {
		httpDialer.Finite = true
	}
	if in.PublicMemory && in.MaxMemoryBytes == 0 {
		httpDialer.ObserveHeader = func(header int64) transport.MemoryObservation { return observed.observeHTTPHeader(header) }
	}
	beginConnection := func() transport.MemoryObservation { return observed.observeDuplexConnection() }
	defer func() {
		if err != nil {
			err = fmt.Errorf("ethguard: %w", err)
		}
	}()
	poolOpts := make([]pool.PoolOption, 0, 2)
	poolOpts = append(poolOpts, pool.WithDialer(httpDialer))

	members := make([]pool.Member, 0, len(in.Upstreams))
	for _, upstream := range in.Upstreams {
		parsed, parseErr := endpoint.Parse(upstream.Endpoint)
		if parseErr != nil {
			return nil, fmt.Errorf("source %q: %w", upstream.ID, parseErr)
		}
		member := pool.Member{Name: upstream.ID, Endpoint: parsed}
		switch upstream.Transport {
		case config.TransportNativeHTTP:
			member.Dialer = httpDialer
		case config.TransportWSS:
			dialer := wss.NewDialer()
			if in.PublicMemory && in.MaxMemoryBytes == 0 {
				dialer.BeginMemory = beginConnection
			}
			if in.CallMemory != nil && in.CallMemory.Duplex != (DuplexMemoryPolicy{}) {
				policy := in.CallMemory.Duplex
				dialer.ReadLimit, dialer.MessageTimeout = policy.ReadLimit, policy.MessageTimeout
				dialer.PendingMessages, dialer.PendingBytes = policy.PendingMessages, policy.PendingBytes
			}
			member.Dialer = dialer
		case config.TransportIPC:
			dialer := ipc.NewDialer()
			if in.PublicMemory && in.MaxMemoryBytes == 0 {
				dialer.BeginMemory = beginConnection
			}
			if in.CallMemory != nil && in.CallMemory.Duplex != (DuplexMemoryPolicy{}) {
				policy := in.CallMemory.Duplex
				dialer.ReadLimit, dialer.MessageTimeout = policy.ReadLimit, policy.MessageTimeout
				dialer.PendingMessages, dialer.PendingBytes = policy.PendingMessages, policy.PendingBytes
			}
			member.Dialer = dialer
		default:
			return nil, fmt.Errorf("source %q: unsupported transport %q", upstream.ID, upstream.Transport)
		}
		members = append(members, member)
	}
	rpcPool, err := pool.NewWithMembers(in.ChainID, members, poolOpts...)
	if err != nil {
		return nil, fmt.Errorf("register upstreams: %w", err)
	}
	composed := false
	defer func() {
		if !composed {
			rpcPool.Close()
		}
	}()
	// The voting basis must stay exactly what the configuration declared:
	// pool folds spelling variants of one endpoint (case, default port,
	// trailing slash) into one member, and a silent fold would shrink the
	// basis below the operator's declared trust set. Config rejects
	// normalized duplicates first; this check is the composition-side
	// backstop for the declared voting basis.
	if got, want := rpcPool.Len(), len(in.Upstreams); got != want {
		return nil, fmt.Errorf("register upstreams: %d configured upstreams collapsed to %d pool members: remove duplicate endpoints after normalization (scheme/host case, default ports, trailing slash)", want, got)
	}

	// The library owns the corroboration policy. It snapshots the fixed basis
	// for each invocation and derives the support threshold internally.
	mode := rpc.CorroborationMajority
	if len(in.Upstreams) == 1 {
		mode = rpc.CorroborationForwarded
	}
	floor := 2
	if mode == rpc.CorroborationForwarded {
		floor = 0
	}
	corrob, err := adjudication.NewCorroboration(mode, floor)
	if err != nil {
		return nil, err
	}

	bundle, err := Build(Inputs{
		Pool:                rpcPool,
		Recorder:            in.Recorder,
		CollectTimeout:      in.CollectTimeout,
		Corroboration:       corrob,
		CallMemory:          in.CallMemory,
		FullCoreDiagnostics: in.FullCoreDiagnostics,
	})
	if err != nil {
		return nil, err
	}
	if in.PublicMemory {
		if in.MaxMemoryBytes == 0 {
			bundle.installObservation(publicPlan, planOverflow)
		} else {
			bundle.callMemory.metrics.incomplete = true
		}
	}
	observed = bundle
	composed = true
	return bundle, nil
}
