package subscription

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/codermaybe/ethguard/ethapi"
	"github.com/codermaybe/ethguard/rpc"
)

type transferBudgetFunc func(uint64) (func(), error)

func (f transferBudgetFunc) Reserve(n uint64) (func(), error) { return f(n) }

func TestTransferReserveCanObserveAndAbortWithoutMainLock(t *testing.T) {
	for _, terminal := range []bool{false, true} {
		t.Run(fmt.Sprint(terminal), func(t *testing.T) {
			source := NewMemoryBudget(0)
			q := NewEventQueue(source)
			if terminal {
				hold, _ := source.Reserve(100)
				_ = q.Close(&TerminalError{Cause: ErrRecoveryExhausted, release: hold})
			} else {
				if err := q.Push(Event{Header: testLease(t, NewPayloadArena(source), "payload")}); err != nil {
					t.Fatal(err)
				}
			}
			destination := NewMemoryBudget(0)
			_, release, err := q.NextWithBudget(context.Background(), transferBudgetFunc(func(n uint64) (func(), error) { q.Abort(); return destination.Reserve(n) }))
			if !errors.Is(err, ErrClosed) || release != nil || source.Used() != 0 || destination.Used() != 0 {
				t.Fatalf("abort transfer err=%v source=%d destination=%d", err, source.Used(), destination.Used())
			}
		})
	}
}

func TestContentCloseJoinsInFlightTransferAndPreservesCauseOnly(t *testing.T) {
	for _, terminal := range []bool{false, true} {
		t.Run(fmt.Sprint(terminal), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				life, cancel := context.WithCancel(context.Background())
				budget := NewMemoryBudget(0)
				done, watcher := make(chan struct{}), make(chan struct{})
				close(watcher)
				s := &contentSubscription[LogsEvent]{life: life, cancel: cancel, budget: budget, done: done, watcherDone: watcher, terminated: make(chan struct{}), drained: make(chan struct{}), notify: make(chan struct{}, 1)}
				hold, _ := budget.Reserve(100)
				if terminal {
					entry := &auditEntry{record: AuditRecord{Sequence: 1}, release: func() {}}
					wrapped := &TransferError{Cause: fmt.Errorf("fetch: %w", &TerminalError{Cause: ErrRecoveryExhausted, Audit: AuditRange{First: 1, Last: 1, first: entry}}), Audit: AuditRange{First: 1, Last: 1, first: entry}}
					s.finish(wrapped, AuditRange{First: 1, Last: 1, first: entry}, nil, []func(){hold})
					var transfer *TransferError
					var head *TerminalError
					if !errors.Is(s.TerminalError(), ErrRecoveryExhausted) || errors.As(s.TerminalError(), &transfer) || errors.As(s.TerminalError(), &head) {
						t.Fatalf("cause retains ownership: %T %v", s.TerminalError(), s.TerminalError())
					}
				} else {
					if err := s.publish(LogsEvent{}, 0, 1, AnchorNode{}, 0, []func(){hold}); err != nil {
						t.Fatal(err)
					}
				}
				go func() {
					if !terminal {
						<-life.Done()
						s.finish(life.Err(), AuditRange{}, nil, nil)
					}
					close(done)
				}()
				entered, releaseReserve := make(chan struct{}), make(chan struct{})
				nextDone := make(chan struct{})
				destination := NewMemoryBudget(0)
				go func() {
					defer close(nextDone)
					_, _, release, err := s.nextWithBudget(context.Background(), transferBudgetFunc(func(n uint64) (func(), error) {
						_ = s.TerminalError()
						close(entered)
						<-releaseReserve
						return destination.Reserve(n)
					}))
					if release != nil {
						release()
					}
					if !errors.Is(err, ErrClosed) {
						t.Errorf("Next=%v", err)
					}
					select {
					case <-s.Terminated():
					default:
						t.Error("Next exposed closure before the producer settled its cause")
					}
				}()
				<-entered
				// Mutex waits are not durable in a synctest bubble. Resume the
				// reservation at Close's cancellation cut, then check ownership
				// at Close's return, before independently joining Next.
				s.cancel = func() {
					cancel()
					close(releaseReserve)
				}
				_ = s.Close()
				if budget.Used() != 0 || destination.Used() != 0 {
					t.Fatalf("content=%d destination=%d", budget.Used(), destination.Used())
				}
				if terminal && !errors.Is(s.TerminalError(), ErrRecoveryExhausted) {
					t.Fatal("Close changed established cause")
				}
				if !terminal && s.TerminalError() != nil {
					t.Fatal("intentional Close gained failure")
				}
				<-nextDone
			})
		})
	}
}

