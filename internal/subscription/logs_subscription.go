package subscription

import (
	"context"
	"errors"
	"fmt"
	"time"
	"unsafe"

	"github.com/codermaybe/ethguard/ethapi"
	"github.com/codermaybe/ethguard/rpc"
)

// LogsSubscriptionPolicy separates Head topology memory from log content
// memory. Both limits and content concurrency/response limits must be positive.
// MaxResponseBytes is an application admission limit; transport still owns its
// independent wire-body limit. Each active content supplier reserves a bounded
// decode workspace before its calls. Zero durations disable their deadlines;
// RetryDelay zero disables retries, MaxRecoveryAttempts zero disables its cap.
// A single request slot with no timeout can wait indefinitely for that source.
type LogsSubscriptionPolicy struct {
	Head                                        HeadSubscriptionPolicy
	MemoryBytes, MaxResponseBytes               uint64
	MaxConcurrentRequests                       int
	RequestTimeout, RecoveryTimeout, RetryDelay time.Duration
	MaxRecoveryAttempts                         uint64
}

// DefaultLogsSubscriptionPolicy covers two concurrent processing workspaces
// and retained content for a 20-block atomic path change. The logical allowance
// is not preallocated heap memory; exceeding it fails closed.
func DefaultLogsSubscriptionPolicy() LogsSubscriptionPolicy {
	return LogsSubscriptionPolicy{Head: DefaultHeadSubscriptionPolicy(), MemoryBytes: 128 << 20, MaxResponseBytes: 1 << 20, MaxConcurrentRequests: 2, RequestTimeout: 10 * time.Second, RecoveryTimeout: 2 * time.Minute, RetryDelay: 250 * time.Millisecond}
}

type LogsProofKind uint8

const (
	LogsFilterExcluded LogsProofKind = iota
	LogsBloomExcluded
	LogsBlockCommitment
)

type LogsDelivery struct {
	Node AnchorNode
	Logs []ethapi.Log
	// ObjectSupplier is zero when the filter or committed header bloom proves
	// the empty result without fetching block content.
	ObjectSupplier ObjectSupplier
	Proof          LogsProofKind
}

type LogsPathDelta struct {
	BaseVersion, NewVersion uint64
	CommonAncestor          AnchorNode
	// Retracted removes every previously delivered log for each listed block.
	Retracted     []AnchorNode
	Appended      []LogsDelivery
	PreBirthProof []AnchorNode
	Reason        PathChangeReason
}

type LogsEvent struct {
	Path         LogsPathDelta
	Evaluation   EvaluationSnapshot
	Audit        AuditRange
	ContentAudit []ContentAudit
}

type LogsTerminalError struct {
	Cause        error
	CommittedTip AnchorNode
	PathVersion  uint64
	// Audit contains the consumed Head delta or Head producer terminal that
	// could not become a complete Logs event.
	Audit        AuditRange
	ContentAudit []ContentAudit
}

func (e *LogsTerminalError) Error() string {
	return fmt.Sprintf("logs subscription terminated: %v", e.Cause)
}

func (e *LogsTerminalError) Unwrap() error { return e.Cause }

type LogsSubscription struct {
	*contentSubscription[LogsEvent]
	policy LogsSubscriptionPolicy
	filter logsFilter
}

// NewLogs freezes the filter and validates its policy before obtaining sources.
func NewLogs(owner, setup context.Context, load func() ([]Source, error), q ethapi.FilterQuery, p LogsSubscriptionPolicy, mode rpc.CorroborationMode, resources Resources) (*LogsSubscription, error) {
	return NewLogsObserved(owner, setup, load, q, p, mode, resources, nil)
}

func NewLogsObserved(owner, setup context.Context, load func() ([]Source, error), q ethapi.FilterQuery, p LogsSubscriptionPolicy, mode rpc.CorroborationMode, resources Resources, observation *MemoryObservationOptions) (*LogsSubscription, error) {
	var releaseInput func()
	if resources != nil {
		var err error
		releaseInput, err = resources.PrepareInput(owner, setup, q)
		if err != nil {
			return nil, err
		}
	}
	filter, err := func() (logsFilter, error) {
		if releaseInput != nil {
			defer releaseInput()
		}
		return compileLogsFilter(q)
	}()
	if err != nil {
		return nil, err
	}
	if err := validateLogsPolicy(p); err != nil {
		return nil, err
	}
	sources, err := snapshotSources(load, mode)
	if err != nil {
		return nil, err
	}
	shared, err := newContentSubscriptionObserved[LogsEvent](owner, setup, sources, p.Head, p.MemoryBytes, p.MaxConcurrentRequests, uint64(unsafe.Sizeof(LogsSubscription{}))+logsFilterBytes(filter), mode, p.MaxResponseBytes, resources, func() { filter = logsFilter{}; sources = nil }, observation)
	if err != nil {
		return nil, err
	}
	s := &LogsSubscription{contentSubscription: shared, policy: p, filter: filter}
	go s.run()
	return s, nil
}

// Basis describes the companion Head path; log content is hash-bound proof.
func (s *LogsSubscription) Next(ctx context.Context) (LogsEvent, error) {
	event, _, err := s.nextTyped(ctx, nil)
	return event, err
}

// NextWithBudget reserves the receiving owner's complete event before source
// accounting is released. Keep release until discarding or externally delivering
// the event/error. Reserve must not block or synchronously call Close. A reserve
// failure leaves the content event and its audit in the native FIFO for retry.
func (s *LogsSubscription) NextWithBudget(ctx context.Context, destination MemoryBudget) (LogsEvent, func(), error) {
	if destination == nil {
		return LogsEvent{}, nil, fmt.Errorf("subscription: missing destination budget")
	}
	return s.nextTyped(ctx, destination)
}

