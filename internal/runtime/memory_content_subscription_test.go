package runtime

import (
	"context"
	"errors"
	"math"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/codermaybe/ethguard/ethapi"
	sub "github.com/codermaybe/ethguard/internal/subscription"
	"github.com/codermaybe/ethguard/rpc"
)

func TestMemoryContentSetupUsesSameEntryAndLargestDeclaredRound(t *testing.T) {
	r, dialer := subscriptionMemoryRuntime(t, func(p *CallMemoryPolicy) { p.MaxCalls, p.MaxWaiters, p.WaitTimeout = 1, 0, 0 })
	resources, finish, err := r.BeginContentSubscriptionSetup(t.Context(), sub.HeadSubscriptionPolicy{MaxMessageBytes: 1024}, 4096)
	if err != nil {
		t.Fatal(err)
	}
	defer finish()
	specs, err := sub.ContentResourceSpecs(1024, 4096, 1)
	if err != nil {
		t.Fatal(err)
	}
	var largest uint64
	for _, spec := range [...]sub.RoundSpec{specs.Head, specs.Fetch, specs.Header, specs.Resolve, {Kind: sub.RoundControl}} {
		round, err := resources.Prepare(spec)
		if err != nil {
			t.Fatal(err)
		}
		largest = max(largest, round.Bytes())
	}
	if usage := r.CallMemoryUsage(); usage.Entries != 1 || usage.ReservedBytes != 0 {
		t.Fatalf("setup allocated outside entry: %+v", usage)
	}
	if _, err := resources.AcquireResident(t.Context(), 1<<20, largest); !errors.Is(err, rpc.ErrInvalidRequest) {
		t.Fatalf("unprepared input transferred: %v", err)
	}
	processing, err := resources.PrepareInput(t.Context(), t.Context(), (*ethapi.TransactionReceiptsQuery)(nil))
	if err != nil {
		t.Fatal(err)
	}
	if usage := r.CallMemoryUsage(); usage.Entries != 1 || usage.ReservedBytes != largest || len(r.processing.(*processingGate).slots) != 1 {
		t.Fatalf("setup did not own whole maximum and D: %+v", usage)
	}
	if _, err := resources.AcquireResident(t.Context(), 1<<20, largest); !errors.Is(err, rpc.ErrInvalidRequest) {
		t.Fatalf("transferred while processing: %v", err)
	}
	processing()
	processing()
	if _, err := resources.PrepareInput(t.Context(), t.Context(), nil); !errors.Is(err, rpc.ErrInvalidRequest) {
		t.Fatalf("repeated input preparation: %v", err)
	}
	release, err := resources.AcquireResident(t.Context(), 1<<20, 1)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if usage := r.CallMemoryUsage(); usage.Entries != 0 || usage.ReservedBytes != 0 || usage.Residents != 2 || dialer.dials.Load() != 0 {
		t.Fatalf("combined resident did not replace setup: %+v", usage)
	}
	r.callMemory.mu.Lock()
	for _, state := range r.callMemory.residents {
		if state.bytes == 1<<20 && state.maxRound != largest {
			t.Errorf("maxRound=%d want %d", state.maxRound, largest)
		}
	}
	r.callMemory.mu.Unlock()
	finish()
	prepared, err := resources.Prepare(specs.Fetch)
	if err != nil {
		t.Fatal(err)
	}
	round, err := prepared.BeginEntry(t.Context(), t.Context(), t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer round.Release()
	if err := round.AwaitAdmission(); err != nil {
		t.Fatalf("MaxCalls=1 content rejected itself: %v", err)
	}
}

func TestMemoryContentSetupWaitsWithOnlyEntryAndObservesOwner(t *testing.T) {
	for _, tc := range []struct {
		name         string
		owner, setup bool
		want         sub.AdmissionReason
	}{
		{name: "owner", owner: true, want: sub.AdmissionLifecycle},
		{name: "setup", setup: true, want: sub.AdmissionRequest},
		{name: "both", owner: true, setup: true, want: sub.AdmissionLifecycle},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				r, dialer := subscriptionMemoryRuntime(t, nil)
				resources, finish, err := r.BeginContentSubscriptionSetup(t.Context(), sub.HeadSubscriptionPolicy{MaxMessageBytes: 1024}, 4096)
				if err != nil {
					t.Fatal(err)
				}
				defer finish()
				held, err := r.callMemory.AcquireCall(t.Context(), r.CallMemoryUsage().CallCapacityBytes)
				if err != nil {
					t.Fatal(err)
				}
				defer held.Release()
				life, cancelLife := context.WithCancel(t.Context())
				defer cancelLife()
				setup, cancelSetup := context.WithCancel(t.Context())
				defer cancelSetup()
				result := make(chan error, 1)
				go func() {
					release, err := resources.PrepareInput(life, setup, nil)
					if release != nil {
						release()
					}
					result <- err
				}()
				synctest.Wait()
				if usage := r.CallMemoryUsage(); usage.Waiters != 1 || usage.Entries != 2 || len(r.processing.(*processingGate).slots) != 0 || dialer.dials.Load() != 0 {
					t.Fatalf("waiting setup performed work: %+v", usage)
				}
				if tc.owner {
					cancelLife()
				}
				if tc.setup {
					cancelSetup()
				}
				synctest.Wait()
				assertSubscriptionAdmission(t, <-result, tc.want, context.Canceled)
				finish()
				if usage := r.CallMemoryUsage(); usage.Waiters != 0 || usage.Entries != 1 {
					t.Fatalf("canceled setup kept queue/entry: %+v", usage)
				}
			})
		})
	}
}

