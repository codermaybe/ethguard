package subscription

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"
	"unsafe"

	"github.com/codermaybe/ethguard/ethapi"
	objectreceipt "github.com/codermaybe/ethguard/internal/ethobject/receipt"
	"github.com/codermaybe/ethguard/internal/protocol"
	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/rpc"
)

// ReceiptsSubscriptionPolicy independently bounds Head topology and receipt
// content. Zero durations disable deadlines; zero RetryDelay disables retries.
// The response bound reserves decode workspace before each supplier starts.
type ReceiptsSubscriptionPolicy struct {
	Head                                        HeadSubscriptionPolicy
	MemoryBytes, MaxResponseBytes               uint64
	MaxConcurrentRequests                       int
	RequestTimeout, RecoveryTimeout, RetryDelay time.Duration
	MaxRecoveryAttempts                         uint64
}

// DefaultReceiptsSubscriptionPolicy additionally covers retained raw candidates,
// transactions and 20 complete typed winners.
// Larger payloads or source sets may require an explicit native policy.
func DefaultReceiptsSubscriptionPolicy() ReceiptsSubscriptionPolicy {
	return ReceiptsSubscriptionPolicy{Head: DefaultHeadSubscriptionPolicy(), MemoryBytes: 256 << 20, MaxResponseBytes: 1 << 20, MaxConcurrentRequests: 2, RequestTimeout: 10 * time.Second, RecoveryTimeout: 2 * time.Minute, RetryDelay: 250 * time.Millisecond}
}

type ReceiptsProofKind uint8

const (
	ReceiptsTransactionsExcluded ReceiptsProofKind = iota
	ReceiptsEmptyBlock
	ReceiptsBlockCommitment
)

// ReceiptSupport describes the official values declared by distinct members
// in one attempt. It does not claim chain execution or fork-rule validation.
type ReceiptSupport struct {
	Status          rpc.Status
	Basis, Required int
	Attempt         uint64
	Representative  ObjectSupplier
	Suppliers       []ObjectSupplier
}

type ReceiptsDelivery struct {
	Node           AnchorNode
	Receipts       []ethapi.Receipt
	BlockSupplier  ObjectSupplier
	ReceiptSupport ReceiptSupport
	Proof          ReceiptsProofKind
}

type ReceiptsPathDelta struct {
	BaseVersion, NewVersion uint64
	CommonAncestor          AnchorNode
	Retracted               []AnchorNode
	Appended                []ReceiptsDelivery
	PreBirthProof           []AnchorNode
	Reason                  PathChangeReason
}

type ReceiptsEvent struct {
	Path         ReceiptsPathDelta
	Evaluation   EvaluationSnapshot
	Audit        AuditRange
	ContentAudit []ContentAudit
}

type ReceiptsTerminalError struct {
	Cause        error
	CommittedTip AnchorNode
	PathVersion  uint64
	Audit        AuditRange
	ContentAudit []ContentAudit
}

func (e *ReceiptsTerminalError) Error() string {
	return fmt.Sprintf("receipts subscription terminated: %v", e.Cause)
}

func (e *ReceiptsTerminalError) Unwrap() error { return e.Cause }

// ReceiptsSubscription follows its private Head's complete path from birth.
// It commits only complete content deltas; Next transfers caller ownership,
// and Close aborts unread delivery and joins all actual work.
type ReceiptsSubscription struct {
	*contentSubscription[ReceiptsEvent]
	policy   ReceiptsSubscriptionPolicy
	filter   receiptsFilter
	rule     adjudication.Corroboration
	resolver adjudication.CanonicalOutcomeResolver
}

func validateReceiptsPolicy(p ReceiptsSubscriptionPolicy) error {
	if err := validateHeadPolicy(p.Head); err != nil {
		return err
	}
	if p.MemoryBytes == 0 || p.MaxResponseBytes == 0 || p.MaxResponseBytes > (^uint64(0)-subscriptionWorkFixedBytes)/subscriptionWorkMultiplier || p.MaxConcurrentRequests <= 0 {
		return fmt.Errorf("%w: positive receipts memory, response bound and concurrency required", rpc.ErrInvalidRequest)
	}
	if p.RequestTimeout < 0 || p.RecoveryTimeout < 0 || p.RetryDelay < 0 {
		return fmt.Errorf("%w: negative receipts duration", rpc.ErrInvalidRequest)
	}
	return nil
}

