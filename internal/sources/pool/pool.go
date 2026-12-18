package pool

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/codermaybe/ethguard/internal/sources/endpoint"
	upstream "github.com/codermaybe/ethguard/internal/sources/transport"
)

var (
	ErrClosed               = errors.New("pool: closed")
	ErrNoSubscriptionSource = errors.New("pool: no subscription-capable source configured")

	// ErrNoEligibleSource reports that a fan-out was impossible: the pool has
	// no registered source, or none passed its eligibility gates (open
	// cooldown circuit, quarantined identity). No upstream was contacted.
	ErrNoEligibleSource = errors.New("pool: no eligible upstream source")

	// ErrAllSourcesDown reports that sources were contacted but not one
	// produced a usable response at the transport level. Individual causes
	// remain available on the returned emissions and on Decision.Faults.
	ErrAllSourcesDown = errors.New("pool: all upstream sources failed to respond")
)

// SubscriptionSources returns a stable snapshot of members whose selected
// dialer declared bounded subscription support at construction. Membership is
// fixed for the lifetime of the pool; the returned slice is a copy, so source
// health and connection state may change
// without changing the subscription's source denominator. Transport
// selection stays inside the pool composition boundary; callers receive only
// capability-bearing sources and never parse URLs.
func (p *Pool) SubscriptionSources() ([]*Source, error) {
	p.mu.RLock()
	sources := append([]*Source(nil), p.sources...)
	p.mu.RUnlock()
	out := make([]*Source, 0, len(sources))
	for _, source := range sources {
		if !source.supportsSubscriptions {
			continue
		}
		out = append(out, source)
	}
	if len(out) == 0 {
		return nil, ErrNoSubscriptionSource
	}
	return out, nil
}

// Pool is the concurrent-safe multi-source RPC manager.
// One Pool is shared by a single ethguard.Client and all caller goroutines.
//
// Membership is fixed at construction: the pool never adds or removes voting
// members at runtime. It holds sources and their health observations; health
// and scheduling may pause requests to a member, but a paused or failed member
// keeps its place in every voting basis. Collect fans a single request out to
// the eligible sources symmetrically and returns raw, unjudged results.
type Pool struct {
	mu      sync.RWMutex
	sources []*Source
	// byID is populated before NewWithMembers returns and never changed
	// afterwards, including during Close. Identity lookups need no lock.
	byID map[string]*Source

	dialer          upstream.Dialer
	expectedChainID uint64

	// Nil while open, created when shutdown starts, closed after all transports.
	closeDone chan struct{}
}

// Member is one upstream configured at pool construction.
type Member struct {
	Name string
	// URL is accepted for direct pool construction and parsed once here.
	// Runtime composition supplies the already resolved Endpoint instead.
	URL      string
	Endpoint endpoint.Endpoint
	// Dialer selects this member's immutable connection factory. Nil uses
	// the pool-wide default; it does not change membership or voting weight.
	Dialer upstream.Dialer
}

// PoolOption tunes a Pool at construction time.
type PoolOption func(*poolConfig)

type poolConfig struct {
	dialer upstream.Dialer
}

// WithDialer selects the default connection factory for members without their
// own Dialer. The composition root supplies native HTTP by default; pool
// itself has no dependency on a concrete adapter.
func WithDialer(dialer upstream.Dialer) PoolOption {
	return func(cfg *poolConfig) { cfg.dialer = dialer }
}

// NewWithMembers creates a pool whose voting membership is fixed for its
// lifetime. Membership is admitted here and never changes at runtime; health
// and scheduling may pause requests to a member, but cannot add, remove, or
// resize the voting basis.
func NewWithMembers(chainID uint64, members []Member, opts ...PoolOption) (*Pool, error) {
	var cfg poolConfig
	for _, opt := range opts {
		opt(&cfg)
	}
	p := &Pool{byID: make(map[string]*Source), dialer: cfg.dialer, expectedChainID: chainID}
	for _, member := range members {
		if _, err := p.admit(member); err != nil {
			p.Close()
			return nil, fmt.Errorf("pool: member %q: %w", member.Name, err)
		}
	}
	return p, nil
}