func TestMemoryContentSetupBoundsOriginalNativeInputsAndKeepsAOnFailedResident(t *testing.T) {
	for _, invalid := range []bool{false, true} {
		r, dialer := subscriptionMemoryRuntime(t, nil)
		resources, finish, err := r.BeginContentSubscriptionSetup(t.Context(), sub.HeadSubscriptionPolicy{MaxMessageBytes: 1024}, 4096)
		if err != nil {
			t.Fatal(err)
		}
		hashes := []ethapi.Hash{ethapi.Hash("0x" + strings.Repeat("a", 64))}
		if invalid {
			hashes[0] = ethapi.Hash(strings.Repeat("x", int(r.callPolicy.Heavy.Limits.Request.MaxBytes)+1))
		}
		processing, err := resources.PrepareInput(t.Context(), t.Context(), &ethapi.TransactionReceiptsQuery{TransactionHashes: &hashes})
		if invalid {
			if !errors.Is(err, rpc.ErrMemoryBudget) || processing != nil {
				t.Fatalf("oversized native hash passed: %v", err)
			}
		} else {
			if err != nil {
				t.Fatal(err)
			}
			processing()
			before := r.CallMemoryUsage()
			if _, err := resources.AcquireResident(t.Context(), math.MaxUint64, 1); !errors.Is(err, rpc.ErrMemoryBudget) {
				t.Fatalf("impossible combined R: %v", err)
			}
			if r.CallMemoryUsage() != before {
				t.Fatal("failed R refunded live setup A")
			}
		}
		if len(r.processing.(*processingGate).slots) != 0 || dialer.dials.Load() != 0 {
			t.Fatal("failed preparation leaked D or dialed")
		}
		finish()
		if usage := r.CallMemoryUsage(); usage.ReservedBytes != 0 || usage.Entries != 0 || usage.Residents != 1 {
			t.Fatalf("failed setup leaked: %+v", usage)
		}
	}
}

type contentCancelGate struct {
	*processingGate
	cancel context.CancelFunc
}

func (g contentCancelGate) AcquireScopes(ctx, life context.Context) (func(), error) {
	release, err := g.processingGate.AcquireScopes(ctx, life)
	g.cancel()
	return release, err
}

func TestMemoryContentSetupSharesProcessingAndCancelsBeforeAndAfterGrant(t *testing.T) {
	for _, after := range []bool{false, true} {
		t.Run(map[bool]string{false: "waiting", true: "after grant"}[after], func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				r, _ := subscriptionMemoryRuntime(t, nil)
				resources, finish, err := r.BeginContentSubscriptionSetup(t.Context(), sub.HeadSubscriptionPolicy{MaxMessageBytes: 1024}, 4096)
				if err != nil {
					t.Fatal(err)
				}
				defer finish()
				gate := r.processing.(*processingGate)
				life, cancel := context.WithCancel(t.Context())
				defer cancel()
				if after {
					r.processing = contentCancelGate{gate, cancel}
				} else {
					release, err := gate.Acquire(t.Context())
					if err != nil {
						t.Fatal(err)
					}
					defer release()
				}
				result := make(chan error, 1)
				go func() {
					release, err := resources.PrepareInput(life, t.Context(), nil)
					if release != nil {
						release()
					}
					result <- err
				}()
				synctest.Wait()
				if !after {
					if r.CallMemoryUsage().ReservedBytes == 0 || len(gate.slots) != 1 {
						t.Fatal("D wait lost A/shared slot")
					}
					cancel()
					synctest.Wait()
				}
				assertSubscriptionAdmission(t, <-result, sub.AdmissionLifecycle, context.Canceled)
				if after && len(gate.slots) != 0 {
					t.Fatal("post-grant cancellation leaked D")
				}
			})
		})
	}
}
