package subscription

import (
	"context"
	"math/big"
	"sync"
	"testing"
	"testing/synctest"

	"github.com/codermaybe/ethguard/internal/sources/transport"
	"github.com/codermaybe/ethguard/rpc"
	"github.com/ethereum/go-ethereum/core/types"
)

type observationFixture struct {
	mu                           sync.Mutex
	resident, active, activities uint64
	peakActive, peakActivities   uint64
	owners                       uint64
}
type fixtureObservation struct {
	fixture     *observationFixture
	kind        uint8
	bytes, refs uint64
	sealed      bool
}

func (f *observationFixture) begin(kind uint8, bytes uint64) MemoryObservation {
	f.mu.Lock()
	defer f.mu.Unlock()
	o := &fixtureObservation{fixture: f, kind: kind, bytes: bytes, refs: 1}
	switch kind {
	case 0:
		f.active += bytes
		f.peakActive = max(f.peakActive, f.active)
	case 1:
		f.resident += bytes
		f.owners++
	case 2:
		f.activities++
		f.peakActivities = max(f.peakActivities, f.activities)
	}
	return o
}
func (f *observationFixture) Active(bytes uint64, _, _ bool) MemoryObservation {
	return f.begin(0, bytes)
}
func (f *observationFixture) Resident(bytes uint64, _, _ bool) MemoryObservation {
	return f.begin(1, bytes)
}
func (f *observationFixture) Activity() MemoryObservation { return f.begin(2, 0) }
func (o *fixtureObservation) Retain() func() {
	f := o.fixture
	f.mu.Lock()
	if o.sealed {
		f.mu.Unlock()
		panic("retaining sealed observation")
	}
	o.refs++
	f.mu.Unlock()
	return sync.OnceFunc(func() { f.mu.Lock(); defer f.mu.Unlock(); o.drop() })
}
func (o *fixtureObservation) Release() {
	f := o.fixture
	f.mu.Lock()
	defer f.mu.Unlock()
	if !o.sealed {
		o.sealed = true
		o.drop()
	}
}
func (o *fixtureObservation) drop() {
	o.refs--
	if o.refs != 0 {
		return
	}
	f := o.fixture
	switch o.kind {
	case 0:
		f.active -= o.bytes
	case 1:
		f.resident -= o.bytes
		f.owners--
	case 2:
		f.activities--
	}
}
func (f *observationFixture) snapshot() (resident, owners, active, peakActive, peakActivities uint64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.resident, f.owners, f.active, f.peakActive, f.peakActivities
}

