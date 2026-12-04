package subscription

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"

	"github.com/codermaybe/ethguard/ethapi"
)

type projectionDestination struct {
	*AtomicMemoryBudget
	process func(context.Context, func() error) error
}

func (b projectionDestination) Process(ctx context.Context, fn func() error) error {
	return b.process(ctx, fn)
}

func stoppedProjectionHead(t *testing.T) (*HeadSubscription, *AtomicMemoryBudget) {
	t.Helper()
	source := NewMemoryBudget(0)
	queue := NewEventQueue(source)
	header, err := NewPayloadArena(source).Store(&ethapi.Header{}, 128)
	if err != nil {
		t.Fatal(err)
	}
	if err := queue.Push(Event{Delta: &PathDelta{Appended: []DeliveredHeader{{Header: header}}}}); err != nil {
		t.Fatal(err)
	}
	done, watcher := make(chan struct{}), make(chan struct{})
	close(done)
	close(watcher)
	return &HeadSubscription{queue: queue, stopping: true, done: done, watcherDone: watcher}, source
}

func TestHeadProjectionUsesDestinationOnlyAfterReserveOutsideQueueLock(t *testing.T) {
	head, source := stoppedProjectionHead(t)
	destination := NewMemoryBudget(0)
	called := false
	processor := projectionDestination{destination, func(ctx context.Context, fn func() error) error {
		called = true
		if destination.Used() == 0 || source.Used() == 0 {
			t.Fatal("projection lacks overlapping source/destination ownership")
		}
		if !head.queue.mu.TryLock() {
			t.Fatal("queue mutation lock crossed D")
		}
		head.queue.mu.Unlock()
		return fn()
	}}
	event, release, err := head.NextWithBudget(t.Context(), processor)
	if err != nil || !called || len(event.Path.Appended) != 1 || release == nil {
		t.Fatalf("projection: %+v %v called=%v", event, err, called)
	}
	if source.Used() != 0 || destination.Used() == 0 {
		t.Fatal("wrong projection handoff")
	}
	release()
	if destination.Used() != 0 {
		t.Fatal("destination leak")
	}
}

func TestHeadProjectionDestinationRejectsBeforeProcess(t *testing.T) {
	head, source := stoppedProjectionHead(t)
	before := source.Used()
	processor := projectionDestination{NewMemoryBudget(1), func(context.Context, func() error) error {
		t.Fatal("rejected destination entered processing")
		return nil
	}}
	_, release, err := head.NextWithBudget(t.Context(), processor)
	if !errors.Is(err, ErrMemoryBudget) || source.Used() != before {
		t.Fatalf("failed transfer changed ownership: %v", err)
	}
	if release != nil {
		release()
	}
	_ = head.Close()
	if source.Used() != 0 {
		t.Fatal("failed transfer source leak")
	}
}

func TestHeadCloseCancelsProjectionWaitAndJoinsActualProcessing(t *testing.T) {
	for _, running := range []bool{false, true} {
		t.Run(map[bool]string{false: "waiting", true: "running"}[running], func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				head, source := stoppedProjectionHead(t)
				destination := NewMemoryBudget(0)
				entered, canceled, unblock := make(chan struct{}), make(chan struct{}), make(chan struct{})
				nextDone, closeDone := make(chan error, 1), make(chan struct{})
				processor := projectionDestination{destination, func(ctx context.Context, fn func() error) error {
					if running {
						if err := fn(); err != nil {
							return err
						}
					}
					close(entered)
					<-ctx.Done()
					close(canceled)
					if running {
						<-unblock
						return nil
					}
					return ctx.Err()
				}}
				go func() {
					_, release, err := head.NextWithBudget(context.Background(), processor)
					if release != nil {
						release()
					}
					nextDone <- err
				}()
				<-entered
				go func() { _ = head.Close(); close(closeDone) }()
				<-canceled
				if running {
					select {
					case <-closeDone:
						t.Fatal("Close returned before real processing exit")
					default:
					}
					if source.Used() == 0 || destination.Used() == 0 {
						t.Fatal("processing refunded early")
					}
					close(unblock)
				}
				<-closeDone
				if err := <-nextDone; !errors.Is(err, context.Canceled) {
					t.Fatalf("canceled projection: %v", err)
				}
				if source.Used() != 0 || destination.Used() != 0 {
					t.Fatal("projection cancellation leak")
				}
			})
		})
	}
}

func TestOrdinaryHeadTransferDoesNotAcquireOptionalProcessing(t *testing.T) {
	budget := headTransferBudget{NewMemoryBudget(0)}
	if _, ok := any(budget).(interface {
		Process(context.Context, func() error) error
	}); ok {
		t.Fatal("ordinary wrapper invented processing capability")
	}
	queue := NewEventQueue(NewMemoryBudget(0))
	if err := queue.Push(Event{}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	_, release, err := queue.nextProjected(ctx, budget, func(Event) error { cancel(); return nil })
	if err != nil || release == nil {
		t.Fatalf("ordinary projection changed its original cancellation cut: %v", err)
	}
	release()
}
