package subscription

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"sync"
	"time"
)

// Status observes progress and terminal causes without retaining stream payload
// or audit ownership. Delivery and cleanup remain with the subscription owner.

const statusHistoryLimit = 32

const subscriptionWarningFloor = 30 * time.Second

// ErrorSummary never retains the original error or its attached evidence.
type ErrorSummary struct{ Code, Message string }

// StallStatus describes observed lack of progress, never a proven dead peer.
type StallStatus struct {
	Stage  string
	Since  time.Time
	Detail string
}

// SubscriptionStatus tracks one logical stream and its optional channel bridge.
// PendingNative counts complete native events; PendingDelivery counts channel
// values, including values already removed from the bridge queue by its sender.
// Delivered timestamps describe transfer of ownership, not a business Ack.
type SubscriptionStatus struct {
	ID, Method, Phase                                  string
	CreatedAt, LastSourceAt, LastPathAt, LastContentAt time.Time
	LastNativeDeliveredAt, LastDeliveredAt, EndedAt    time.Time
	LastBlockNumber                                    uint64
	LastBlockHash                                      string
	PathVersion, ContentVersion                        uint64
	Support, Required, Basis                           int
	PendingNative, PendingDelivery                     uint64
	Adapter                                            bool
	CoreErr, AdapterErr                                ErrorSummary
	Stall                                              StallStatus
}

// StatusTracker owns the in-memory history and lifecycle log worker for one
// client's subscriptions.
type StatusTracker struct {
	mu        sync.Mutex
	records   map[string]*subscriptionRecord
	history   []string
	sequence  uint64
	done      chan struct{}
	stop      chan struct{}
	wake      chan struct{}
	stopped   bool
	owner     context.Context
	logger    *slog.Logger
	summarize func(error) ErrorSummary
}

func NewStatusTracker(owner context.Context, logger *slog.Logger, summarize func(error) ErrorSummary) *StatusTracker {
	return &StatusTracker{owner: owner, logger: logger, summarize: summarize}
}

// Close stops the worker without joining a logger that may close its client.
func (t *StatusTracker) Close() {
	t.mu.Lock()
	defer t.mu.Unlock()
	if !t.stopped {
		t.stopped = true
		if t.stop != nil {
			close(t.stop)
		}
	}
}

type subscriptionRecord struct {
	status                                   SubscriptionStatus
	contentSince, nativeSince, deliverySince time.Time
	lastCadenceAt                            time.Time
	cadence                                  time.Duration
	cadenceSamples                           int
	nativeEnded, adapterEnded, archived      bool
	lifecycle                                [3]string
	lifecycleCount                           int
}

// Snapshot returns caller-owned status values sorted by subscription ID.
func (t *StatusTracker) Snapshot(now time.Time) []SubscriptionStatus {
	t.mu.Lock()
	var snapshots []SubscriptionStatus
	for _, record := range t.records {
		value := record.status
		value.Stall = subscriptionStall(record, now)
		snapshots = append(snapshots, value)
	}
	t.mu.Unlock()
	sort.Slice(snapshots, func(i, j int) bool { return snapshots[i].ID < snapshots[j].ID })
	return snapshots
}

func (t *StatusTracker) Start(ctx context.Context, method string, adapter bool) (context.Context, *DeliveryStatus) {
	now := time.Now()
	t.mu.Lock()
	if t.records == nil {
		t.records = make(map[string]*subscriptionRecord)
	}
	t.sequence++
	id := fmt.Sprintf("subscription/%d", t.sequence)
	r := &subscriptionRecord{status: SubscriptionStatus{ID: id, Method: method, Phase: "starting", CreatedAt: now}}
	r.status.Adapter = adapter
	progress := &DeliveryStatus{tracker: t, id: id}
	t.records[id] = r
	if t.done == nil && t.owner != nil && t.owner.Err() == nil && !t.stopped {
		t.done = make(chan struct{})
		t.stop = make(chan struct{})
		t.wake = make(chan struct{}, 1)
		go t.runSubscriptionStatus(t.done)
	}
	t.queueSubscriptionLifecycleLocked(r, "starting")
	t.mu.Unlock()
	return WithProgress(ctx, id, func(event Progress) { t.recordSubscriptionProgress(id, event) }), progress
}

