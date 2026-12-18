package pool

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"math/big"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/codermaybe/ethguard/internal/jsonsafe"
	upstream "github.com/codermaybe/ethguard/internal/sources/transport"
	"github.com/codermaybe/ethguard/rpc"
)

type declaredReadDialer struct {
	contractDialer
	enabled atomic.Bool
	checks  atomic.Int32
}

func (d *declaredReadDialer) SupportsBoundedReads() bool {
	d.checks.Add(1)
	return d.enabled.Load()
}

func newDeclaredReadDialer(peer upstream.Transport, enabled bool) *declaredReadDialer {
	d := &declaredReadDialer{contractDialer: contractDialer{transport: peer}}
	d.enabled.Store(enabled)
	return d
}

type boundedBusinessPeer struct {
	contractTransport
	capsMu       sync.Mutex
	businessCaps []int64
}

func (p *boundedBusinessPeer) CallBounded(ctx context.Context, limit int64, method string, params ...any) rpc.Response {
	p.capsMu.Lock()
	p.businessCaps = append(p.businessCaps, limit)
	p.capsMu.Unlock()
	return p.Call(ctx, method, params...)
}

type boundedReadPeer struct {
	boundedBusinessPeer
	probeMu      sync.Mutex
	identityCaps []int64
	probe        func(context.Context, int64) (*big.Int, error)
}

func (p *boundedReadPeer) ChainIDBounded(ctx context.Context, limit int64) (*big.Int, error) {
	p.probeMu.Lock()
	p.identityCaps = append(p.identityCaps, limit)
	p.probeMu.Unlock()
	if p.probe != nil {
		return p.probe(ctx, limit)
	}
	return p.ChainID(ctx)
}

func newBoundedReadPeer() *boundedReadPeer {
	p := &boundedReadPeer{}
	p.chainID = big.NewInt(1)
	p.result = json.RawMessage(`"0x1"`)
	return p
}

func runBoundedReadRoute(ctx context.Context, p *Pool, route string, opts CollectOptions) ([]Emission, error) {
	switch route {
	case "collect":
		return p.Collect(ctx, "m", nil, opts)
	case "forward":
		return p.Forward(ctx, "m", nil, opts)
	case "stream":
		return p.drainReadStream(ctx, "m", nil, opts)
	default:
		panic("unknown test route")
	}
}