func TestContentTransferBudgetRejectsBeforeOwnershipAndAllowsRetry(t *testing.T) {
	life, cancel := context.WithCancel(context.Background())
	defer cancel()
	budget := NewMemoryBudget(0)
	s := &contentSubscription[LogsEvent]{life: life, cancel: cancel, budget: budget, terminated: make(chan struct{}), drained: make(chan struct{}), notify: make(chan struct{}, 1)}
	data := ethapi.Data("0x" + strings.Repeat("ab", 1<<20))
	event := LogsEvent{Path: LogsPathDelta{Appended: []LogsDelivery{{Logs: []ethapi.Log{{Data: &data}}}}}}
	hold, _ := budget.Reserve(uint64(len(data)))
	if err := s.publish(event, 0, 1, AnchorNode{}, 0, []func(){hold}); err != nil {
		t.Fatal(err)
	}
	before := budget.Used()
	if _, _, release, err := s.nextWithBudget(context.Background(), NewMemoryBudget(1024)); !errors.Is(err, ErrMemoryBudget) || release != nil {
		t.Fatalf("reserve=%v release=%v", err, release != nil)
	}
	if budget.Used() != before {
		t.Fatal("failure released source ownership")
	}
	destination := NewMemoryBudget(16 << 20)
	got, _, release, err := s.nextWithBudget(context.Background(), destination)
	if err != nil || release == nil || len(*got.Path.Appended[0].Logs[0].Data) != len(data) {
		t.Fatalf("retry=%v", err)
	}
	if budget.Used() != 0 || destination.Used() < uint64(len(data)) {
		t.Fatal("ownership transfer incomplete")
	}
	release()
	release()
	if destination.Used() != 0 {
		t.Fatal("release leaked")
	}
}

func TestContentTerminalBudgetRejectsWithoutConsumingLogsOrReceipts(t *testing.T) {
	for _, kind := range []string{"logs", "receipts"} {
		t.Run(kind, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				first := makeLogsBlock(t, nil, 100, 1, 1)
				missing := makeLogsBlock(t, first.head, 101, 1, 1)
				if kind == "logs" {
					s, feeds := startTestLogs(t, context.Background(), `{}`, testLogsPolicy(), logsFixtureLookup(t, first))
					pushLogsHead(feeds, first.head)
					event := nextLogs(t, s)
					pushLogsHead(feeds, missing.head)
					assertContentTerminalTransferRetry(t, s.contentSubscription, event.Path.Appended[0].Node, event.Path.NewVersion, s.NextWithBudget)
				} else {
					s, feeds := startTestReceipts(t, context.Background(), nil, testReceiptsPolicy(), receiptLookup(t, first))
					pushLogsHead(feeds, first.head)
					event := nextReceipts(t, s)
					pushLogsHead(feeds, missing.head)
					assertContentTerminalTransferRetry(t, s.contentSubscription, event.Path.Appended[0].Node, event.Path.NewVersion, s.NextWithBudget)
				}
			})
		})
	}
}