func (t *StatusTracker) recordSubscriptionProgress(id string, event Progress) {
	cause := t.summarize(event.Error)
	t.mu.Lock()
	defer t.mu.Unlock()
	r := t.records[id]
	if r == nil {
		return
	}
	s := &r.status
	head := s.Method == "eth_subscribe:newHeads"
	if r.nativeEnded && event.Stage != "head_delivered" && event.Stage != "content_delivered" && event.Stage != "head_discarded" && event.Stage != "content_discarded" {
		return
	}
	switch event.Stage {
	case "basis":
		s.Required, s.Basis = event.Required, event.Basis
	case "source":
		s.LastSourceAt = event.At
	case "path":
		if s.PathVersion != 0 && event.Block.Number == s.LastBlockNumber+1 && !r.lastCadenceAt.IsZero() {
			elapsed := event.At.Sub(r.lastCadenceAt)
			if elapsed > 0 {
				if r.cadenceSamples == 0 {
					r.cadence = elapsed
				} else {
					r.cadence = r.cadence/2 + elapsed/2
				}
				r.cadenceSamples++
			}
		}
		r.lastCadenceAt = event.At
		if s.Phase == "starting" {
			t.queueSubscriptionLifecycleLocked(r, "active")
		}
		s.Phase, s.LastPathAt = "active", event.At
		s.LastBlockNumber, s.LastBlockHash = event.Block.Number, fmt.Sprintf("0x%x", event.Block.Hash)
		s.PathVersion, s.Support, s.Required, s.Basis = event.Version, event.Support, event.Required, event.Basis
		if head {
			if s.PendingNative == 0 {
				r.nativeSince = event.At
			}
			s.PendingNative++
		} else if s.ContentVersion < s.PathVersion && r.contentSince.IsZero() {
			r.contentSince = event.At
		}
	case "content":
		s.LastContentAt, s.ContentVersion = event.At, event.Version
		if s.ContentVersion >= s.PathVersion {
			r.contentSince = time.Time{}
		} else {
			r.contentSince = event.At
		}
		if s.PendingNative == 0 {
			r.nativeSince = event.At
		}
		s.PendingNative++
	case "head_delivered", "content_delivered":
		if (event.Stage == "head_delivered") != head {
			return
		}
		if s.PendingNative > 0 {
			s.PendingNative--
		}
		s.LastNativeDeliveredAt = event.At
		if !s.Adapter {
			s.LastDeliveredAt = event.At
		}
		if s.PendingNative == 0 {
			r.nativeSince = time.Time{}
		} else {
			r.nativeSince = event.At
		}
	case "setup_terminal":
		r.nativeEnded = true
		s.CoreErr = cause
		t.finishSubscriptionStatusLocked(r, event.At)
	case "head_discarded", "content_discarded":
		if (event.Stage == "head_discarded") == head {
			s.PendingNative = 0
			r.nativeSince = time.Time{}
		}
	case "head_terminal", "content_terminal":
		if (event.Stage == "head_terminal") != head {
			return
		}
		r.nativeEnded = true
		s.CoreErr = cause
		t.finishSubscriptionStatusLocked(r, event.At)
	}
}

// DeliveryStatus records native setup and adapter delivery for one stream.
type DeliveryStatus struct {
	tracker *StatusTracker
	id      string
}

// Pending adds channel values before they enter the sender's queue.
func (d *DeliveryStatus) Pending(count int) {
	if d == nil || d.tracker == nil || count <= 0 {
		return
	}
	t := d.tracker
	t.mu.Lock()
	defer t.mu.Unlock()
	if r := t.records[d.id]; r != nil && !r.adapterEnded {
		if r.status.PendingDelivery == 0 {
			r.deliverySince = time.Now()
		}
		r.status.PendingDelivery += uint64(count)
	}
}

// Delivered records one successful channel send, not host processing.
func (d *DeliveryStatus) Delivered() {
	if d == nil || d.tracker == nil {
		return
	}
	t := d.tracker
	t.mu.Lock()
	defer t.mu.Unlock()
	if r := t.records[d.id]; r != nil && !r.adapterEnded {
		if r.status.PendingDelivery > 0 {
			r.status.PendingDelivery--
		}
		r.status.LastDeliveredAt = time.Now()
		if r.status.PendingDelivery == 0 {
			r.deliverySince = time.Time{}
		} else {
			r.deliverySince = r.status.LastDeliveredAt
		}
	}
}

