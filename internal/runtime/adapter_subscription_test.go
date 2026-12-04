package runtime

import (
	"context"
	"errors"
	"math"
	"testing"
	"testing/synctest"

	"github.com/codermaybe/ethguard/ethapi"
	sub "github.com/codermaybe/ethguard/internal/subscription"
	"github.com/codermaybe/ethguard/rpc"
)

func adapterSubscriptionRuntime(t *testing.T) *Runtime {
	t.Helper()
	r, _ := subscriptionMemoryRuntime(t, func(p *CallMemoryPolicy) {
		p.CapacityBytes, p.MaxResidents, p.MaxCalls, p.ProcessingSlots = 8<<30, 8, 1, 1
		p.Duplex.ReadLimit, p.Duplex.PendingBytes, p.Duplex.ResidentBytes = 2<<20, 2<<20, 16<<20
		for _, work := range []*Workset{&p.Small, &p.Dynamic, &p.Heavy} {
			work.Limits.ResponseLimit, work.Limits.IdentityResponseLimit = 1<<20, 512
			work.Limits.ReferenceResponseLimit, work.Limits.DependencyResponseLimit = 1<<20, 1<<20
		}
		p.Small.Limits.ResponseLimit = 512
	})
	return r
}

func adapterSubscriptionSetup(t *testing.T, r *Runtime, kind AdapterSubscriptionKind) *AdapterSubscriptionSetup {
	t.Helper()
	s, err := r.BeginAdapterSubscriptionEntry(t.Context(), kind)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Admit(t.Context()); err != nil {
		s.FinishInput()
		t.Fatal(err)
	}
	t.Cleanup(func() { s.FinishInput(); s.Stream().Release() })
	return s
}

func TestAdapterSubscriptionSetupAmountAndNativeHandoff(t *testing.T) {
	r := adapterSubscriptionRuntime(t)
	for _, kind := range []AdapterSubscriptionKind{AdapterSubscriptionHeads, AdapterSubscriptionLogs, AdapterSubscriptionReceipts} {
		s := adapterSubscriptionSetup(t, r, kind)
		base := s.resources.setup.maxRound
		from := uint64(0)
		if kind != AdapterSubscriptionHeads {
			from = 256 * (uint64(s.limits.MaxBytes) + s.limits.MaxItems)
		}
		if s.resources.setup.lease.requested != base+from+65536 || s.stream.fixed <= 65536 {
			t.Fatalf("incomplete setup: %d / %d / %d", s.resources.setup.lease.requested, base, from)
		}
		if err := s.Process(t.Context(), func() error { return s.RetainInput(0, 0) }); err != nil {
			t.Fatal(err)
		}
		if kind != AdapterSubscriptionHeads {
			release, err := s.resources.PrepareInput(t.Context(), t.Context(), ethapi.FilterQuery{})
			if err != nil {
				t.Fatal("native input tried to acquire setup twice", err)
			}
			release()
		}
		if kind == AdapterSubscriptionHeads {
			nativeRelease, err := s.resources.AcquireResident(t.Context(), sub.DefaultHeadSubscriptionPolicy().MemoryBytes, 0)
			if err != nil {
				t.Fatal(err)
			}
			if !s.HandedOff() || r.CallMemoryUsage().Entries != 0 || r.CallMemoryUsage().ReservedBytes != 0 {
				t.Fatal("native handoff retained setup entry/A")
			}
			if state := r.callMemory.residents[s.stream.resident]; state.maxRound != base {
				t.Fatal("From expansion became permanent maxRound")
			}
			nativeRelease()
		}
		s.FinishInput()
		s.stream.Release()
		<-s.stream.Done()
	}
}