func (s *LogsSubscription) nextTyped(ctx context.Context, destination MemoryBudget) (LogsEvent, func(), error) {
	event, audit, release, err := s.nextWithBudget(ctx, destination)
	if err != nil {
		var terminal *contentTerminalError
		if errors.As(err, &terminal) {
			return LogsEvent{}, release, &LogsTerminalError{Cause: terminal.Cause, CommittedTip: terminal.CommittedTip, PathVersion: terminal.PathVersion, Audit: terminal.Audit, ContentAudit: terminal.ContentAudit}
		}
		return LogsEvent{}, release, err
	}
	event.ContentAudit = audit
	return event, release, nil
}

func (s *LogsSubscription) publish(event LogsEvent, releases []func()) error {
	tip := event.Path.CommonAncestor
	if n := len(event.Path.Appended); n != 0 {
		tip = event.Path.Appended[n-1].Node
	}
	return s.contentSubscription.publish(event, event.Path.BaseVersion, event.Path.NewVersion, tip, uint64(cap(event.Path.Appended))*uint64(unsafe.Sizeof(LogsDelivery{})), releases)
}

func validateLogsPolicy(p LogsSubscriptionPolicy) error {
	if err := validateHeadPolicy(p.Head); err != nil {
		return err
	}
	if p.MemoryBytes == 0 || p.MaxResponseBytes == 0 || p.MaxResponseBytes > (^uint64(0)-subscriptionWorkFixedBytes)/subscriptionWorkMultiplier || p.MaxConcurrentRequests <= 0 {
		return fmt.Errorf("%w: positive logs memory, response bound and concurrency required", rpc.ErrInvalidRequest)
	}
	if p.RequestTimeout < 0 || p.RecoveryTimeout < 0 || p.RetryDelay < 0 {
		return fmt.Errorf("%w: negative logs duration", rpc.ErrInvalidRequest)
	}
	return nil
}

func (s *LogsSubscription) run() {
	defer func() { s.joinWork(); s.filter = logsFilter{}; s.budget.retire(); close(s.done) }()
	for {
		e, hold, err := s.head.queue.NextWithBudget(s.life, s.headTransferBudget())
		if err != nil {
			if s.life.Err() != nil && s.pendingResource() == nil && !committedResource(err) {
				if hold != nil {
					hold()
				}
				s.abort()
				return
			}
			var audit AuditRange
			var terminal *TerminalError
			if errors.As(err, &terminal) {
				audit = terminal.Audit
			}
			var transfer *TransferError
			if errors.As(err, &transfer) {
				audit = transfer.Audit
			}
			s.finish(err, audit, nil, []func(){hold})
			return
		}
		releases := []func(){hold}
		if e.Delta == nil {
			s.finish(fmt.Errorf("ethguard: missing logs Head delta"), e.Audit, nil, releases)
			return
		}
		d := e.Delta
		deltaHold, reserveErr := s.reserveContent(s.life, s.life, uint64(len(d.Appended))*uint64(unsafe.Sizeof(LogsDelivery{}))+256)
		if reserveErr != nil {
			s.finish(reserveErr, e.Audit, nil, releases)
			return
		}
		releases = append(releases, deltaHold)
		var out LogsEvent
		var pure PreparedRound
		if s.rounds != nil {
			pure = s.rounds.resolve
		}
		err = s.pureContent(pure, func() error {
			out = LogsEvent{Path: LogsPathDelta{BaseVersion: d.BaseVersion, NewVersion: d.NewVersion, CommonAncestor: d.CommonAncestor, Retracted: d.Retracted, PreBirthProof: d.PreBirthProof, Reason: d.Reason, Appended: make([]LogsDelivery, 0, len(d.Appended))}, Evaluation: e.Evaluation, Audit: e.Audit}
			return nil
		})
		if err != nil {
			s.finish(err, e.Audit, nil, releases)
			return
		}
		for _, entry := range d.Appended {
			value, ok := entry.HeaderValue.(*ethapi.Header)
			if !ok {
				err = fmt.Errorf("ethguard: missing logs header")
				break
			}
			head, headerOwnership, decodeErr := s.decodeHeader(value)
			if decodeErr != nil {
				err = decodeErr
				break
			}
			delivery := LogsDelivery{Node: entry.Node, Logs: make([]ethapi.Log, 0), Proof: LogsFilterExcluded}
			fetch := false
			err = s.pureContent(pure, func() error {
				if s.filter.includes(entry.Node) {
					delivery.Proof = LogsBloomExcluded
					fetch = s.filter.mayMatch(head.Bloom)
				}
				return nil
			})
			if err != nil {
				headerOwnership.drop()
				break
			}
			if fetch {
				var held []func()
				delivery.Logs, delivery.ObjectSupplier, held, err = s.fetchBlock(head, headerOwnership, entry.Node)
				delivery.Proof = LogsBlockCommitment
				releases = append(releases, held...)
				if err != nil {
					headerOwnership.drop()
					break
				}
			}
			headerOwnership.drop()
			out.Path.Appended = append(out.Path.Appended, delivery)
		}
		if err != nil {
			s.finish(err, out.Audit, out.ContentAudit, releases)
			return
		}
		if err = s.publish(out, releases); err != nil {
			s.finish(err, out.Audit, out.ContentAudit, releases)
			return
		}
	}
}
