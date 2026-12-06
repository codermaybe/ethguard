package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/codermaybe/ethguard/internal/sources/pool"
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
	data, err := resources.Prepare(sub.RoundSpec{Kind: sub.RoundHead, WorkingBytes: 256*1024 + 16384, ResponseLimit: 1024})
	if err != nil {
		t.Fatal(err)
	}
	control, err := resources.Prepare(sub.RoundSpec{Kind: sub.RoundControl})
	if err != nil {
		t.Fatal(err)
	}
	if data.Bytes() != 256*1024+16384+completeMemoryAmount(t, r.callPolicy.Heavy, 1) || data.ControlBytes() != 0 || control.Bytes() != 256*512+16384+completeMemoryAmount(t, r.callPolicy.Small, 1) || control.ControlBytes() != control.Bytes()+512 {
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
	prepared, err := resources.Prepare(sub.RoundSpec{Kind: sub.RoundHead, WorkingBytes: 256*1024 + 16384, ResponseLimit: 1024})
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
		{Kind: sub.RoundHead, WorkingBytes: 256*4097 + 16384, ResponseLimit: 4097},
		{Kind: sub.RoundControl, ResponseLimit: 1},
		{Kind: sub.RoundKind(100), WorkingBytes: 256*1024 + 16384, ResponseLimit: 1024},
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
		lease, err := budget.acquireEntry(request, 4, &scopes)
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
		lease, err := budget.acquireEntry(request, 4, &scopes)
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
		retry, err := budget.acquireEntry(next, 4, &scopes)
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
				lease, err := budget.acquireEntry(request, 4, &scopes)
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