func TestBoundedReadCapabilityIsFrozenWithoutDial(t *testing.T) {
	peer := newBoundedReadPeer()
	dialer := newDeclaredReadDialer(peer, true)
	p, err := NewWithMembers(0, []Member{{Name: "declared", URL: "wss://declared.example", Dialer: dialer}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Close)
	dialer.enabled.Store(false)
	for range 2 {
		if err := p.CheckBoundedRead(1024, 256); err != nil {
			t.Fatal(err)
		}
	}
	if dialer.dialCount() != 0 || dialer.checks.Load() != 1 || p.Len() != 1 {
		t.Fatalf("dials=%d capability checks=%d members=%d", dialer.dialCount(), dialer.checks.Load(), p.Len())
	}
	emissions, err := p.Collect(t.Context(), "m", nil, CollectOptions{ResponseLimit: 1024, IdentityResponseLimit: 256})
	if err != nil || len(emissions) != 1 || emissions[0].Response.Err() != nil {
		t.Fatalf("frozen supported capability: emissions=%v err=%v", emissions, err)
	}
	_, probes, _ := peer.counts()
	if probes != 0 || len(peer.identityCaps) != 0 || len(peer.businessCaps) != 1 || peer.businessCaps[0] != 1024 {
		t.Fatalf("unconstrained identity probed or business cap lost: probes=%d identity=%v business=%v", probes, peer.identityCaps, peer.businessCaps)
	}
}

type cappedReadDialer struct{ *declaredReadDialer }

func (cappedReadDialer) ConnectionReadLimit() int64 { return 256 }

func TestBoundedReadChecksBusinessBeforeIdentity(t *testing.T) {
	dialer := cappedReadDialer{newDeclaredReadDialer(newBoundedReadPeer(), true)}
	p, err := NewWithMembers(0, []Member{{Name: "limited", URL: "wss://limited.example", Dialer: dialer}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Close)
	for _, tc := range []struct{ business, identity, first int64 }{
		{512, 1024, 512},
		{256, 1024, 1024},
	} {
		err := p.CheckBoundedRead(tc.business, tc.identity)
		if !errors.Is(err, upstream.ErrBoundedReadUnsupported) || !errors.Is(err, rpc.ErrInvalidRequest) ||
			!strings.Contains(err.Error(), fmt.Sprintf("response limit %d exceeds member 0", tc.first)) {
			t.Fatalf("limits %+v: %v", tc, err)
		}
	}
	if dialer.dialCount() != 0 {
		t.Fatal("connection limit check dialed a source")
	}
}

func TestBoundedReadPreflightChecksAllMembersBeforeAnyDial(t *testing.T) {
	for _, route := range []string{"collect", "forward", "stream"} {
		for _, expected := range []uint64{0, 1} {
			for _, scope := range []string{"fleet", "sources", "ids"} {
				if scope == "ids" && route == "stream" {
					continue // These entries already reject SourceIDs.
				}
				t.Run(fmt.Sprintf("%s/chain=%d/%s", route, expected, scope), func(t *testing.T) {
					good := newDeclaredReadDialer(newBoundedReadPeer(), true)
					bad := newDeclaredReadDialer(newBoundedReadPeer(), false)
					p, err := NewWithMembers(expected, []Member{
						{Name: "supported-first", URL: "http://good.example", Dialer: good},
						{Name: "unsupported-last", URL: "http://bad.example", Dialer: bad},
					})
					if err != nil {
						t.Fatal(err)
					}
					t.Cleanup(p.Close)
					members := p.VotingMembers()
					// A permanently gated member must not disappear before
					// capability checking. Nor may a later mutable declaration
					// change the registered contract.
					members[1].identityMu.Lock()
					members[1].identityInvalid = true
					members[1].identityMu.Unlock()
					bad.enabled.Store(true)
					opts := CollectOptions{ResponseLimit: 1024, IdentityResponseLimit: 256}
					if scope == "sources" {
						opts.Sources = members
					} else if scope == "ids" {
						opts.SourceIDs = []string{members[0].ID(), members[1].ID()}
					}
					emissions, err := runBoundedReadRoute(t.Context(), p, route, opts)
					if !errors.Is(err, upstream.ErrBoundedReadUnsupported) || errors.Is(err, rpc.ErrMemoryBudget) || len(emissions) != 0 {
						t.Fatalf("emissions=%v error=%v", emissions, err)
					}
					if good.dialCount() != 0 || bad.dialCount() != 0 || bad.checks.Load() != 1 || p.Len() != 2 {
						t.Fatalf("dials=%d/%d checks=%d members=%d", good.dialCount(), bad.dialCount(), bad.checks.Load(), p.Len())
					}
					for _, member := range members {
						if h := member.Health(); h.Successes != 0 || h.Failures != 0 {
							t.Fatalf("preflight changed health: %+v", h)
						}
					}
				})
			}
		}
	}
}

func TestBoundedReadRejectsInvalidLimitsBeforeDial(t *testing.T) {
	for _, route := range []string{"collect", "forward", "stream"} {
		for _, limits := range [][2]int64{{0, 1}, {-1, 0}, {1, -1}, {-1, 1}, {math.MaxInt64, 1}, {1, math.MaxInt64}, {jsonsafe.MaxBodyBytes + 1, 0}} {
			t.Run(fmt.Sprintf("%s/%d/%d", route, limits[0], limits[1]), func(t *testing.T) {
				dialer := newDeclaredReadDialer(newBoundedReadPeer(), true)
				p, err := NewWithMembers(0, []Member{{Name: "s", URL: "http://example.test", Dialer: dialer}})
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(p.Close)
				opts := CollectOptions{ResponseLimit: limits[0], IdentityResponseLimit: limits[1]}
				if _, err := runBoundedReadRoute(t.Context(), p, route, opts); !errors.Is(err, rpc.ErrInvalidRequest) || errors.Is(err, rpc.ErrMemoryBudget) {
					t.Fatalf("invalid limit error=%v", err)
				}
				ctx, cancel := context.WithCancel(t.Context())
				cancel()
				if _, err := runBoundedReadRoute(ctx, p, route, opts); !errors.Is(err, context.Canceled) {
					t.Fatalf("cancellation did not take precedence: %v", err)
				}
				if dialer.dialCount() != 0 {
					t.Fatal("invalid or canceled request dialed")
				}
			})
		}
	}
}

func TestBoundedReadCompositeContractStillPreflightsAllMembers(t *testing.T) {
	for _, supported := range []bool{false, true} {
		t.Run(fmt.Sprintf("supported=%t", supported), func(t *testing.T) {
			peer := newBoundedReadPeer()
			dialer := newDeclaredReadDialer(peer, supported)
			p, err := NewWithMembers(1, []Member{{Name: "s", URL: "http://example.test", Dialer: dialer}})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(p.Close)
			calls := 0
			opts := CollectOptions{ResponseLimit: 1024, IdentityResponseLimit: 256, Read: func(ctx context.Context, src *Source) Emission {
				calls++
				return Emission{Response: p.CallSourceWithLimits(ctx, src, "m", nil, 512, 256)}
			}}
			emissions, err := runBoundedReadRoute(t.Context(), p, "stream", opts)
			if !supported {
				if !errors.Is(err, upstream.ErrBoundedReadUnsupported) || errors.Is(err, rpc.ErrMemoryBudget) || calls != 0 || dialer.dialCount() != 0 {
					t.Fatalf("unsupported callback reached work: calls=%d err=%v", calls, err)
				}
				return
			}
			if err != nil || calls != 1 || len(emissions) != 1 || emissions[0].Response.Err() != nil || len(peer.businessCaps) != 1 || peer.businessCaps[0] != 512 || len(peer.identityCaps) != 1 || peer.identityCaps[0] != 256 {
				t.Fatalf("bounded callback lost caps: emissions=%v err=%v caps=%v/%v", emissions, err, peer.businessCaps, peer.identityCaps)
			}
		})
	}
}

func TestBoundedReadChecksTransportBeforeIdentityProbe(t *testing.T) {
	for _, route := range []string{"collect", "forward", "stream"} {
		for _, business := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/business-capability=%v", route, business), func(t *testing.T) {
				plain := &contractTransport{chainID: big.NewInt(1), result: json.RawMessage(`"0x1"`)}
				var peer upstream.Transport = plain
				if business {
					bounded := &boundedBusinessPeer{}
					bounded.chainID = big.NewInt(1)
					bounded.result = json.RawMessage(`"0x1"`)
					peer, plain = bounded, &bounded.contractTransport
				}
				dialer := newDeclaredReadDialer(peer, true) // Declared support is deliberately false.
				p, err := NewWithMembers(1, []Member{{Name: "s", URL: "http://example.test", Dialer: dialer}})
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(p.Close)
				emissions, err := runBoundedReadRoute(t.Context(), p, route, CollectOptions{ResponseLimit: 1024, IdentityResponseLimit: 256, DeferHealth: true})
				if len(emissions) != 1 {
					t.Fatalf("emissions=%v err=%v", emissions, err)
				}
				e := emissions[0]
				if !errors.Is(e.Response.Err(), upstream.ErrBoundedReadUnsupported) || errors.Is(e.Response.Err(), rpc.ErrMemoryBudget) || e.Response.Exchange.Progress != rpc.ExchangeNotStarted {
					t.Fatalf("capability response=%+v", e.Response)
				}
				e.FinalizeHealth(e.Response.Err())
				if calls, probes, _ := plain.counts(); calls != 0 || probes != 0 || dialer.dialCount() != 1 {
					t.Fatalf("instance mismatch sent or retried: calls=%d probes=%d dials=%d", calls, probes, dialer.dialCount())
				}
				if h := e.Src.Health(); h.Successes != 0 || h.Failures != 0 {
					t.Fatalf("adapter contract failure blamed provider: %+v", h)
				}
			})
		}
	}
}