// Stop records the established adapter terminal cause after its delivery exits.
func (d *DeliveryStatus) Stop(coreErr, adapterErr error) {
	if d == nil || d.tracker == nil {
		return
	}
	t := d.tracker
	core, adapter := t.summarize(coreErr), t.summarize(adapterErr)
	t.mu.Lock()
	defer t.mu.Unlock()
	if r := t.records[d.id]; r != nil && !r.adapterEnded {
		r.adapterEnded = true
		if r.status.CoreErr.Code == "" {
			r.status.CoreErr = core
		}
		r.status.AdapterErr = adapter
		t.finishSubscriptionStatusLocked(r, time.Now())
	}
}

// StopCore completes a failed native setup before an owner was constructed.
func (d *DeliveryStatus) StopCore(err error) {
	if d == nil || d.tracker == nil {
		return
	}
	d.tracker.recordSubscriptionProgress(d.id, Progress{Stage: "setup_terminal", At: time.Now(), Error: err})
}

func (t *StatusTracker) finishSubscriptionStatusLocked(r *subscriptionRecord, now time.Time) {
	if r.status.Adapter && !r.adapterEnded {
		return
	}
	if !r.nativeEnded && !r.adapterEnded {
		return
	}
	r.status.Phase = "stopped"
	if r.status.CoreErr.Code != "" || r.status.AdapterErr.Code != "" {
		r.status.Phase = "failed"
	}
	r.status.EndedAt = now
	if r.adapterEnded {
		r.status.PendingDelivery = 0
	}
	r.status.Stall = StallStatus{}
	if !r.archived {
		t.queueSubscriptionLifecycleLocked(r, r.status.Phase)
		r.archived = true
		t.history = append(t.history, r.status.ID)
		if len(t.history) > statusHistoryLimit {
			delete(t.records, t.history[0])
			t.history = t.history[1:]
		}
	}
}

func subscriptionStall(r *subscriptionRecord, now time.Time) StallStatus {
	s := r.status
	if s.Phase == "stopped" || s.Phase == "failed" {
		return StallStatus{}
	}
	stage, since, detail := "", time.Time{}, ""
	threshold := subscriptionWarningFloor
	switch {
	case s.PendingDelivery > 0:
		stage, since, detail = "delivery", r.deliverySince, "channel delivery has pending values"
	case s.PendingNative > 0:
		stage, since, detail = "consumption", r.nativeSince, "native events await consumption"
	case !r.contentSince.IsZero():
		stage, since, detail = "content", r.contentSince, "accepted path content has not completed"
	case s.Phase == "starting":
		stage, since, detail = "starting", s.CreatedAt, "first accepted path is not ready; cause unconfirmed"
	case !s.LastPathAt.IsZero():
		stage, since, detail = "path", s.LastPathAt, "accepted path has not advanced; cause unconfirmed"
		if r.cadenceSamples < 3 {
			return StallStatus{}
		}
		if r.cadence > threshold/4 {
			threshold = 4 * r.cadence
		}
	}
	if since.IsZero() || now.Sub(since) < threshold {
		return StallStatus{}
	}
	return StallStatus{Stage: stage, Since: since, Detail: detail}
}

func (t *StatusTracker) runSubscriptionStatus(done chan struct{}) {
	defer close(done)
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-t.stop:
			t.flushSubscriptionStatus(time.Now())
			return
		case <-t.wake:
			t.flushSubscriptionStatus(time.Now())
		case now := <-ticker.C:
			t.flushSubscriptionStatus(now)
		}
	}
}

// A fixed three-entry mailbox per record covers creation, first progress and
// termination. Source/producer locks never invoke a host logger. A slow logger
// does not create per-event goroutines or an unbounded event queue.
func (t *StatusTracker) queueSubscriptionLifecycleLocked(r *subscriptionRecord, phase string) {
	if r.lifecycleCount < len(r.lifecycle) {
		r.lifecycle[r.lifecycleCount] = phase
		r.lifecycleCount++
	}
	select {
	case t.wake <- struct{}{}:
	default:
	}
}