// admit registers one construction-time member. Calls for the same normalized
// endpoint return the same Source. Distinct endpoints must have distinct
// display names so diagnostics and metric labels cannot collide. Adapter
// selection is immutable and never creates another source registry.
func (p *Pool) admit(member Member) (*Source, error) {
	parsed := member.Endpoint
	if parsed.Kind() == 0 {
		var err error
		parsed, err = endpoint.Parse(member.URL)
		if err != nil {
			return nil, err
		}
	} else if member.URL != "" && member.URL != parsed.DialTarget() {
		return nil, fmt.Errorf("resolved endpoint and URL disagree")
	}
	name, rawURL, id := member.Name, parsed.DialTarget(), parsed.CanonicalID()

	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closeDone != nil {
		return nil, ErrClosed
	}
	if existing := p.byID[id]; existing != nil {
		if member.Dialer != nil {
			return nil, fmt.Errorf("pool: endpoint %q is already registered; an explicit adapter cannot be silently ignored", rawURL)
		}
		return existing, nil
	}
	for _, existing := range p.sources {
		if existing.name == name {
			return nil, fmt.Errorf("pool: duplicate source name %q", name)
		}
	}

	selectedDialer := member.Dialer
	if selectedDialer == nil {
		selectedDialer = p.dialer
	}
	supportsSubscriptions := false
	if capable, ok := selectedDialer.(upstream.BoundedSubscriberDialer); ok {
		supportsSubscriptions = capable.SupportsBoundedSubscriptions()
	}
	supportsBoundedReads := false
	if capable, ok := selectedDialer.(upstream.BoundedReadDialer); ok {
		supportsBoundedReads = capable.SupportsBoundedReads()
	}
	var connectionReadLimit int64
	if capable, ok := selectedDialer.(upstream.ConnectionReadLimiter); ok {
		connectionReadLimit = capable.ConnectionReadLimit()
	}
	life, cancelLife := context.WithCancel(context.Background())
	src := &Source{
		name:                  name,
		url:                   rawURL,
		id:                    id,
		dialer:                selectedDialer,
		supportsSubscriptions: supportsSubscriptions,
		supportsBoundedReads:  supportsBoundedReads,
		connectionReadLimit:   connectionReadLimit,
		expectedChainID:       p.expectedChainID,
		life:                  life,
		cancelLife:            cancelLife,
	}
	p.sources = append(p.sources, src)
	p.byID[id] = src
	return src, nil
}

// Sources returns a snapshot of the configured sources. Membership is fixed at
// construction, so the snapshot cannot gain or lose members.
func (p *Pool) Sources() []*Source {
	out, _ := p.snapshotSources(false)
	return out
}

// VotingMembers returns the exact source objects configured at construction.
// The objects are safe to retain for one invocation; a concurrent Close may
// close them, but it cannot change membership or an invocation's basis.
func (p *Pool) VotingMembers() []*Source {
	return p.Sources()
}

func (p *Pool) sourcesForCollect(opts CollectOptions) ([]*Source, error) {
	if opts.Sources != nil {
		return append([]*Source(nil), opts.Sources...), nil
	}
	if opts.SourceIDs != nil {
		return p.sourcesByIDs(opts.SourceIDs)
	}
	sources, err := p.snapshotSources(true)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	eligible := sources[:0]
	for _, src := range sources {
		if src.eligible(now) {
			eligible = append(eligible, src)
		}
	}
	return eligible, nil
}

// snapshotSources copies the registered source slice.
// When requireOpen is true, a closed pool returns ErrClosed.
func (p *Pool) snapshotSources(requireOpen bool) ([]*Source, error) {
	p.mu.RLock()
	defer p.mu.RUnlock()
	if requireOpen && p.closeDone != nil {
		return nil, ErrClosed
	}
	out := make([]*Source, len(p.sources))
	copy(out, p.sources)
	return out, nil
}

// Close releases all source connections once. Concurrent callers wait for
// every source transport to finish closing.
func (p *Pool) Close() {
	p.mu.Lock()
	if done := p.closeDone; done != nil {
		p.mu.Unlock()
		<-done
		return
	}
	p.closeDone = make(chan struct{})
	// Admission is now closed, so the membership slice cannot change.
	sources := p.sources
	p.mu.Unlock()

	defer close(p.closeDone)
	for _, src := range sources {
		src.close()
	}
}

// Len returns the number of registered sources.
func (p *Pool) Len() int {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return len(p.sources)
}

func (p *Pool) isClosed() bool {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.closeDone != nil
}

// SourceByID reports the registered source with this identity. Membership is
// fixed at construction, so a found source is a live member and a missing ID
// is an unknown member. A closed pool keeps its objects addressable for
// callers that still hold them; it does not change membership.
func (p *Pool) SourceByID(id string) (*Source, bool) {
	source := p.byID[id]
	return source, source != nil
}

func (p *Pool) sourcesByIDs(ids []string) ([]*Source, error) {
	p.mu.RLock()
	defer p.mu.RUnlock()
	if p.closeDone != nil {
		return nil, ErrClosed
	}
	selected := make(map[string]bool, len(ids))
	for _, id := range ids {
		if selected[id] || p.byID[id] == nil {
			return nil, fmt.Errorf("pool: invalid fixed membership: %w", ErrNoEligibleSource)
		}
		selected[id] = true
	}
	out := make([]*Source, 0, len(ids))
	for _, src := range p.sources {
		if selected[src.id] {
			out = append(out, src)
		}
	}
	return out, nil
}
