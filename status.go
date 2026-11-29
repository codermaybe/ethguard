package ethguard

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"time"

	sub "github.com/codermaybe/ethguard/internal/subscription"
	"github.com/codermaybe/ethguard/observe"
	"github.com/codermaybe/ethguard/rpc"
)

const statusHistoryLimit = 32
const statusTextLimit = 512
const subscriptionWarningFloor = 30 * time.Second

// StatusReport is a memory-only observation. Its slices belong to the caller.
// Mode describes the configured rule, not the evidence of a previous call.
type StatusReport struct {
	At            time.Time
	Mode          rpc.CorroborationMode
	Closed        bool
	Sources       []SourceStatus
	Subscriptions []SubscriptionStatus
}

// SourceStatus reuses existing health counters without retaining error chains.
// Health.LastError is nil; LastError contains the bounded diagnostic text.
type SourceStatus struct {
	Source    rpc.SourceRef
	State     string
	Health    observe.HealthSnapshot
	LastError string
}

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

// Status reads cached health and stream progress. It never dials, probes,
// reconnects, or reads any payload from a subscription.
func (c *Client) Status() StatusReport {
	if c == nil {
		return StatusReport{At: time.Now(), Closed: true}
	}
	report := StatusReport{At: time.Now(), Mode: c.Mode(), Closed: c.closed.Load()}
	if c.pool != nil {
		for _, source := range c.Sources() {
			health := source.Health
			lastError := statusError(health.LastError).Message
			health.LastError = nil
			state := "idle"
			if health.Successes != 0 || health.Failures != 0 {
				state = "observed"
				if health.LastFailure.After(health.LastSuccess) {
					state = "degraded"
				}
			}
			report.Sources = append(report.Sources, SourceStatus{Source: source.Source, State: state, Health: health, LastError: lastError})
		}
	}
	c.statusMu.Lock()
	for _, record := range c.statusRecords {
		value := record.status
		value.Stall = subscriptionStall(record, report.At)
		report.Subscriptions = append(report.Subscriptions, value)
	}
	c.statusMu.Unlock()
	sort.Slice(report.Subscriptions, func(i, j int) bool { return report.Subscriptions[i].ID < report.Subscriptions[j].ID })
	return report
}

func (c *Client) startSubscriptionStatus(ctx context.Context, method string) (context.Context, *SubscriptionDelivery) {
	now := time.Now()
	c.statusMu.Lock()
	if c.statusRecords == nil {
		c.statusRecords = make(map[string]*subscriptionRecord)
	}
	c.statusSequence++
	id := fmt.Sprintf("subscription/%d", c.statusSequence)
	r := &subscriptionRecord{status: SubscriptionStatus{ID: id, Method: method, Phase: "starting", CreatedAt: now}}
	progress, _ := ctx.Value(subscriptionDeliveryContextKey{}).(*SubscriptionDelivery)
	if progress == nil || progress.client != c || progress.id != "" {
		progress = &SubscriptionDelivery{client: c}
	} else {
		r.status.Adapter = true
	}
	progress.id = id
	c.statusRecords[id] = r
	if c.statusDone == nil && c.lifeCtx != nil && !c.closed.Load() {
		c.statusDone = make(chan struct{})
		c.statusStop = make(chan struct{})
		c.statusWake = make(chan struct{}, 1)
		go c.runSubscriptionStatus(c.statusDone)
	}
	c.queueSubscriptionLifecycleLocked(r, "starting")
	c.statusMu.Unlock()
	return sub.WithProgress(ctx, id, func(event sub.Progress) { c.recordSubscriptionProgress(id, event) }), progress
}

func (c *Client) recordSubscriptionProgress(id string, event sub.Progress) {
	cause := statusError(event.Error)
	c.statusMu.Lock()
	defer c.statusMu.Unlock()
	r := c.statusRecords[id]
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
			c.queueSubscriptionLifecycleLocked(r, "active")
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
		c.finishSubscriptionStatusLocked(r, event.At)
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
		c.finishSubscriptionStatusLocked(r, event.At)
	}
}

// SubscriptionDelivery is a bounded observation handle for an existing native
// stream. It cannot alter execution, membership, or the native evidence.
type SubscriptionDelivery struct {
	client *Client
	id     string
}

type subscriptionDeliveryContextKey struct{}

// TrackSubscriptionDelivery prepares observation for one adapter subscription.
// Pass the returned context to exactly one native Subscribe call. Registration
// occurs before setup so native termination cannot archive the logical stream
// before its adapter has finished delivery. Stop completes failed setup too.
func (c *Client) TrackSubscriptionDelivery(ctx context.Context) (context.Context, *SubscriptionDelivery) {
	progress := &SubscriptionDelivery{client: c}
	return context.WithValue(ctx, subscriptionDeliveryContextKey{}, progress), progress
}