func assertContentTerminalTransferRetry[E any](t *testing.T, s *contentSubscription[E], tip AnchorNode, version uint64, next func(context.Context, MemoryBudget) (E, func(), error)) {
	t.Helper()
	<-s.done
	synctest.Wait()
	if !errors.Is(s.TerminalError(), ErrRecoveryExhausted) {
		t.Fatalf("producer cause=%v", s.TerminalError())
	}
	// Snapshot the actual frozen failure window, including the pending Head
	// delta and every completed/unfinished content request, before any transfer.
	s.mu.Lock()
	var frozen *contentTerminalError
	ok := errors.As(s.terminal, &frozen)
	if !ok {
		s.mu.Unlock()
		t.Fatalf("missing content terminal: %T", s.terminal)
	}
	wantAudit := slices.Collect(frozen.Audit.All())
	wantContent := slices.Clone(frozen.ContentAudit)
	s.mu.Unlock()
	if len(wantAudit) == 0 || len(wantContent) == 0 {
		t.Fatal("fixture failed to produce both terminal audit windows")
	}
	before, headBefore := s.budget.Used(), s.head.budget.Used()
	if before == 0 {
		t.Fatal("unread terminal has no source ownership")
	}
	destination := NewMemoryBudget(0)
	rejected := errors.New("destination rejected terminal")
	var zero E
	event, release, err := next(context.Background(), transferBudgetFunc(func(uint64) (func(), error) {
		if s.budget.Used() != before || s.head.budget.Used() != headBefore {
			t.Error("source ownership released before destination admission")
		}
		return nil, rejected
	}))
	if !errors.Is(err, rejected) || release != nil || !reflect.DeepEqual(event, zero) {
		t.Fatalf("rejected terminal: event=%+v release=%v err=%v", event, release != nil, err)
	}
	if s.budget.Used() != before || s.head.budget.Used() != headBefore {
		t.Fatal("destination rejection consumed terminal source ownership")
	}
	event, release, err = next(context.Background(), transferBudgetFunc(func(n uint64) (func(), error) {
		if s.budget.Used() != before || s.head.budget.Used() != headBefore {
			t.Error("retry released source ownership before destination admission")
		}
		return destination.Reserve(n)
	}))
	if release == nil {
		t.Fatalf("accepted terminal has no destination lease: %v", err)
	}
	defer release()
	if !reflect.DeepEqual(event, zero) || !errors.Is(err, ErrRecoveryExhausted) {
		t.Fatalf("retry changed failure: event=%+v err=%v", event, err)
	}
	var gotTip AnchorNode
	var gotVersion uint64
	var gotAudit AuditRange
	var gotContent []ContentAudit
	var logsTerminal *LogsTerminalError
	var receiptsTerminal *ReceiptsTerminalError
	switch {
	case errors.As(err, &logsTerminal):
		gotTip, gotVersion, gotAudit, gotContent = logsTerminal.CommittedTip, logsTerminal.PathVersion, logsTerminal.Audit, logsTerminal.ContentAudit
	case errors.As(err, &receiptsTerminal):
		gotTip, gotVersion, gotAudit, gotContent = receiptsTerminal.CommittedTip, receiptsTerminal.PathVersion, receiptsTerminal.Audit, receiptsTerminal.ContentAudit
	default:
		t.Fatalf("wrong public terminal type: %T", err)
	}
	if gotTip != tip || gotVersion != version || gotAudit.First != frozen.Audit.First || gotAudit.Last != frozen.Audit.Last || !reflect.DeepEqual(slices.Collect(gotAudit.All()), wantAudit) || !reflect.DeepEqual(gotContent, wantContent) {
		t.Fatalf("retry lost terminal position or audit: tip=%+v version=%d head=%+v content=%+v", gotTip, gotVersion, gotAudit, gotContent)
	}
	if s.budget.Used() != 0 || s.head.budget.Used() != 0 || destination.Used() == 0 {
		t.Fatalf("accepted ownership: content=%d head=%d destination=%d", s.budget.Used(), s.head.budget.Used(), destination.Used())
	}
	event, repeatedRelease, err := next(context.Background(), destination)
	if !errors.Is(err, ErrNextAfterTerminal) || repeatedRelease != nil || !reflect.DeepEqual(event, zero) {
		t.Fatalf("terminal repeated: event=%+v release=%v err=%v", event, repeatedRelease != nil, err)
	}
	release()
	release()
	if s.budget.Used() != 0 || s.head.budget.Used() != 0 || destination.Used() != 0 {
		t.Fatalf("released ownership: content=%d head=%d destination=%d", s.budget.Used(), s.head.budget.Used(), destination.Used())
	}
}

