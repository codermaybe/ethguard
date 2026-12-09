package runtime

import (
	"context"
	"errors"
	"math"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/codermaybe/ethguard/internal/jsonsafe"
	"github.com/codermaybe/ethguard/internal/rpccall/methods"
	"github.com/codermaybe/ethguard/internal/sources/pool"
	"github.com/codermaybe/ethguard/internal/sources/transport"
	"github.com/codermaybe/ethguard/rpc"
)

// Explicit allowances exercise the experiment, not calibrated production costs.
func duplexMemoryTestPolicy() CallMemoryPolicy {
	policy := workloadMemoryPolicy()
	policy.BaselineBytes, policy.MaxResidents = 1<<20, 4
	policy.Duplex = DuplexMemoryPolicy{ReadLimit: 4096, MessageTimeout: time.Second, PendingMessages: 4, PendingBytes: 4096, ResidentBytes: 64 << 10}
	policy.CapacityBytes += policy.BaselineBytes + 2*policy.Duplex.ResidentBytes
	return policy
}

type duplexConstructionDialer struct {
	limit     int64
	supported bool
	dials     atomic.Int32
}

func (d *duplexConstructionDialer) ConnectionReadLimit() int64 { return d.limit }
func (d *duplexConstructionDialer) SupportsBoundedReads() bool { return d.supported }
func (d *duplexConstructionDialer) DialContext(context.Context, string) (transport.Transport, error) {
	d.dials.Add(1)
	return nil, errors.New("construction/preflight must not dial")
}

func duplexConstructionPool(t *testing.T, count int, dialer *duplexConstructionDialer) *pool.Pool {
	t.Helper()
	members := make([]pool.Member, count)
	for i := range count {
		// Unique URL and name with no network-dependent fixture construction.
		members[i] = pool.Member{Name: string(rune('a' + i)), URL: "ws://" + string(rune('a'+i)) + ".invalid", Dialer: dialer}
	}
	p, err := pool.NewWithMembers(0, members)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Close)
	return p
}

func TestMemoryDuplexValidatesExplicitLimitsAndStructuralFloor(t *testing.T) {
	base := duplexMemoryTestPolicy().Duplex
	minimum, err := minimumDuplexResident(base)
	if err != nil || minimum <= 3*uint64(base.ReadLimit)+base.PendingBytes+4096 {
		t.Fatalf("missing explicit backing/metadata floor: %d / %v", minimum, err)
	}
	for name, change := range map[string]func(*DuplexMemoryPolicy){
		"missing read limit":       func(p *DuplexMemoryPolicy) { p.ReadLimit = 0 },
		"read above JSON maximum":  func(p *DuplexMemoryPolicy) { p.ReadLimit = jsonsafe.MaxBodyBytes + 1 },
		"missing timeout":          func(p *DuplexMemoryPolicy) { p.MessageTimeout = 0 },
		"missing pending count":    func(p *DuplexMemoryPolicy) { p.PendingMessages = 0 },
		"missing pending bytes":    func(p *DuplexMemoryPolicy) { p.PendingBytes = 0 },
		"missing resident":         func(p *DuplexMemoryPolicy) { p.ResidentBytes = 0 },
		"resident below floor":     func(p *DuplexMemoryPolicy) { p.ResidentBytes = minimum - 1 },
		"pending overlap overflow": func(p *DuplexMemoryPolicy) { p.PendingBytes = math.MaxUint64 },
	} {
		t.Run(name, func(t *testing.T) {
			policy := base
			change(&policy)
			if err := validateDuplexMemory(policy); !errors.Is(err, rpc.ErrInvalidRequest) {
				t.Fatalf("invalid duplex policy accepted: %v", err)
			}
		})
	}
	base.ResidentBytes = minimum
	if err := validateDuplexMemory(base); err != nil {
		t.Fatalf("exact structural minimum rejected: %v", err)
	}
	amount, err := duplexResidentBytes(base)
	if err != nil || amount != 2*(minimum-3*uint64(base.ReadLimit))+4*uint64(base.ReadLimit)+256<<10 || amount < minimum {
		t.Fatalf("assembly backing counted twice or omitted: %d / %v", amount, err)
	}
	base.PendingBytes = math.MaxUint64 / 2
	if _, err := duplexResidentBytes(base); !errors.Is(err, rpc.ErrInvalidRequest) {
		t.Fatalf("resident metadata allowance overflow accepted: %v", err)
	}
}