// NewReceipts freezes the filter and validates its policy before obtaining sources.
func NewReceipts(owner, setup context.Context, load func() ([]Source, error), q *ethapi.TransactionReceiptsQuery, p ReceiptsSubscriptionPolicy, mode rpc.CorroborationMode, resources Resources) (*ReceiptsSubscription, error) {
	return NewReceiptsObserved(owner, setup, load, q, p, mode, resources, nil)
}

func NewReceiptsObserved(owner, setup context.Context, load func() ([]Source, error), q *ethapi.TransactionReceiptsQuery, p ReceiptsSubscriptionPolicy, mode rpc.CorroborationMode, resources Resources, observation *MemoryObservationOptions) (*ReceiptsSubscription, error) {
	var releaseInput func()
	if resources != nil {
		var err error
		releaseInput, err = resources.PrepareInput(owner, setup, q)
		if err != nil {
			return nil, err
		}
	}
	filter, err := func() (receiptsFilter, error) {
		if releaseInput != nil {
			defer releaseInput()
		}
		return compileReceiptsFilter(q)
	}()
	if err != nil {
		return nil, err
	}
	if err := validateReceiptsPolicy(p); err != nil {
		return nil, err
	}
	sources, err := snapshotSources(load, mode)
	if err != nil {
		return nil, err
	}
	resolver := adjudication.CanonicalStrict(adjudication.RuleCompareMethodSpecific)
	shared, err := newContentSubscriptionObserved[ReceiptsEvent](owner, setup, sources, p.Head, p.MemoryBytes, p.MaxConcurrentRequests, uint64(unsafe.Sizeof(ReceiptsSubscription{}))+uint64(len(filter))*192, mode, p.MaxResponseBytes, resources, func() { filter = nil; sources = nil }, observation)
	if err != nil {
		return nil, err
	}
	basis := shared.Basis()
	rule := adjudication.Corroboration{Mode: rpc.CorroborationMajority, Floor: basis.Quorum}
	if basis.Tier == Forwarded {
		rule = adjudication.Corroboration{Mode: rpc.CorroborationForwarded}
	}
	s := &ReceiptsSubscription{contentSubscription: shared, policy: p, filter: filter, rule: rule, resolver: resolver}
	go s.run()
	return s, nil
}

func (s *ReceiptsSubscription) Next(ctx context.Context) (ReceiptsEvent, error) {
	event, _, err := s.nextTyped(ctx, nil)
	return event, err
}

// NextWithBudget reserves the receiving owner's complete event before source
// accounting is released. Keep release until discarding or externally delivering
// the event/error. Reserve must not block or synchronously call Close. A reserve
// failure leaves the content event and its audit in the native FIFO for retry.
func (s *ReceiptsSubscription) NextWithBudget(ctx context.Context, destination MemoryBudget) (ReceiptsEvent, func(), error) {
	if destination == nil {
		return ReceiptsEvent{}, nil, fmt.Errorf("subscription: missing destination budget")
	}
	return s.nextTyped(ctx, destination)
}

func (s *ReceiptsSubscription) nextTyped(ctx context.Context, destination MemoryBudget) (ReceiptsEvent, func(), error) {
	event, audit, release, err := s.nextWithBudget(ctx, destination)
	if err != nil {
		var terminal *contentTerminalError
		if errors.As(err, &terminal) {
			return ReceiptsEvent{}, release, &ReceiptsTerminalError{Cause: terminal.Cause, CommittedTip: terminal.CommittedTip, PathVersion: terminal.PathVersion, Audit: terminal.Audit, ContentAudit: terminal.ContentAudit}
		}
		return ReceiptsEvent{}, release, err
	}
	event.ContentAudit = audit
	return event, release, nil
}