func TestBoundedReadKeepsLegacyResponseOnlyPath(t *testing.T) {
	for _, responseLimit := range []int64{0, 1024} {
		t.Run(fmt.Sprint(responseLimit), func(t *testing.T) {
			peer := &boundedBusinessPeer{}
			peer.chainID, peer.result = big.NewInt(1), json.RawMessage(`"0x1"`)
			dialer := &contractDialer{transport: peer} // No new declaration or bounded probe.
			p, err := NewWithMembers(1, []Member{{Name: "s", URL: "http://example.test", Dialer: dialer}})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(p.Close)
			emissions, err := p.Collect(t.Context(), "m", nil, CollectOptions{ResponseLimit: responseLimit})
			if err != nil || len(emissions) != 1 || emissions[0].Response.Err() != nil {
				t.Fatalf("legacy result=%v error=%v", emissions, err)
			}
			if calls, probes, _ := peer.counts(); calls != 1 || probes != 1 {
				t.Fatalf("legacy calls=%d probes=%d", calls, probes)
			}
			if responseLimit == 0 && len(peer.businessCaps) != 0 || responseLimit > 0 && (len(peer.businessCaps) != 1 || peer.businessCaps[0] != responseLimit) {
				t.Fatalf("legacy cap=%d actual=%v", responseLimit, peer.businessCaps)
			}
		})
	}
}