func TestMemoryDuplexFleetIsResidentBeforeAnyRootOrDial(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		policy := duplexMemoryTestPolicy()
		dialer := &duplexConstructionDialer{limit: policy.Duplex.ReadLimit, supported: true}
		p := duplexConstructionPool(t, 2, dialer)
		r, err := Build(Inputs{Pool: p, CallMemory: &policy})
		if err != nil {
			t.Fatal(err)
		}
		defer r.Close()
		if usage := r.CallMemoryUsage(); usage.Residents != 2 || usage.ResidentReservedBytes != 2*policy.Duplex.ResidentBytes || usage.ReservedBytes != 0 || usage.CallCapacityBytes != policy.CapacityBytes-policy.BaselineBytes-2*policy.Duplex.ResidentBytes || dialer.dials.Load() != 0 {
			t.Fatalf("fleet was not reserved before publication: %+v, dials=%d", usage, dialer.dials.Load())
		}
		call, _, err := r.BeginCall(t.Context(), CallEntryNativeRead, methods.MethodChainID)
		if err != nil {
			t.Fatal(err)
		}
		call.Release()
		r.Close()
		synctest.Wait()
		if usage := r.CallMemoryUsage(); usage.Residents != 0 || usage.ResidentReservedBytes != 0 || usage.ReservedBytes != 0 || dialer.dials.Load() != 0 {
			t.Fatalf("unused fleet did not release after closure: %+v", usage)
		}
	})
}

func TestMemoryDuplexFleetFailureRollsBackAllAcquiredResidents(t *testing.T) {
	for _, failure := range []string{"entries", "bytes", "capability"} {
		policy := duplexMemoryTestPolicy()
		dialer := &duplexConstructionDialer{limit: policy.Duplex.ReadLimit, supported: failure != "capability"}
		p := duplexConstructionPool(t, 2, dialer)
		switch failure {
		case "entries":
			policy.MaxResidents = 1
		case "bytes":
			// The first resident and a two-member basic call fit. The second
			// resident must fail without consuming the first reservation.
			policy.CapacityBytes = policy.BaselineBytes + policy.Duplex.ResidentBytes + completeMemoryAmount(t, policy.Small, 2)
		}
		r := &Runtime{pool: p}
		if err := r.initCallMemory(&policy); err != nil {
			t.Fatal(err)
		}
		if err := r.attachConnectionMemory(); err == nil {
			t.Fatalf("impossible fleet was attached (%s)", failure)
		}
		if usage := r.CallMemoryUsage(); usage.Residents != 0 || usage.ResidentReservedBytes != 0 || usage.ReservedBytes != 0 || dialer.dials.Load() != 0 {
			t.Fatalf("failed construction (%s) leaked resident or dialed: %+v", failure, usage)
		}
	}
}

func TestMemoryDuplexRootPreflightsEveryWorksetResponseCeiling(t *testing.T) {
	for name, change := range map[string]func(*CallMemoryPolicy){
		"business":   func(p *CallMemoryPolicy) { p.Small.Limits.ResponseLimit++ },
		"identity":   func(p *CallMemoryPolicy) { p.Small.Limits.IdentityResponseLimit = p.Duplex.ReadLimit + 1 },
		"reference":  func(p *CallMemoryPolicy) { p.Small.Limits.ReferenceResponseLimit++ },
		"dependency": func(p *CallMemoryPolicy) { p.Small.Limits.DependencyResponseLimit++ },
	} {
		t.Run(name, func(t *testing.T) {
			policy := duplexMemoryTestPolicy()
			change(&policy)
			dialer := &duplexConstructionDialer{limit: policy.Duplex.ReadLimit, supported: true}
			p := duplexConstructionPool(t, 1, dialer)
			r, err := Build(Inputs{Pool: p, CallMemory: &policy})
			if err != nil {
				t.Fatal(err)
			}
			defer r.Close()
			call, decision, err := r.BeginCall(t.Context(), CallEntryNativeRead, methods.MethodChainID)
			if call != nil || !errors.Is(err, transport.ErrBoundedReadUnsupported) || !errors.Is(err, rpc.ErrInvalidRequest) || decision.Prepared != nil {
				t.Fatalf("oversized workset entered the runtime: %v / %+v / %v", call, decision, err)
			}
			if usage := r.CallMemoryUsage(); usage.Entries != 0 || usage.ReservedBytes != 0 || dialer.dials.Load() != 0 {
				t.Fatalf("preflight allocated a root or contacted a source: %+v", usage)
			}
		})
	}
}

func TestMemoryDuplexInjectedPoolCannotBypassConnectionOwner(t *testing.T) {
	policy := duplexMemoryTestPolicy()
	dialer := &duplexConstructionDialer{limit: policy.Duplex.ReadLimit, supported: true}
	p := duplexConstructionPool(t, 1, dialer)
	policy.Duplex = DuplexMemoryPolicy{}
	r, err := Build(Inputs{Pool: p, CallMemory: &policy})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if call, _, err := r.BeginCall(t.Context(), CallEntryNativeRead, methods.MethodChainID); call != nil || !errors.Is(err, transport.ErrBoundedReadUnsupported) || dialer.dials.Load() != 0 {
		t.Fatalf("injected bounded declaration bypassed fixed owner: %v / %v", call, err)
	}
}