func (s *ReceiptsSubscription) run() {
	defer func() { s.joinWork(); s.filter = nil; s.budget.retire(); close(s.done) }()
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
			s.finish(errors.New("ethguard: missing receipts Head delta"), e.Audit, nil, releases)
			return
		}
		d := e.Delta
		reservation, reserveErr := s.reserveContent(s.life, s.life, uint64(len(d.Appended))*uint64(unsafe.Sizeof(ReceiptsDelivery{}))+256)
		if reserveErr != nil {
			s.finish(reserveErr, e.Audit, nil, releases)
			return
		}
		releases = append(releases, reservation)
		var out ReceiptsEvent
		var pure PreparedRound
		if s.rounds != nil {
			pure = s.rounds.resolve
		}
		err = s.pureContent(pure, func() error {
			out = ReceiptsEvent{Path: ReceiptsPathDelta{BaseVersion: d.BaseVersion, NewVersion: d.NewVersion, CommonAncestor: d.CommonAncestor, Retracted: d.Retracted, PreBirthProof: d.PreBirthProof, Reason: d.Reason, Appended: make([]ReceiptsDelivery, 0, len(d.Appended))}, Evaluation: e.Evaluation, Audit: e.Audit}
			return nil
		})
		if err != nil {
			s.finish(err, e.Audit, nil, releases)
			return
		}
		for _, entry := range d.Appended {
			value, ok := entry.HeaderValue.(*ethapi.Header)
			if !ok {
				err = errors.New("ethguard: missing receipts header")
				break
			}
			head, ownership, decodeErr := s.decodeHeader(value)
			if decodeErr != nil {
				err = decodeErr
				break
			}
			delivery, holds, fetchErr := s.fetchBlock(head, ownership, entry.Node)
			ownership.drop()
			releases = append(releases, holds...)
			if fetchErr != nil {
				err = fetchErr
				break
			}
			out.Path.Appended = append(out.Path.Appended, delivery)
		}
		if err != nil {
			s.finish(err, out.Audit, nil, releases)
			return
		}
		tip := out.Path.CommonAncestor
		if n := len(out.Path.Appended); n != 0 {
			tip = out.Path.Appended[n-1].Node
		}
		if err = s.publish(out, out.Path.BaseVersion, out.Path.NewVersion, tip, uint64(cap(out.Path.Appended))*uint64(unsafe.Sizeof(ReceiptsDelivery{})), releases); err != nil {
			s.finish(err, out.Audit, nil, releases)
			return
		}
	}
}

func (s *ReceiptsSubscription) fetchBlock(head *protocol.Header, headerHold *contentOwnership, node AnchorNode) (ReceiptsDelivery, []func(), error) {
	ctx, cancel := context.WithCancel(s.life)
	if s.policy.RecoveryTimeout > 0 {
		cancel()
		ctx, cancel = context.WithTimeout(s.life, s.policy.RecoveryTimeout)
	}
	defer cancel()
	txs, supplier, txHold, err := s.fetchTransactions(ctx, head, headerHold, node)
	if err != nil {
		return ReceiptsDelivery{}, nil, err
	}
	var indices []int
	var inputHold *contentOwnership
	if s.rounds != nil {
		var indexHold func()
		indices, indexHold, err = s.prepareReceiptSelection(ctx, head, txs)
		if err != nil {
			txHold.drop()
			return ReceiptsDelivery{}, nil, err
		}
		inputHold = &contentOwnership{refs: 1, release: func() { txHold.drop(); indexHold() }}
	} else {
		bytes, overflow := observedProduct(uint64(len(txs)), 2*uint64(unsafe.Sizeof(int(0))))
		selection := s.observation.active(bytes, overflow, overflow)
		indices = s.filter.indices(txs)
		inputHold = &contentOwnership{refs: 1, release: func() { txHold.drop(); releaseObservation(selection) }}
	}
	defer inputHold.drop()
	delivery := ReceiptsDelivery{Node: node, Receipts: make([]ethapi.Receipt, 0), BlockSupplier: supplier, Proof: ReceiptsTransactionsExcluded}
	if len(txs) == 0 {
		if s.rounds == nil {
			if _, err := objectreceipt.VerifyBlockCommitment(head, txs, json.RawMessage(`[]`)); err != nil {
				return ReceiptsDelivery{}, nil, err
			}
		}
		delivery.Proof = ReceiptsEmptyBlock
		return delivery, nil, nil
	}
	if len(indices) == 0 {
		return delivery, nil, nil
	}
	values, support, hold, err := s.fetchReceipts(ctx, head, headerHold, txs, inputHold, indices, node)
	if err != nil {
		return ReceiptsDelivery{}, nil, err
	}
	delivery.Receipts, delivery.ReceiptSupport, delivery.Proof = values, support, ReceiptsBlockCommitment
	return delivery, []func(){hold}, nil
}