// Pending adds channel values before they enter the sender's queue.
func (d *SubscriptionDelivery) Pending(count int) {
	if d == nil || d.client == nil || count <= 0 {
		return
	}
	c := d.client
	c.statusMu.Lock()
	defer c.statusMu.Unlock()
	if r := c.statusRecords[d.id]; r != nil && !r.adapterEnded {
		if r.status.PendingDelivery == 0 {
			r.deliverySince = time.Now()
		}
		r.status.PendingDelivery += uint64(count)
	}
}

// Delivered records one successful channel send, not host processing.
func (d *SubscriptionDelivery) Delivered() {
	if d == nil || d.client == nil {
		return
	}
	c := d.client
	c.statusMu.Lock()
	defer c.statusMu.Unlock()
	if r := c.statusRecords[d.id]; r != nil && !r.adapterEnded {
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
func (d *SubscriptionDelivery) Stop(coreErr, adapterErr error) {
	if d == nil || d.client == nil {
		return
	}
	core, adapter := statusError(coreErr), statusError(adapterErr)
	c := d.client
	c.statusMu.Lock()
	defer c.statusMu.Unlock()
	if r := c.statusRecords[d.id]; r != nil && !r.adapterEnded {
		r.adapterEnded = true
		if r.status.CoreErr.Code == "" {
			r.status.CoreErr = core
		}
		r.status.AdapterErr = adapter
		c.finishSubscriptionStatusLocked(r, time.Now())
	}
}

// StopCore completes a failed native setup before an owner was constructed.
func (d *SubscriptionDelivery) StopCore(err error) {
	if d == nil || d.client == nil {
		return
	}
	d.client.recordSubscriptionProgress(d.id, sub.Progress{Stage: "setup_terminal", At: time.Now(), Error: err})
}

func (c *Client) finishSubscriptionStatusLocked(r *subscriptionRecord, now time.Time) {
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
		c.queueSubscriptionLifecycleLocked(r, r.status.Phase)
		r.archived = true
		c.statusHistory = append(c.statusHistory, r.status.ID)
		if len(c.statusHistory) > statusHistoryLimit {
			delete(c.statusRecords, c.statusHistory[0])
			c.statusHistory = c.statusHistory[1:]
		}
	}
}

func statusError(err error) (out ErrorSummary) {
	if err == nil {
		return out
	}
	out.Code = "error"
	defer func() {
		if recover() != nil {
			out.Message = "error text unavailable"
		}
	}()
	switch {
	case errors.Is(err, ErrReorgDetected):
		out.Code = "reorg"
	case errors.Is(err, ErrHeadMemoryBudget):
		out.Code = "memory_budget"
	case errors.Is(err, ErrPoolClosed):
		out.Code = "pool_closed"
	case errors.Is(err, context.Canceled):
		out.Code = "canceled"
	case errors.Is(err, context.DeadlineExceeded):
		out.Code = "deadline"
	case errors.Is(err, ErrHeadRecoveryExhausted):
		out.Code = "recovery_exhausted"
	}
	message := err.Error()
	if len(message) > statusTextLimit {
		message = message[:statusTextLimit]
	}
	out.Message = strings.Clone(message)
	return out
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

func (c *Client) runSubscriptionStatus(done chan struct{}) {
	defer close(done)
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-c.statusStop:
			c.flushSubscriptionStatus(time.Now())
			return
		case <-c.statusWake:
			c.flushSubscriptionStatus(time.Now())
		case now := <-ticker.C:
			c.flushSubscriptionStatus(now)
		}
	}
}

// A fixed three-entry mailbox per record covers creation, first progress and
// termination. Source/producer locks never invoke a host logger. A slow logger
// does not create per-event goroutines or an unbounded event queue.
func (c *Client) queueSubscriptionLifecycleLocked(r *subscriptionRecord, phase string) {
	if r.lifecycleCount < len(r.lifecycle) {
		r.lifecycle[r.lifecycleCount] = phase
		r.lifecycleCount++
	}
	select {
	case c.statusWake <- struct{}{}:
	default:
	}
}

func (c *Client) flushSubscriptionStatus(now time.Time) {
	type transition struct {
		state SubscriptionStatus
		phase string
	}
	var transitions []transition
	c.statusMu.Lock()
	for _, r := range c.statusRecords {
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
	c.statusMu.Unlock()
	for _, entry := range transitions {
		if c.logger == nil {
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
			ctx := c.lifeCtx
			if ctx == nil {
				ctx = context.Background()
			}
			c.logger.LogAttrs(ctx, level, message, slog.String("subscription", state.ID), slog.String("method", state.Method), slog.String("phase", entry.phase), slog.String("stage", state.Stall.Stage), slog.String("detail", state.Stall.Detail), slog.Int("support", state.Support), slog.Int("required", state.Required), slog.Any("core_error", state.CoreErr), slog.Any("adapter_error", state.AdapterErr))
		}()
	}
}
