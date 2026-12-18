package read

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"math/big"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/internal/rpccall/methods"
	"github.com/codermaybe/ethguard/internal/sources/pool"
	"github.com/codermaybe/ethguard/internal/sources/transport"
	"github.com/codermaybe/ethguard/rpc"
)

type receiveLimitsPeer struct {
	mu           sync.Mutex
	businessCaps []int64
	identityCaps []int64
	legacyCalls  atomic.Int32
	legacyProbes atomic.Int32
}

func receiveLimitsForTests() ReceiveLimits {
	return ReceiveLimits{
		Request: adjudication.RequestLimits{
			MaxBytes:        1 << 20,
			MaxItems:        16384,
			MaxDepth:        32,
			MaxDependencies: 1024,
		},
		ResponseLimit:            8 << 20,
		IdentityResponseLimit:    4 << 10,
		ReferenceResponseLimit:   1 << 20,
		DependencyResponseLimit:  8 << 20,
		MaxRetainedResponseBytes: 32 << 20,
	}
}

func quantityResponse() rpc.Response {
	return rpc.Response{Exchange: rpc.Exchange{Progress: rpc.ExchangeCompleted}, Answer: rpc.Answer{Kind: rpc.AnswerResult, Result: json.RawMessage(`"0x1"`)}}
}

func (p *receiveLimitsPeer) Call(context.Context, string, ...any) rpc.Response {
	p.legacyCalls.Add(1)
	return quantityResponse()
}
func (p *receiveLimitsPeer) ChainID(context.Context) (*big.Int, error) {
	p.legacyProbes.Add(1)
	return big.NewInt(1), nil
}
func (p *receiveLimitsPeer) Close() {}
func (p *receiveLimitsPeer) CallBounded(_ context.Context, cap int64, _ string, _ ...any) rpc.Response {
	p.mu.Lock()
	p.businessCaps = append(p.businessCaps, cap)
	p.mu.Unlock()
	return quantityResponse()
}
func (p *receiveLimitsPeer) ChainIDBounded(_ context.Context, cap int64) (*big.Int, error) {
	p.mu.Lock()
	p.identityCaps = append(p.identityCaps, cap)
	p.mu.Unlock()
	return big.NewInt(1), nil
}

type receiveLimitsDialer struct {
	peer      *receiveLimitsPeer
	supported bool
	dials     atomic.Int32
}

func (d *receiveLimitsDialer) SupportsBoundedReads() bool { return d.supported }
func (d *receiveLimitsDialer) DialContext(context.Context, string) (transport.Transport, error) {
	d.dials.Add(1)
	return d.peer, nil
}

func receiveLimitsPool(t *testing.T, n int) (*pool.Pool, *receiveLimitsPeer, *receiveLimitsDialer) {
	t.Helper()
	peer := &receiveLimitsPeer{}
	dialer := &receiveLimitsDialer{peer: peer, supported: true}
	members := make([]pool.Member, n)
	for i := range members {
		members[i] = pool.Member{Name: string(rune('a' + i)), URL: "http://quantity.test/" + string(rune('a'+i))}
	}
	return fixedPoolWith(t, 1, []pool.PoolOption{pool.WithDialer(dialer)}, members...), peer, dialer
}

func receiveQuantityPlan(t *testing.T) adjudication.ReadPlan {
	t.Helper()
	plan, err := methods.PlanFor(methods.MethodChainID)
	if err != nil {
		t.Fatal(err)
	}
	return plan
}

func TestReceiveLimitsReachCanonicalAndForwardedRoutes(t *testing.T) {
	for _, tc := range []struct {
		name string
		mode rpc.CorroborationMode
		n    int
		want rpc.Status
	}{
		{"canonical", rpc.CorroborationMajority, 2, rpc.Corroborated},
		{"forwarded", rpc.CorroborationForwarded, 1, rpc.Forwarded},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p, peer, _ := receiveLimitsPool(t, tc.n)
			plan := receiveQuantityPlan(t)
			// The same shape remains supported under a different method spelling.
			plan.Method = "quantity_fixture"
			a := New(p, adjudication.Corroboration{Mode: tc.mode, Floor: tc.n})
			for _, cap := range []int64{1024, 2048} {
				limits := declaredReadLimits()
				limits.ResponseLimit = cap
				d, err := a.ExecutePlan(t.Context(), rpc.Request{Method: plan.Method}, plan, true, limits)
				if err != nil || d.Status != tc.want || string(d.Value) != `"0x1"` || d.Adjudication.Basis != tc.n || len(d.Support) != tc.n {
					t.Fatalf("decision=%+v error=%v", d, err)
				}
				if d.Prepared == nil || d.Prepared.Method != plan.Method || d.Prepared.Params != nil {
					t.Fatalf("prepared no-params fact lost: %+v", d.Prepared)
				}
			}
			peer.mu.Lock()
			defer peer.mu.Unlock()
			if peer.legacyCalls.Load() != 0 || peer.legacyProbes.Load() != 0 || len(peer.businessCaps) != 2*tc.n || len(peer.identityCaps) != tc.n {
				t.Fatalf("legacy calls/probes=%d/%d business=%v identity=%v", peer.legacyCalls.Load(), peer.legacyProbes.Load(), peer.businessCaps, peer.identityCaps)
			}
			for i, cap := range peer.businessCaps {
				want := int64(1024)
				if i >= tc.n {
					want = 2048
				}
				if cap != want {
					t.Fatalf("business cap[%d]=%d want=%d", i, cap, want)
				}
			}
			for _, cap := range peer.identityCaps {
				if cap != 256 {
					t.Fatalf("identity cap=%d", cap)
				}
			}
		})
	}
}