func (t *StatusTracker) flushSubscriptionStatus(now time.Time) {
	type transition struct {
		state SubscriptionStatus
		phase string
	}
	var transitions []transition
	t.mu.Lock()
	for _, r := range t.records {
		for i := 0; i < r.lifecycleCount; i++ {
			transitions = append(transitions, transition{r.status, r.lifecycle[i]})
			r.lifecycle[i] = ""
		}
		r.lifecycleCount = 0
		next := subscriptionStall(r, now)
		if next.Stage != r.status.Stall.Stage {
			r.status.Stall = next
			transitions = append(transitions, transition{state: r.status})
		}
	}
	t.mu.Unlock()
	for _, entry := range transitions {
		if t.logger == nil {
			continue
		}
		func() {
			defer func() { _ = recover() }()
			state := entry.state
			level, message := slog.LevelInfo, "ethguard subscription lifecycle"
			if entry.phase == "failed" {
				level = slog.LevelWarn
			} else if entry.phase == "" {
				level, message = slog.LevelWarn, "ethguard subscription stalled"
				if state.Stall.Stage == "" {
					level, message = slog.LevelInfo, "ethguard subscription progress recovered"
				}
			}
			ctx := t.owner
			if ctx == nil {
				ctx = context.Background()
			}
			t.logger.LogAttrs(ctx, level, message, slog.String("subscription", state.ID), slog.String("method", state.Method), slog.String("phase", entry.phase), slog.String("stage", state.Stall.Stage), slog.String("detail", state.Stall.Detail), slog.Int("support", state.Support), slog.Int("required", state.Required), slog.Any("core_error", state.CoreErr), slog.Any("adapter_error", state.AdapterErr))
		}()
	}
}

// Progress is a small observation of work already performed by a subscription.
// It carries no payload, source response, or retained audit. The injected
// observer only updates memory and must not call users, perform I/O, or reenter
// the subscription. It may be invoked while the owner serializes its state.
type Progress struct {
	Stage    string
	At       time.Time
	Block    AnchorNode
	Version  uint64
	Support  int
	Required int
	Basis    int
	Error    error
}

type progressObserver struct {
	id     string
	record func(Progress)
}

type progressContextKey struct{}

// WithProgress attaches an internal observer to setup. The stream retains only
// this small observer, never the construction context's cancellation lifetime.
func WithProgress(ctx context.Context, id string, record func(Progress)) context.Context {
	return context.WithValue(ctx, progressContextKey{}, progressObserver{id, record})
}

func observerFrom(ctx context.Context) progressObserver {
	observer, _ := ctx.Value(progressContextKey{}).(progressObserver)
	return observer
}

func (o progressObserver) report(p Progress) {
	if o.record != nil {
		if p.At.IsZero() {
			p.At = time.Now()
		}
		o.record(p)
	}
}

// ID identifies this logical stream in its owner's status snapshot.
func (s *HeadSubscription) ID() string { return s.progress.id }

func (s *contentSubscription[E]) ID() string { return s.progress.id }

// The observation seam retains only a cause. Ownership-bearing audit wrappers
// continue to belong exclusively to Next and must not survive through this field.
func stableTerminalCause(err error) error {
	out, _ := stripTerminalOwnership(err)
	return out
}

func stripTerminalOwnership(err error) (error, bool) {
	switch e := err.(type) { //nolint:errorlint // Rewrite each node recursively; errors.As would discard joined sibling causes.
	case *TerminalError:
		return stableTerminalCause(e.Cause), true
	case *TransferError:
		return stableTerminalCause(e.Cause), true
	case *contentTerminalError:
		return stableTerminalCause(e.Cause), true
	case *LogsTerminalError:
		return stableTerminalCause(e.Cause), true
	case *ReceiptsTerminalError:
		return stableTerminalCause(e.Cause), true
	case interface{ Unwrap() []error }:
		original := e.Unwrap()
		cleaned := make([]error, len(original))
		changed := false
		for i, child := range original {
			var c bool
			cleaned[i], c = stripTerminalOwnership(child)
			changed = changed || c
		}
		if changed {
			return errors.Join(cleaned...), true
		}
	case interface{ Unwrap() error }:
		child, changed := stripTerminalOwnership(e.Unwrap())
		if changed {
			return fmt.Errorf("%s: %w", err.Error(), child), true
		}
	}
	return err, false
}