func TestAdapterSubscriptionRetainsOnlyActualInputBeforeFrom(t *testing.T) {
	r := adapterSubscriptionRuntime(t)
	before := r.CallMemoryUsage().ResidentReservedBytes
	s := adapterSubscriptionSetup(t, r, AdapterSubscriptionLogs)
	if err := s.Process(t.Context(), func() error {
		if err := s.RetainInput(3, 2); err != nil {
			return err
		}
		if s.stream.used != 256*5 || s.input == nil || !s.input.live() {
			t.Fatal("From lacks exact actual-shape input token")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if s.stream.used != 256*5 {
		t.Fatal("input refunded before work exit")
	}
	s.FinishInput()
	if s.stream.used != 0 {
		t.Fatal("input not retired at real exit")
	}
	s.stream.Release()
	if r.CallMemoryUsage().ResidentReservedBytes != before {
		t.Fatal("bridge resident leak")
	}
}

func TestAdapterSubscriptionShapeAndAmountFailuresDoNotGrowLedger(t *testing.T) {
	r := adapterSubscriptionRuntime(t)
	s := adapterSubscriptionSetup(t, r, AdapterSubscriptionLogs)
	if err := s.Process(t.Context(), func() error { return s.RetainInput(uint64(s.limits.MaxBytes)+1, 0) }); !errors.Is(err, rpc.ErrInvalidRequest) {
		t.Fatalf("oversized actual shape: %v", err)
	}
	if s.stream.used != 0 {
		t.Fatal("invalid shape reserved input")
	}
	s.FinishInput()
	s.stream.Release()
	before := r.CallMemoryUsage()
	r.callPolicy.Heavy.Limits.Request.MaxBytes = math.MaxInt64
	if setup, err := r.BeginAdapterSubscriptionEntry(t.Context(), AdapterSubscriptionLogs); setup != nil || !errors.Is(err, rpc.ErrMemoryBudget) {
		t.Fatalf("overflow setup: %v, %v", setup, err)
	}
	if after := r.CallMemoryUsage(); after.Entries != before.Entries || after.ReservedBytes != before.ReservedBytes || after.ResidentReservedBytes != before.ResidentReservedBytes {
		t.Fatal("overflow changed ledger")
	}
}

func TestAdapterStreamExactTokensSlotsAndAmounts(t *testing.T) {
	r := adapterSubscriptionRuntime(t)
	s := adapterSubscriptionSetup(t, r, AdapterSubscriptionHeads)
	s.FinishInput()
	stream := s.stream
	// A copied capability carries the original identity; the lock itself is
	// deliberately fresh so this test does not copy a live mutex.
	copyStream := AdapterStream{self: stream, owner: stream.owner, resident: stream.resident, fixed: stream.fixed}
	if _, err := copyStream.Reserve(1); !errors.Is(err, rpc.ErrInvalidRequest) {
		t.Fatal("copied stream accepted")
	}
	var tokens [8]*AdapterLocalReservation
	for i := range tokens {
		var err error
		tokens[i], err = stream.Reserve(1)
		if err != nil {
			t.Fatal(err)
		}
	}
	if _, err := stream.Reserve(1); !errors.Is(err, rpc.ErrMemoryBudget) {
		t.Fatal("ninth slot accepted")
	}
	copyToken := *tokens[0]
	copyToken.Release()
	if err := copyToken.Process(t.Context(), func() error { t.Fatal("copied token processed"); return nil }); !errors.Is(err, rpc.ErrInvalidRequest) {
		t.Fatal(err)
	}
	if err := tokens[0].Process(t.Context(), func() error {
		if err := tokens[0].Process(t.Context(), func() error { return nil }); !errors.Is(err, rpc.ErrInvalidRequest) {
			t.Fatal("reentrant token accepted")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	for _, token := range tokens {
		token.Release()
	}
	if err := tokens[0].Process(t.Context(), func() error { return nil }); !errors.Is(err, rpc.ErrInvalidRequest) {
		t.Fatal("stale token accepted")
	}
	if _, err := stream.Reserve(math.MaxUint64); !errors.Is(err, rpc.ErrMemoryBudget) {
		t.Fatal("overflow amount accepted")
	}
	exact, err := stream.Reserve(adapterSubscriptionResidentBytes)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := stream.Reserve(1); !errors.Is(err, rpc.ErrMemoryBudget) {
		t.Fatal("exact+1 accepted")
	}
	exact.Release()
	stream.Release()
	if err := exact.Process(t.Context(), func() error { return nil }); !errors.Is(err, rpc.ErrInvalidRequest) {
		t.Fatal("retired stream processed")
	}
}

func TestAdapterStreamReleaseWaitsForActualDExit(t *testing.T) {
	for _, waiting := range []bool{false, true} {
		t.Run(map[bool]string{false: "running", true: "waiting"}[waiting], func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				r := adapterSubscriptionRuntime(t)
				before := r.CallMemoryUsage().ResidentReservedBytes
				s := adapterSubscriptionSetup(t, r, AdapterSubscriptionHeads)
				s.FinishInput()
				token, err := s.stream.Reserve(16)
				if err != nil {
					t.Fatal(err)
				}
				var gateRelease func()
				if waiting {
					gateRelease, err = r.processing.Acquire(context.Background())
					if err != nil {
						t.Fatal(err)
					}
				}
				entered, unblock, done := make(chan struct{}), make(chan struct{}), make(chan error, 1)
				go func() {
					done <- token.Process(context.Background(), func() error { close(entered); <-unblock; return nil })
				}()
				synctest.Wait()
				token.Release()
				s.stream.Release()
				if r.CallMemoryUsage().ResidentReservedBytes != before+adapterSubscriptionResidentBytes {
					t.Fatal("R refunded before D exited")
				}
				select {
				case <-s.stream.Done():
					t.Fatal("early stream done")
				default:
				}
				if waiting {
					gateRelease()
				} else {
					close(unblock)
				}
				err = <-done
				if waiting && !errors.Is(err, rpc.ErrInvalidRequest) {
					t.Fatalf("sealed waiting token processed: %v", err)
				}
				<-s.stream.Done()
				if r.CallMemoryUsage().ResidentReservedBytes != before || len(r.processing.(*processingGate).slots) != 0 {
					t.Fatal("D/local/R leak")
				}
			})
		})
	}
}

func TestAdapterSetupPauseJoinsEscapedLocalWithoutCleanupTask(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := adapterSubscriptionRuntime(t)
		s := adapterSubscriptionSetup(t, r, AdapterSubscriptionHeads)
		s.FinishInput()
		token, err := s.stream.Reserve(1)
		if err != nil {
			t.Fatal(err)
		}
		entered, unblock, done, idle := make(chan struct{}), make(chan struct{}), make(chan struct{}), make(chan struct{})
		go func() {
			_ = token.Process(context.Background(), func() error { close(entered); <-unblock; return nil })
			close(done)
		}()
		<-entered
		if s.stream.PauseSetup(func() { close(idle) }) {
			t.Fatal("active local considered idle")
		}
		if _, err := s.stream.Reserve(1); !errors.Is(err, rpc.ErrInvalidRequest) {
			t.Fatal("paused setup admitted new work")
		}
		select {
		case <-idle:
			t.Fatal("early idle")
		default:
		}
		close(unblock)
		<-done
		<-idle
		s.stream.Start()
		if err := token.Process(t.Context(), func() error { return nil }); err != nil {
			t.Fatal(err)
		}
		token.Release()
		s.stream.Release()
	})
}

func TestAdapterSubscriptionZeroAndCopiedSetupAreHarmless(t *testing.T) {
	for _, s := range []*AdapterSubscriptionSetup{nil, {}} {
		if err := s.RetainInput(0, 0); !errors.Is(err, rpc.ErrInvalidRequest) {
			t.Fatal(err)
		}
		if s.HandedOff() {
			t.Fatal("zero setup handed off")
		}
		s.FinishInput()
	}
	r := adapterSubscriptionRuntime(t)
	s := adapterSubscriptionSetup(t, r, AdapterSubscriptionHeads)
	copySetup := *s
	copySetup.FinishInput()
	if err := copySetup.Process(t.Context(), func() error { return nil }); !errors.Is(err, rpc.ErrInvalidRequest) {
		t.Fatal(err)
	}
	if r.CallMemoryUsage().ReservedBytes == 0 {
		t.Fatal("copied setup retired real lease")
	}
}