func TestObservationSubscriptionCombinedResidentFollowsBothBudgets(t *testing.T) {
	for _, kind := range []string{"head", "logs", "receipts"} {
		t.Run(kind, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				source, _ := newHeadSource("observed")
				load := func() ([]Source, error) { return []Source{source}, nil }
				observer := &observationFixture{}
				options := &MemoryObservationOptions{Observer: observer, RecoveryBytes: 123456}
				var budget *AtomicMemoryBudget
				var closeStream func() error
				var want uint64
				switch kind {
				case "head":
					p := DefaultHeadSubscriptionPolicy()
					s, err := NewHeadObserved(context.Background(), context.Background(), load, p, rpc.CorroborationForwarded, nil, options)
					if err != nil {
						t.Fatal(err)
					}
					budget, closeStream, want = s.budget, s.Close, p.MemoryBytes
					if s.work != nil || s.control != nil {
						t.Fatal("observation authorized head work")
					}
				case "logs":
					p := DefaultLogsSubscriptionPolicy()
					s, err := NewLogsObserved(context.Background(), context.Background(), load, logsQuery(t, `{}`), p, rpc.CorroborationForwarded, nil, options)
					if err != nil {
						t.Fatal(err)
					}
					budget, closeStream, want = s.budget, s.Close, p.MemoryBytes+p.Head.MemoryBytes
					if s.rounds != nil || s.head.work != nil {
						t.Fatal("observation authorized content work")
					}
				case "receipts":
					p := DefaultReceiptsSubscriptionPolicy()
					s, err := NewReceiptsObserved(context.Background(), context.Background(), load, nil, p, rpc.CorroborationForwarded, nil, options)
					if err != nil {
						t.Fatal(err)
					}
					budget, closeStream, want = s.budget, s.Close, p.MemoryBytes+p.Head.MemoryBytes
					if s.rounds != nil || s.head.work != nil {
						t.Fatal("observation authorized receipts work")
					}
				}
				synctest.Wait()
				if r, n, _, _, _ := observer.snapshot(); r != want || n != 1 {
					t.Fatalf("whole stream duplicated: bytes=%d owners=%d want=%d", r, n, want)
				}
				// This lease models the local audit ownership retained after transfer.
				held, err := budget.Reserve(32)
				if err != nil {
					t.Fatal(err)
				}
				if err := closeStream(); err != nil {
					t.Fatal(err)
				}
				synctest.Wait()
				if r, n, _, _, _ := observer.snapshot(); r != want || n != 1 {
					t.Fatalf("Close refunded outstanding local holder: %d / %d", r, n)
				}
				held()
				if r, n, a, _, _ := observer.snapshot(); r != 0 || n != 0 || a != 0 {
					t.Fatalf("last local holder did not retire: %d / %d / %d", r, n, a)
				}
			})
		})
	}
}
func TestObservationHeadDecodeAndProjectionDoNotDoubleChargeResident(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		source, feed := newHeadSource("a")
		observer := &observationFixture{}
		p := testHeadPolicy()
		s, err := NewHeadObserved(context.Background(), context.Background(), func() ([]Source, error) { return []Source{source}, nil }, p, rpc.CorroborationForwarded, nil, &MemoryObservationOptions{Observer: observer, RecoveryBytes: 123})
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = s.Close() }()
		feed.events <- transport.Notification{Result: testHeader(&types.Header{Number: big.NewInt(100), Difficulty: big.NewInt(1)})}
		synctest.Wait()
		event, err := s.Next(context.Background())
		if err != nil || len(event.Path.Appended) != 1 {
			t.Fatalf("head event: %+v / %v", event, err)
		}
		r, n, a, peak, activity := observer.snapshot()
		if r != p.MemoryBytes || n != 1 || a != 0 || peak == 0 || activity == 0 {
			t.Fatalf("work accounting: R=%d owners=%d A=%d peak=%d activity=%d", r, n, a, peak, activity)
		}
	})
}
func TestObservationContentConstructionRollbackRetiresResident(t *testing.T) {
	source, _ := newHeadSource("a")
	observer := &observationFixture{}
	p := DefaultLogsSubscriptionPolicy()
	p.MemoryBytes = 1
	s, err := NewLogsObserved(t.Context(), t.Context(), func() ([]Source, error) { return []Source{source}, nil }, logsQuery(t, `{}`), p, rpc.CorroborationForwarded, nil, &MemoryObservationOptions{Observer: observer})
	if err == nil || s != nil {
		t.Fatal("expected original local construction failure")
	}
	if r, n, a, _, _ := observer.snapshot(); r != 0 || n != 0 || a != 0 {
		t.Fatalf("rollback retained observation: %d / %d / %d", r, n, a)
	}
}

func TestObservationHeadTransferredAuditOutlivesClose(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		source, feed := newHeadSource("a")
		observer := &observationFixture{}
		p := testHeadPolicy()
		s, err := NewHeadObserved(context.Background(), context.Background(), func() ([]Source, error) { return []Source{source}, nil }, p, rpc.CorroborationForwarded, nil, &MemoryObservationOptions{Observer: observer})
		if err != nil {
			t.Fatal(err)
		}
		feed.events <- transport.Notification{Result: testHeader(&types.Header{Number: big.NewInt(100), Difficulty: big.NewInt(1)})}
		synctest.Wait()
		_, held, err := s.NextWithBudget(context.Background(), NewMemoryBudget(1))
		if err == nil || held == nil {
			t.Fatal("expected failed transfer with source audit")
		}
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
		synctest.Wait()
		if r, n, _, _, _ := observer.snapshot(); r != p.MemoryBytes || n != 1 {
			held()
			t.Fatalf("Close refunded outward audit: %d / %d", r, n)
		}
		held()
		if r, n, _, _, _ := observer.snapshot(); r != 0 || n != 0 {
			t.Fatalf("audit release retained stream R: %d / %d", r, n)
		}
	})
}