func TestContentIntentionalAbortWinsCancellationRace(t *testing.T) {
	for range 100 {
		life, cancel := context.WithCancel(context.Background())
		s := &contentSubscription[LogsEvent]{life: life, cancel: cancel, budget: NewMemoryBudget(0), terminated: make(chan struct{}), drained: make(chan struct{}), notify: make(chan struct{}, 1)}
		var wg sync.WaitGroup
		wg.Go(func() { <-life.Done(); s.finish(context.Canceled, AuditRange{}, nil, nil) })
		s.abort()
		wg.Wait()
		if s.TerminalError() != nil {
			t.Fatal(s.TerminalError())
		}
	}
}

func TestStableTerminalCauseStripsJoinedAuditOwners(t *testing.T) {
	budget := NewMemoryBudget(0)
	release, _ := budget.Reserve(128)
	entry := &auditEntry{record: AuditRecord{Sequence: 1}, release: release}
	audit := AuditRange{First: 1, Last: 1, first: entry}
	first := errors.New("upstream failed")
	second := errors.New("transfer failed")
	raw := fmt.Errorf("outer: %w", errors.Join(&TerminalError{Cause: first, Audit: audit}, &TransferError{Cause: second, Audit: audit}))
	clean := stableTerminalCause(raw)
	var head *TerminalError
	var transfer *TransferError
	if !errors.Is(clean, first) || !errors.Is(clean, second) || errors.As(clean, &head) || errors.As(clean, &transfer) {
		t.Fatalf("wrong stable cause: %v", clean)
	}
	audit.releaseOwned()
	if budget.Used() != 0 {
		t.Fatal("source audit not released")
	}
}

func TestHeadDestinationIncludesDynamicSourceIdentities(t *testing.T) {
	id := strings.Repeat("long-source-", 1<<14)
	event := Event{Evaluation: EvaluationSnapshot{Witnesses: []PathWitness{{Epoch: SourceEpoch{SourceID: id}}}}, Delta: &PathDelta{Appended: []DeliveredHeader{{ObjectSupplier: ObjectSupplier{Epoch: SourceEpoch{SourceID: id}}}}}, Audit: AuditRange{First: 1, Last: 1, first: &auditEntry{record: AuditRecord{Sequence: 1, Epoch: SourceEpoch{SourceID: id}}}}}
	if n := transferEventBytes(event); n < uint64(3*len(id)) {
		t.Fatalf("dynamic identity bytes missing: %d", n)
	}
}

func TestHeadIntentionalTerminationPrecedesQueueAbort(t *testing.T) {
	for _, ownerStop := range []bool{false, true} {
		t.Run(fmt.Sprint(ownerStop), func(t *testing.T) {
			owner, cancel := context.WithCancel(context.Background())
			defer cancel()
			source, _ := newHeadSource("a")
			s, err := startNewHeadSubscription(owner, context.Background(), []Source{source}, testHeadPolicy(), rpc.CorroborationForwarded, RuntimeHooks{})
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = s.Close() }()
			// Block queue mutation: producer termination must become visible before
			// Close/owner cancellation can acquire the queue and wake its readers.
			s.queue.mu.Lock()
			stopped := make(chan struct{})
			go func() {
				if ownerStop {
					cancel()
				} else {
					_ = s.Close()
				}
				close(stopped)
			}()
			select {
			case <-s.Terminated():
				s.queue.mu.Unlock()
			case <-time.After(time.Second):
				s.queue.mu.Unlock()
				t.Fatal("queue abort precedes stable intentional termination")
			}
			<-stopped
			if s.TerminalError() != nil {
				t.Fatal(s.TerminalError())
			}
			_ = s.Close()
			if s.budget.Used() != 0 {
				t.Fatal("close leaked source memory")
			}
		})
	}
}