type receiveLimitsMarshaler struct{ calls *int }

func (m receiveLimitsMarshaler) MarshalJSON() ([]byte, error) {
	(*m.calls)++
	return []byte(`"parameter"`), nil
}

func TestReceiveLimitsRejectBeforePreparationAndNetwork(t *testing.T) {
	for _, name := range []string{
		"undeclared", "params", "processor", "reference", "eip1898", "pending", "preparation",
		"business only", "identity only", "missing request", "missing retained", "negative", "overflow", "canceled",
	} {
		t.Run(name, func(t *testing.T) {
			p, peer, dialer := receiveLimitsPool(t, 2)
			plan := receiveQuantityPlan(t)
			ctx := t.Context()
			calls := 0
			wantCalls := 0
			req := rpc.Request{Method: plan.Method}
			limits := declaredReadLimits()
			limits.ResponseLimit = 1024
			stage := &scriptedStage{}
			opts := []Option{WithReferenceStage(stage)}
			want := rpc.ErrInvalidReadPlan
			switch name {
			case "undeclared":
				plan.Workload, want = adjudication.WorkloadUnspecified, transport.ErrBoundedReadUnsupported
			case "params":
				req.Params, want = []any{receiveLimitsMarshaler{&calls}}, rpc.ErrInvalidRequest
				wantCalls = 1
			case "processor":
				plan.Engine = nil
			case "reference":
				plan.Reference = adjudication.ReferenceSpec{Kind: adjudication.ReferenceShapeHashAt}
			case "eip1898":
				plan.Reference = adjudication.ReferenceSpec{EIP1898: true}
			case "pending":
				plan.Pending = adjudication.PendingSpec{Mode: "invalid"}
			case "preparation":
				plan.PrepareParam = &adjudication.RequestParamPreparation{Position: 0}
			case "business only":
				limits.IdentityResponseLimit, want = 0, rpc.ErrInvalidRequest
			case "identity only":
				limits.ResponseLimit, want = 0, rpc.ErrInvalidRequest
			case "missing request":
				limits.Request, want = adjudication.RequestLimits{}, rpc.ErrInvalidRequest
			case "missing retained":
				limits.MaxRetainedResponseBytes, want = 0, rpc.ErrInvalidRequest
			case "negative":
				limits.ResponseLimit, want = -1, rpc.ErrInvalidRequest
			case "overflow":
				limits.ResponseLimit, want = math.MaxInt64, rpc.ErrInvalidRequest
			case "canceled":
				var cancel context.CancelFunc
				ctx, cancel = context.WithCancel(ctx)
				cancel()
				want = context.Canceled
			}
			d, err := New(p, adjudication.Corroboration{Floor: 2}, opts...).ExecutePlan(ctx, req, plan, true, limits)
			if !errors.Is(err, want) || errors.Is(err, rpc.ErrMemoryBudget) {
				t.Fatalf("error=%v want=%v", err, want)
			}
			if calls != wantCalls || len(stage.rounds) != 0 || dialer.dials.Load() != 0 || peer.legacyCalls.Load() != 0 || peer.legacyProbes.Load() != 0 {
				t.Fatalf("preflight executed work: hooks=%d refs=%v dials=%d", calls, stage.rounds, dialer.dials.Load())
			}
			if d.Status != rpc.Unknown || d.Value != nil || d.Prepared != nil || d.Reference != nil || len(d.Sources) != 0 || d.Adjudication.Basis != 2 || d.Adjudication.Required != 2 {
				t.Fatalf("preflight invented work or lost denominator: %+v", d)
			}
			for _, src := range p.VotingMembers() {
				if h := src.Health(); h.Successes != 0 || h.Failures != 0 {
					t.Fatalf("local rejection changed health: %+v", h)
				}
			}
		})
	}
}

func TestChainIDRejectsParametersAfterSnapshotBeforeNetwork(t *testing.T) {
	p, peer, dialer := receiveLimitsPool(t, 1)
	plan := receiveQuantityPlan(t)
	a := New(p, adjudication.Corroboration{Mode: rpc.CorroborationForwarded})
	limits := declaredReadLimits()
	limits.Request.MaxDependencies = 0
	calls := 0
	d, err := a.ExecutePlan(t.Context(), rpc.Request{Method: plan.Method, Params: []any{receiveLimitsMarshaler{&calls}}}, plan, true, limits)
	if !errors.Is(err, rpc.ErrInvalidRequest) || calls != 1 || dialer.dials.Load() != 0 || peer.legacyCalls.Load() != 0 || d.Prepared != nil {
		t.Fatalf("invalid chain identity request reached work: %+v / %v marshals=%d dials=%d", d, err, calls, dialer.dials.Load())
	}
}
