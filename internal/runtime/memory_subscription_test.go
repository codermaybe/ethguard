package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/codermaybe/ethguard/internal/rpccall/methods"
	"github.com/codermaybe/ethguard/internal/rpccall/read"
	"github.com/codermaybe/ethguard/internal/sources/pool"
	"github.com/codermaybe/ethguard/internal/sources/transport"
	"github.com/codermaybe/ethguard/internal/sources/transport/jsonrpc/rpcwire"
	sub "github.com/codermaybe/ethguard/internal/subscription"
	"github.com/codermaybe/ethguard/rpc"
)

type subscriptionConstructionDialer struct{ duplexConstructionDialer }

func (*subscriptionConstructionDialer) SupportsBoundedSubscriptions() bool { return true }

func subscriptionMemoryRuntime(t *testing.T, change func(*CallMemoryPolicy)) (*Runtime, *subscriptionConstructionDialer) {
	t.Helper()
	policy := duplexMemoryTestPolicy()
	policy.CapacityBytes = policy.BaselineBytes + policy.Duplex.ResidentBytes + 4*completeMemoryAmount(t, policy.Heavy, 1) + 8<<20
	policy.Small.Limits.ResponseLimit = 512
	policy.MaxCalls, policy.MaxWaiters, policy.WaitTimeout = 4, 2, time.Second
	if change != nil {
		change(&policy)
	}
	dialer := &subscriptionConstructionDialer{duplexConstructionDialer: duplexConstructionDialer{limit: policy.Duplex.ReadLimit, supported: true}}
	p, err := pool.NewWithMembers(0, []pool.Member{{Name: "stream", URL: "ws://stream.invalid", Dialer: dialer}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Close)
	r, err := Build(Inputs{Pool: p, CallMemory: &policy})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(r.Close)
	return r, dialer
}

func TestMemorySubscriptionPreparedAmountsOwnDataAndControl(t *testing.T) {
	r, dialer := subscriptionMemoryRuntime(t, nil)
	resources := r.SubscriptionResources()
	data, err := resources.Prepare(sub.RoundSpec{Kind: sub.RoundHead, WorkingBytes: 12*1024 + 16384, ResponseLimit: 1024})
	if err != nil {
		t.Fatal(err)
	}
	control, err := resources.Prepare(sub.RoundSpec{Kind: sub.RoundControl})
	if err != nil {
		t.Fatal(err)
	}
	// The explicit fixture's affine Small cost declares a business read, not
	// bounded setup/cleanup. Control instead owns the complete one-source native
	// workset under those same request/receive limits, even when it costs more.
	native, err := read.NativeWorksetBytes(r.callPolicy.Small.Limits, 1, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	heavy := r.callPolicy.Heavy.Limits
	recovery, err := subscriptionRecoveryBytes(uint64(heavy.Request.MaxBytes), heavy.Request.MaxItems, uint64(max(int64(1024), heavy.IdentityResponseLimit, heavy.ReferenceResponseLimit)))
	if err != nil {
		t.Fatal(err)
	}
	if data.Bytes() != 12*1024+16384+recovery || data.ControlBytes() != 0 || control.Bytes() != 12*512+16384+native.TotalBytes || control.ControlBytes() != control.Bytes()+512 {
		t.Fatalf("prepared amounts data=%d control=%d/%d", data.Bytes(), control.Bytes(), control.ControlBytes())
	}
	before := r.CallMemoryUsage()
	resident, err := resources.AcquireResident(t.Context(), 1<<20, max(data.Bytes(), control.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	defer resident()
	round, err := data.BeginEntry(t.Context(), t.Context(), t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer round.Release()
	if usage := r.CallMemoryUsage(); usage.Entries != 1 || usage.ReservedBytes != 0 || usage.ResidentReservedBytes != before.ResidentReservedBytes+1<<20 {
		t.Fatalf("entry or resident charged the wrong partition: %+v", usage)
	}
	if _, err := round.AcquireProcessing(t.Context()); !errors.Is(err, rpc.ErrInvalidRequest) {
		t.Fatalf("entry-only scope processed before whole admission: %v", err)
	}
	if err := round.AwaitAdmission(); err != nil {
		t.Fatal(err)
	}
	if usage := r.CallMemoryUsage(); usage.ReservedBytes != data.Bytes() || usage.Entries != 1 || dialer.dials.Load() != 0 {
		t.Fatalf("registered maxRound differs from admitted work or dialed: %+v", usage)
	}
	process, err := round.AcquireProcessing(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	process()
	round.Release()
	resident()
	if usage := r.CallMemoryUsage(); usage.ReservedBytes != 0 || usage.Entries != 0 || usage.ResidentReservedBytes != before.ResidentReservedBytes {
		t.Fatalf("round/resident cleanup changed fixed connection ownership: %+v", usage)
	}
}

func TestMemorySubscriptionControlScopeIndependentOfPoolTopology(t *testing.T) {
	var singleBytes, singleControlBytes uint64
	for _, topology := range []MemoryTopology{
		{Members: 1, DuplexMembers: 1},
		{Members: 5, DuplexMembers: 5},
		{Members: 8, DuplexMembers: 5, HTTPMembers: 3},
	} {
		t.Run(fmt.Sprintf("ws%d_http%d", topology.DuplexMembers, topology.HTTPMembers), func(t *testing.T) {
			plan, err := DefaultMemoryPlan(topology)
			if err != nil {
				t.Fatal(err)
			}
			// Leave capacity for full Heavy data and the stream's resident budget;
			// the plan's construction minimum only promises Small-call progress.
			policy := plan.Policy
			policy.CapacityBytes = 1 << 40
			dialer := &subscriptionConstructionDialer{duplexConstructionDialer: duplexConstructionDialer{limit: policy.Duplex.ReadLimit, supported: true}}
			httpDialer := &duplexConstructionDialer{supported: true}
			members := make([]pool.Member, topology.Members)
			for i := range members {
				members[i] = pool.Member{Name: fmt.Sprintf("source%d", i), URL: fmt.Sprintf("ws://source%d.invalid", i), Dialer: dialer}
				if i >= topology.DuplexMembers {
					members[i].URL = fmt.Sprintf("http://source%d.invalid", i)
					members[i].Dialer = httpDialer
				}
			}
			p, err := pool.NewWithMembers(0, members)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(p.Close)
			r, err := Build(Inputs{Pool: p, CallMemory: &policy})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(r.Close)
			head := sub.DefaultHeadSubscriptionPolicy()
			resources, finish, err := r.BeginSubscriptionSetup(t.Context(), head)
			if err != nil {
				t.Fatal(err)
			}
			defer finish()
			control, err := resources.Prepare(sub.RoundSpec{Kind: sub.RoundControl})
			if err != nil {
				t.Fatal(err)
			}
			data, err := resources.Prepare(sub.RoundSpec{Kind: sub.RoundHead, WorkingBytes: head.MaxMessageBytes*12 + 16384, ResponseLimit: int64(head.MaxMessageBytes)})
			if err != nil {
				t.Fatal(err)
			}
			if topology.Members == 1 {
				singleBytes, singleControlBytes = control.Bytes(), control.ControlBytes()
				if singleBytes != completeMemoryAmount(t, policy.Small, 1)+12*uint64(policy.Small.Limits.ResponseLimit)+16384 {
					t.Fatal("default one-WS control declaration changed")
				}
			}
			if control.Bytes() != singleBytes || control.ControlBytes() != singleControlBytes {
				t.Fatalf("unrelated members changed one-source control: A=%d R=%d, single=%d/%d", control.Bytes(), control.ControlBytes(), singleBytes, singleControlBytes)
			}
			if fleet := uint64(topology.DuplexMembers) * control.ControlBytes(); fleet > head.MemoryBytes {
				t.Fatalf("default Head cannot retain setup/cleanup for its WS fleet: %d > %d", fleet, head.MemoryBytes)
			}
			heavy := policy.Heavy.Limits
			recovery, err := subscriptionRecoveryBytes(uint64(heavy.Request.MaxBytes), heavy.Request.MaxItems,
				max(head.MaxMessageBytes, uint64(heavy.IdentityResponseLimit), uint64(heavy.ReferenceResponseLimit)))
			if err != nil {
				t.Fatal(err)
			}
			if want := recovery + head.MaxMessageBytes*12 + 16384; data.Bytes() != want {
				t.Fatalf("data round differs from one-source recovery and processing: got=%d want=%d", data.Bytes(), want)
			}
			release, err := resources.AcquireResident(t.Context(), head.MemoryBytes, max(data.Bytes(), control.Bytes()))
			if err != nil {
				t.Fatal(err)
			}
			defer release()
			round, err := control.BeginEntry(t.Context(), t.Context(), t.Context())
			if err != nil {
				t.Fatal(err)
			}
			defer round.Release()
			if err := round.AwaitAdmission(); err != nil {
				t.Fatal(err)
			}
			if usage := r.CallMemoryUsage(); usage.ReservedBytes != singleBytes || usage.Entries != 1 || usage.ResidentReservedBytes != plan.ConnectionFleetBytes+head.MemoryBytes {
				t.Fatalf("control did not use the common whole-work ledger: %+v", usage)
			}
			source := p.Sources()[0]
			if got := round.Call(t.Context(), source, "eth_chainId"); !errors.Is(got.Err(), errCallMemoryUnsupported) {
				t.Fatalf("control gained business Call capability: %v", got.Err())
			}
			for _, kind := range []string{"logs", "newHeads"} {
				args := []any(nil)
				if kind == "newHeads" {
					args = []any{"unexpected"}
				}
				if stream, err := round.Subscribe(t.Context(), source, transport.NotificationPolicy{}, kind, args...); stream != nil || !errors.Is(err, errCallMemoryUnsupported) {
					t.Fatalf("control accepted unsupported subscription %s: %v", kind, err)
				}
			}
			// Concurrent source setups must retain ordinary entries even when
			// their single-source amount falls below Small's fast threshold.
			controls := []sub.Round{round}
			for i := 1; i < topology.DuplexMembers; i++ {
				next, err := control.BeginEntry(t.Context(), t.Context(), t.Context())
				if err != nil {
					t.Fatalf("source %d could not retain its control entry: %v", i, err)
				}
				defer next.Release()
				if err := next.AwaitAdmission(); err != nil {
					t.Fatal(err)
				}
				controls = append(controls, next)
			}
			if topology.DuplexMembers == 5 {
				if r.callMemory.fastEntries != 0 || r.callMemory.fastUsed != 0 {
					t.Fatal("control consumed Small's reserved fast class")
				}
				for len(controls) < policy.MaxCalls-policy.FastEntries-1 {
					next, err := control.BeginEntry(t.Context(), t.Context(), t.Context())
					if err != nil {
						t.Fatal(err)
					}
					defer next.Release()
					if err := next.AwaitAdmission(); err != nil {
						t.Fatal(err)
					}
					controls = append(controls, next)
				}
				lastOrdinary, err := control.BeginEntry(t.Context(), t.Context(), t.Context())
				if err != nil {
					t.Fatal(err)
				}
				defer lastOrdinary.Release()
				if extra, err := control.BeginEntry(t.Context(), t.Context(), t.Context()); extra != nil || !errors.Is(err, rpc.ErrMemoryBudget) {
					t.Fatalf("control bypassed ordinary entry bound: %v", err)
				}
				lastOrdinary.Release()
				var smallEntries []*CallReservation
				for range policy.FastEntries {
					entry, _, err := r.BeginCallEntry(t.Context(), CallEntryNativeRead, methods.MethodChainID)
					if err != nil {
						t.Fatalf("control stole a reserved Small entry: %v", err)
					}
					defer entry.Release()
					if _, err := entry.AwaitAdmission(t.Context()); err != nil {
						t.Fatal(err)
					}
					smallEntries = append(smallEntries, entry)
				}
				if extra, _, err := r.BeginCallEntry(t.Context(), CallEntryNativeRead, methods.MethodChainID); extra != nil || !errors.Is(err, rpc.ErrMemoryBudget) {
					t.Fatalf("Small bypassed its reserved entry bound: %v", err)
				}
				for _, entry := range smallEntries {
					entry.Release()
				}
			}
			for _, held := range controls {
				held.Release()
			}
			if usage := r.CallMemoryUsage(); usage.Entries != 0 || usage.ReservedBytes != 0 || r.callMemory.fastEntries != 0 || r.callMemory.fastUsed != 0 {
				t.Fatalf("control class release changed fast or byte accounting: %+v", usage)
			}
			if dialer.dials.Load() != 0 || httpDialer.dials.Load() != 0 {
				t.Fatal("unsupported control capability dialed")
			}
		})
	}
}

func TestMemorySubscriptionControlRejectsUnboundedNativeDeclarationBeforeDial(t *testing.T) {
	for name, change := range map[string]func(*CallMemoryPolicy){
		"missing cleanup item":        func(p *CallMemoryPolicy) { p.Small.Limits.Request.MaxItems = 0 },
		"request arithmetic overflow": func(p *CallMemoryPolicy) { p.Small.Limits.Request.MaxItems = math.MaxUint64 },
	} {
		t.Run(name, func(t *testing.T) {
			r, dialer := subscriptionMemoryRuntime(t, change)
			if prepared, err := r.SubscriptionResources().Prepare(sub.RoundSpec{Kind: sub.RoundControl}); prepared != nil || !errors.Is(err, rpc.ErrInvalidRequest) {
				t.Fatalf("unbounded control declaration accepted: %v", err)
			}
			if usage := r.CallMemoryUsage(); usage.Entries != 0 || usage.ReservedBytes != 0 || dialer.dials.Load() != 0 {
				t.Fatalf("invalid control performed work: %+v", usage)
			}
		})
	}
}

func TestMemorySubscriptionSetupEntryTransfersBeforeSingleEntryProducer(t *testing.T) {
	r, dialer := subscriptionMemoryRuntime(t, func(p *CallMemoryPolicy) {
		p.MaxCalls, p.MaxWaiters, p.WaitTimeout = 1, 0, 0
	})
	policy := sub.HeadSubscriptionPolicy{MemoryBytes: 1 << 20, MaxMessageBytes: 1024}
	resources, finish, err := r.BeginSubscriptionSetup(t.Context(), policy)
	if err != nil {
		t.Fatal(err)
	}
	defer finish()
	if usage := r.CallMemoryUsage(); usage.Entries != 1 || usage.ReservedBytes != 0 {
		t.Fatalf("setup was not entry-only: %+v", usage)
	}
	if _, _, err := r.BeginSubscriptionSetup(t.Context(), policy); !errors.Is(err, rpc.ErrMemoryBudget) {
		t.Fatalf("second setup bypassed finite entry: %v", err)
	}
	prepared, err := resources.Prepare(sub.RoundSpec{Kind: sub.RoundHead, WorkingBytes: 12*1024 + 16384, ResponseLimit: 1024})
	if err != nil {
		t.Fatal(err)
	}
	release, err := resources.AcquireResident(t.Context(), policy.MemoryBytes, prepared.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	before := r.CallMemoryUsage()
	if before.Entries != 0 || before.Residents != 2 || dialer.dials.Load() != 0 {
		t.Fatalf("entry did not hand off before producer: %+v", before)
	}
	finish()
	if r.CallMemoryUsage() != before {
		t.Fatal("setup finalizer refunded the live stream resident")
	}
	if _, err := resources.AcquireResident(t.Context(), policy.MemoryBytes, prepared.Bytes()); !errors.Is(err, rpc.ErrInvalidRequest) {
		t.Fatalf("setup resource wrapper was reused across streams: %v", err)
	}
	round, err := prepared.BeginEntry(t.Context(), t.Context(), t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer round.Release()
	if err := round.AwaitAdmission(); err != nil {
		t.Fatalf("MaxCalls=1 producer rejected itself: %v", err)
	}
}

func TestMemorySubscriptionFailedResidentKeepsSetupEntryUntilCleanup(t *testing.T) {
	r, _ := subscriptionMemoryRuntime(t, nil)
	resources, finish, err := r.BeginSubscriptionSetup(t.Context(), sub.HeadSubscriptionPolicy{MaxMessageBytes: 1024})
	if err != nil {
		t.Fatal(err)
	}
	defer finish()
	before := r.CallMemoryUsage()
	if _, err := resources.AcquireResident(t.Context(), math.MaxUint64, 1); !errors.Is(err, rpc.ErrMemoryBudget) {
		t.Fatalf("impossible resident accepted: %v", err)
	}
	if r.CallMemoryUsage() != before {
		t.Fatal("failed resident modified its setup owner or ledger")
	}
	finish()
	if usage := r.CallMemoryUsage(); usage.Entries != 0 || usage.ReservedBytes != 0 || usage.Residents != 1 {
		t.Fatalf("failed setup did not release only its own entry: %+v", usage)
	}
}

func TestMemorySubscriptionPreparedRejectsInvalidShapesBeforeDial(t *testing.T) {
	r, dialer := subscriptionMemoryRuntime(t, nil)
	for _, spec := range []sub.RoundSpec{
		{Kind: sub.RoundHead, WorkingBytes: 1024, ResponseLimit: 1024},
		{Kind: sub.RoundHead, WorkingBytes: math.MaxUint64, ResponseLimit: 1024},
		{Kind: sub.RoundHead, WorkingBytes: 12*4097 + 16384, ResponseLimit: 4097},
		{Kind: sub.RoundControl, ResponseLimit: 1},
		{Kind: sub.RoundKind(100), WorkingBytes: 12*1024 + 16384, ResponseLimit: 1024},
	} {
		if plan, err := r.SubscriptionResources().Prepare(spec); plan != nil || !errors.Is(err, rpc.ErrInvalidRequest) {
			t.Fatalf("invalid round accepted: %+v / %v", spec, err)
		}
	}
	if dialer.dials.Load() != 0 || r.CallMemoryUsage().Entries != 0 {
		t.Fatal("preflight failure dialed or allocated an entry")
	}
	for _, limit := range []int64{6*512 + 83, 6*512 + 84} {
		t.Run(strings.ReplaceAll(time.Duration(limit).String(), ".", "_"), func(t *testing.T) {
			r, dialer := subscriptionMemoryRuntime(t, func(p *CallMemoryPolicy) { p.Small.Limits.Request.MaxBytes = limit })
			plan, err := r.SubscriptionResources().Prepare(sub.RoundSpec{Kind: sub.RoundControl})
			if limit == 6*512+83 {
				if plan != nil || !errors.Is(err, rpc.ErrInvalidRequest) {
					t.Fatalf("insufficient cleanup request ceiling accepted: %v", err)
				}
			} else if err != nil || plan == nil {
				t.Fatalf("exact cleanup request ceiling rejected: %v", err)
			}
			if dialer.dials.Load() != 0 {
				t.Fatal("control preflight dialed")
			}
		})
	}
}

func TestMemorySubscriptionCleanupRequestEnvelopeBound(t *testing.T) {
	for _, id := range []json.RawMessage{json.RawMessage("1"), json.RawMessage("9"), json.RawMessage("10"), json.RawMessage("9999999999999999999"), json.RawMessage("18446744073709551615")} {
		for _, value := range []string{"", "plain", strings.Repeat("<", 512), strings.Repeat("\x00", 512), strings.Repeat("\u2028", 170), string([]byte{0xff, 0xfe})} {
			body, err := rpcwire.EncodeRequest(id, "eth_unsubscribe", []any{value})
			if err != nil {
				t.Fatal(err)
			}
			bound := 6*len(value) + 84
			if len(body) > bound {
				t.Fatalf("request ID=%s encoded=%d exceeds %d", id, len(body), bound)
			}
			if string(id) == "18446744073709551615" && (value == "" || value == strings.Repeat("<", 512)) && len(body) != bound {
				t.Fatalf("max-ID worst escaping did not exercise exact boundary: got=%d want=%d", len(body), bound)
			}
		}
	}
}

func assertSubscriptionAdmission(t *testing.T, err error, reason sub.AdmissionReason, cause error) {
	t.Helper()
	var failure *sub.AdmissionFailure
	if !errors.As(err, &failure) || failure.Reason != reason || !errors.Is(err, cause) {
		t.Fatalf("admission reason=%v cause=%v, got=%v", reason, cause, err)
	}
}

func TestMemorySubscriptionQueueCauseCannotBeRewrittenByLaterTimeout(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		limits := memoryTestLimits()
		limits.callWaitTimeout = 49 * time.Millisecond
		budget := memoryTestBudget(t, limits)
		held := memoryTestCall(t, budget, 4)
		defer held.Release()
		request, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
		defer cancel()
		scopes := subscriptionAdmission{life: t.Context(), parent: t.Context(), request: request}
		lease, err := budget.acquireEntry(request, 4, budget.isFast(4), &scopes)
		if err != nil {
			t.Fatal(err)
		}
		defer lease.Release()
		result := make(chan error, 1)
		go func() { result <- lease.awaitAdmission(request, &scopes) }()
		synctest.Wait()
		time.Sleep(49 * time.Millisecond)
		synctest.Wait()
		committed := <-result
		assertSubscriptionAdmission(t, committed, sub.AdmissionResource, rpc.ErrMemoryBudget)
		if budget.snapshot().waiters != 0 {
			t.Fatal("committed resource cause remained queued")
		}
		time.Sleep(time.Millisecond)
		synctest.Wait()
		if !errors.Is(request.Err(), context.DeadlineExceeded) {
			t.Fatal("the later request deadline did not expire")
		}
		assertSubscriptionAdmission(t, committed, sub.AdmissionResource, rpc.ErrMemoryBudget)
	})
}

func TestMemorySubscriptionRequestTimeoutLeavesParentAvailableForRetry(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		limits := memoryTestLimits()
		limits.callWaitTimeout = 500 * time.Millisecond
		budget := memoryTestBudget(t, limits)
		held := memoryTestCall(t, budget, 4)
		defer held.Release()
		parent, cancelParent := context.WithCancel(t.Context())
		defer cancelParent()
		request, cancel := context.WithTimeout(parent, 50*time.Millisecond)
		defer cancel()
		scopes := subscriptionAdmission{life: t.Context(), parent: parent, request: request}
		lease, err := budget.acquireEntry(request, 4, budget.isFast(4), &scopes)
		if err != nil {
			t.Fatal(err)
		}
		defer lease.Release()
		result := make(chan error, 1)
		go func() { result <- lease.awaitAdmission(request, &scopes) }()
		synctest.Wait()
		time.Sleep(50 * time.Millisecond)
		synctest.Wait()
		assertSubscriptionAdmission(t, <-result, sub.AdmissionRequest, context.DeadlineExceeded)
		lease.Release()
		if parent.Err() != nil || budget.snapshot().waiters != 0 {
			t.Fatal("single request timeout canceled recovery or stayed queued")
		}
		time.Sleep(10 * time.Millisecond)
		held.Release()
		next, cancelNext := context.WithTimeout(parent, 50*time.Millisecond)
		defer cancelNext()
		scopes.request = next
		retry, err := budget.acquireEntry(next, 4, budget.isFast(4), &scopes)
		if err != nil {
			t.Fatal(err)
		}
		defer retry.Release()
		if err := retry.awaitAdmission(next, &scopes); err != nil {
			t.Fatalf("capacity returned at 60ms but original recovery could not retry: %v", err)
		}
		retry.Release()
		memoryAssertIdle(t, budget)
	})
}

func TestMemorySubscriptionAdmissionWakesForEachScopeAndCommitsPriority(t *testing.T) {
	for _, test := range []struct {
		name         string
		life, parent bool
		request      bool
		want         sub.AdmissionReason
	}{
		{"life independently", true, false, false, sub.AdmissionLifecycle},
		{"parent independently", false, true, false, sub.AdmissionParent},
		{"request", false, false, true, sub.AdmissionRequest},
		{"parent before request", false, true, true, sub.AdmissionParent},
		{"life before all", true, true, true, sub.AdmissionLifecycle},
	} {
		t.Run(test.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				budget := memoryTestBudget(t, memoryTestLimits())
				held := memoryTestCall(t, budget, 4)
				defer held.Release()
				life, stopLife := context.WithCancel(t.Context())
				parent, stopParent := context.WithCancel(t.Context())
				request, stopRequest := context.WithCancel(t.Context())
				defer stopLife()
				defer stopParent()
				defer stopRequest()
				scopes := subscriptionAdmission{life, parent, request}
				lease, err := budget.acquireEntry(request, 4, budget.isFast(4), &scopes)
				if err != nil {
					t.Fatal(err)
				}
				defer lease.Release()
				result := make(chan error, 1)
				go func() { result <- lease.awaitAdmission(request, &scopes) }()
				synctest.Wait()
				budget.mu.Lock()
				if test.life {
					stopLife()
				}
				if test.parent {
					stopParent()
				}
				if test.request {
					stopRequest()
				}
				budget.mu.Unlock()
				synctest.Wait()
				assertSubscriptionAdmission(t, <-result, test.want, context.Canceled)
				if budget.snapshot().waiters != 0 {
					t.Fatal("canceled scope remained queued")
				}
			})
		})
	}
}

func TestMemorySubscriptionControlQueueCancellationPreservesFastReservations(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r, dialer := subscriptionMemoryRuntime(t, func(p *CallMemoryPolicy) {
			p.CapacityBytes = 1 << 40
			p.FastMaxBytes, p.FastBytes = 1<<30, 1<<30
			p.FastEntries, p.FastWaiters = 2, 1
			p.MaxCalls, p.MaxWaiters = 8, 4
		})
		prepared, err := r.SubscriptionResources().Prepare(sub.RoundSpec{Kind: sub.RoundControl})
		if err != nil {
			t.Fatal(err)
		}
		if prepared.Bytes() > r.callPolicy.FastMaxBytes {
			t.Fatal("fixture must distinguish forced ordinary from amount-based fast admission")
		}
		budget := r.callMemory
		blocker := memoryTestCall(t, budget, r.CallMemoryUsage().CallCapacityBytes-r.callPolicy.FastBytes)
		defer blocker.Release()
		request, cancel := context.WithCancel(t.Context())
		defer cancel()
		round, err := prepared.BeginEntry(t.Context(), t.Context(), request)
		if err != nil {
			t.Fatal(err)
		}
		defer round.Release()
		result := make(chan error, 1)
		go func() { result <- round.AwaitAdmission() }()
		synctest.Wait()
		if usage := r.CallMemoryUsage(); usage.Waiters != 1 || usage.Entries != 2 || usage.ReservedBytes != blocker.bytes || budget.waiters.Len() != 1 || budget.fastQueue.Len() != 0 || budget.fastEntries != 0 {
			t.Fatalf("control used the wrong queue or admitted against fast capacity: %+v", usage)
		}
		small, _, err := r.BeginCallEntry(t.Context(), CallEntryNativeRead, methods.MethodChainID)
		if err != nil {
			t.Fatal(err)
		}
		defer small.Release()
		if _, err := small.AwaitAdmission(t.Context()); err != nil {
			t.Fatalf("ordinary control waiter blocked reserved Small progress: %v", err)
		}
		smallBytes := small.lease.bytes
		cancel()
		synctest.Wait()
		assertSubscriptionAdmission(t, <-result, sub.AdmissionRequest, context.Canceled)
		if usage := r.CallMemoryUsage(); usage.Entries != 3 || usage.Waiters != 0 || usage.ReservedBytes != blocker.bytes+smallBytes || budget.fastEntries != 1 || budget.fastUsed != smallBytes {
			t.Fatalf("cancellation refunded a live owner or changed fast accounting: %+v", usage)
		}
		round.Release()
		if usage := r.CallMemoryUsage(); usage.Entries != 2 || budget.fastEntries != 1 || budget.fastUsed != smallBytes {
			t.Fatalf("ordinary entry cleanup refunded a fast entry: %+v", usage)
		}
		retry, err := prepared.BeginEntry(t.Context(), t.Context(), t.Context())
		if err != nil {
			t.Fatal(err)
		}
		defer retry.Release()
		blocker.Release()
		if err := retry.AwaitAdmission(); err != nil {
			t.Fatalf("returned ordinary capacity could not admit control: %v", err)
		}
		if usage := r.CallMemoryUsage(); usage.ReservedBytes != prepared.Bytes()+smallBytes || budget.fastUsed != smallBytes {
			t.Fatalf("admitted control charged or borrowed the wrong class: %+v", usage)
		}
		retry.Release()
		small.Release()
		if usage := r.CallMemoryUsage(); usage.ReservedBytes != 0 || usage.Entries != 0 || usage.Waiters != 0 || budget.fastEntries != 0 || budget.fastUsed != 0 || dialer.dials.Load() != 0 {
			t.Fatalf("control cancellation/retry leaked accounting or dialed: %+v", usage)
		}
	})
}

func TestSubscriptionRecoveryBytesLinearAndOverflowBoundary(t *testing.T) {
	base, err := subscriptionRecoveryBytes(0, 0, 0)
	if err != nil || base < 64<<10 {
		t.Fatalf("recovery fixed ownership: %d %v", base, err)
	}
	amount, err := subscriptionRecoveryBytes(256, 4, 32<<20)
	if err != nil || amount-base != 6*256+64*4+32<<20 {
		t.Fatalf("recovery counted reader/decode residency twice: %d %v", amount, err)
	}
	maximum := uint64(math.MaxUint64) - base
	if amount, err := subscriptionRecoveryBytes(0, 0, maximum); err != nil || amount != math.MaxUint64 {
		t.Fatalf("exact recovery capacity: %d %v", amount, err)
	}
	for _, input := range [][3]uint64{{0, 0, maximum + 1}, {math.MaxUint64, 0, 0}, {0, math.MaxUint64, 0}} {
		if _, err := subscriptionRecoveryBytes(input[0], input[1], input[2]); !errors.Is(err, rpc.ErrInvalidRequest) {
			t.Fatalf("recovery overflow accepted: %v %v", input, err)
		}
	}
}