func TestBoundedReadLegacyMissingCallerIsCapabilityFailure(t *testing.T) {
	for _, route := range []string{"collect", "forward", "stream"} {
		t.Run(route, func(t *testing.T) {
			peer := &contractTransport{chainID: big.NewInt(1), result: json.RawMessage(`"0x1"`)}
			dialer := &contractDialer{transport: peer}
			p, err := NewWithMembers(1, []Member{{Name: "s", URL: "http://example.test", Dialer: dialer}})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(p.Close)
			emissions, err := runBoundedReadRoute(t.Context(), p, route, CollectOptions{ResponseLimit: 1024, DeferHealth: true})
			if len(emissions) != 1 {
				t.Fatalf("legacy emissions=%v err=%v", emissions, err)
			}
			e := emissions[0]
			if !errors.Is(e.Response.Err(), upstream.ErrBoundedReadUnsupported) || errors.Is(e.Response.Err(), rpc.ErrMemoryBudget) || e.Response.Exchange.Progress != rpc.ExchangeNotStarted {
				t.Fatalf("legacy capability error became resource/progress: %+v", e.Response)
			}
			if disposition := Disposition(e.Response, nil, nil); disposition.Retryable || disposition.HealthDelta != 0 || !disposition.LocalExcluded {
				t.Fatalf("legacy capability disposition=%+v", disposition)
			}
			e.FinalizeHealth(e.Response.Err())
			if h := e.Src.Health(); h.Successes != 0 || h.Failures != 0 {
				t.Fatalf("legacy capability changed health: %+v", h)
			}
			// The legacy path still verifies identity before discovering that
			// the returned instance cannot enforce its business-only ceiling.
			if calls, probes, _ := peer.counts(); calls != 0 || probes != 1 || dialer.dialCount() != 1 {
				t.Fatalf("legacy calls=%d probes=%d dials=%d", calls, probes, dialer.dialCount())
			}
			if route != "stream" && (!errors.Is(err, upstream.ErrBoundedReadUnsupported) || errors.Is(err, rpc.ErrMemoryBudget)) {
				t.Fatalf("legacy aggregate error=%v", err)
			}
		})
	}
}

func TestBoundedReadIdentityAndBusinessCapsRemainIndependent(t *testing.T) {
	for _, route := range []string{"collect", "forward", "stream"} {
		t.Run(route, func(t *testing.T) {
			peer := newBoundedReadPeer()
			dialer := newDeclaredReadDialer(peer, true)
			p, err := NewWithMembers(1, []Member{{Name: "s", URL: "http://example.test", Dialer: dialer}})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(p.Close)
			for range 2 {
				emissions, err := runBoundedReadRoute(t.Context(), p, route, CollectOptions{ResponseLimit: 1024, IdentityResponseLimit: 256})
				if err != nil || len(emissions) != 1 || emissions[0].Response.Err() != nil || emissions[0].Response.Exchange.Progress != rpc.ExchangeCompleted {
					t.Fatalf("result=%v error=%v", emissions, err)
				}
			}
			if calls, probes, _ := peer.counts(); calls != 2 || probes != 1 || dialer.dialCount() != 1 {
				t.Fatalf("business/probe/dial=%d/%d/%d", calls, probes, dialer.dialCount())
			}
			if len(peer.identityCaps) != 1 || peer.identityCaps[0] != 256 || len(peer.businessCaps) != 2 || peer.businessCaps[0] != 1024 || peer.businessCaps[1] != 1024 {
				t.Fatalf("identity caps=%v business caps=%v", peer.identityCaps, peer.businessCaps)
			}
		})
	}
}
