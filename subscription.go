package ethguard

import (
	"context"

	"github.com/codermaybe/ethguard/ethapi"
	sub "github.com/codermaybe/ethguard/internal/subscription"
)

// SubscriptionMemoryBudget admits ownership transferred by NextWithBudget.
// Reserve must be nonblocking and must not synchronously Close the same stream.
// Its returned release must be idempotent.
type SubscriptionMemoryBudget = sub.MemoryBudget

// HeadSubscriptionPolicy has no implicit resource or business-time defaults.
// MemoryBytes, RetainedNodes and MaxConcurrentRequests must be positive.
// Zero durations disable that deadline/TTL; RetryDelay zero disables retries.
// MaxRecoveryAttempts zero disables the attempt limit (the memory limit remains).
type HeadSubscriptionPolicy = sub.HeadSubscriptionPolicy

type HeadCommittedSample = sub.HeadCommittedSample

// Estimate runs outside all core locks and sees only committed, same-hash
// observations. Initial is retained until a sample from at least two sources.
// The callback must return promptly and must not call this subscription's Close.
type HeadGatePolicy = sub.HeadGatePolicy

type AnchorNode = sub.AnchorNode

type HeadEvidenceTier = sub.EvidenceTier

type HeadPathWitness = sub.PathWitness

type HeadObjectSupplier = sub.ObjectSupplier

type HeadEvaluation = sub.EvaluationSnapshot

type HeadAuditRange = sub.AuditRange

type HeadAuditRecord = sub.AuditRecord

type HeadAuditKind = sub.AuditKind

type HeadAuditReason = sub.AuditReason

type HeadAcquisition = sub.Acquisition

type HeadEvidenceBasis = sub.EvidenceBasis

type HeadTerminalError = sub.TerminalError

type HeadPathChangeReason = sub.PathChangeReason

type HeadDelivery = sub.HeadDelivery

type HeadPathDelta = sub.HeadPathDelta

type HeadEvent = sub.HeadEvent

// HeadSubscription owns all work for one stream. Next transfers event ownership;
// active Close discards queued events and joins every network operation.
type HeadSubscription = sub.HeadSubscription

const (
	HeadPush                 = sub.Push
	HeadByHash               = sub.ByHash
	HeadTipChanged           = sub.TipChanged
	HeadTipInvalidated       = sub.TipInvalidated
	HeadEpochDisconnected    = sub.EpochDisconnected
	HeadInvalidObject        = sub.InvalidObject
	HeadRequestFailed        = sub.RequestFailed
	HeadEvaluationReplaced   = sub.EvaluationReplaced
	HeadWaitExpired          = sub.WaitExpired
	HeadObserved             = sub.ReasonObservation
	HeadReconnected          = sub.ReasonReconnect
	HeadDisconnected         = sub.ReasonDisconnected
	HeadTipExpired           = sub.ReasonTipExpired
	HeadInvalidPush          = sub.ReasonInvalidPush
	HeadNullObject           = sub.ReasonNullObject
	HeadMalformedObject      = sub.ReasonInvalidObject
	HeadWrongTarget          = sub.ReasonWrongTarget
	HeadRequestTimeout       = sub.ReasonRequestTimeout
	HeadRequestFailure       = sub.ReasonRequestFailure
	HeadTargetChanged        = sub.ReasonTargetChanged
	HeadGateExpired          = sub.ReasonGateExpired
	HeadNotificationLimit    = sub.ReasonNotificationLimit
	HeadMessageTooLarge      = sub.ReasonMessageTooLarge
	HeadSourceSetupFailure   = sub.ReasonSourceSetupFailure
	HeadCorroborated         = sub.Corroborated
	HeadSingleSourceSelected = sub.SingleSourceSelected
	HeadForwarded            = sub.Forwarded
	HeadInitialAnchor        = sub.InitialAnchor
	HeadContinuousAdvance    = sub.ContinuousAdvance
	HeadReorg                = sub.Reorg
	HeadPreBirthReorg        = sub.PreBirthReorg
)

var (
	ErrHeadMemoryBudget      = sub.ErrMemoryBudget
	ErrHeadRecoveryExhausted = sub.ErrRecoveryExhausted
	ErrHeadAuditTimeout      = sub.ErrAuditTimeout
	ErrHeadClosed            = sub.ErrClosed
	ErrHeadTerminalReturned  = sub.ErrNextAfterTerminal
)

type ContentReason = sub.ContentReason

type ContentRequestKind = sub.ContentRequestKind

// ContentAudit records one bounded completion; it retains no raw answer or
// provider error string. Request identity includes its block and attempt.
type ContentAudit = sub.ContentAudit

const (
	ContentRequestFailure    = sub.ContentRequestFailure
	ContentInvalid           = sub.ContentInvalid
	ContentRequestTimeout    = sub.ContentRequestTimeout
	ContentResponseTooLarge  = sub.ContentResponseTooLarge
	ContentStaleEpoch        = sub.ContentStaleEpoch
	ContentRequestCanceled   = sub.ContentRequestCanceled
	ContentRequestUnfinished = sub.ContentRequestUnfinished
	ContentVerified          = sub.ContentVerified
)

const (
	ContentLogProof     = sub.ContentLogProof
	ContentTransactions = sub.ContentTransactions
	ContentReceipts     = sub.ContentReceipts
)

// LogsSubscriptionPolicy separates Head topology memory from log content
// memory. Both limits and content concurrency/response limits must be positive.
// MaxResponseBytes is an application admission limit; transport still owns its
// independent wire-body limit. Each active content supplier reserves a bounded
// decode workspace before its calls. Zero durations disable their deadlines;
// RetryDelay zero disables retries, MaxRecoveryAttempts zero disables its cap.
// A single request slot with no timeout can wait indefinitely for that source.
type LogsSubscriptionPolicy = sub.LogsSubscriptionPolicy

type LogsProofKind = sub.LogsProofKind

type LogsDelivery = sub.LogsDelivery

type LogsPathDelta = sub.LogsPathDelta

type LogsEvent = sub.LogsEvent

type LogsTerminalError = sub.LogsTerminalError

type LogsSubscription = sub.LogsSubscription

const (
	LogsFilterExcluded  = sub.LogsFilterExcluded
	LogsBloomExcluded   = sub.LogsBloomExcluded
	LogsBlockCommitment = sub.LogsBlockCommitment
)

// ReceiptsSubscriptionPolicy independently bounds Head topology and receipt
// content. Zero durations disable deadlines; zero RetryDelay disables retries.
// The response bound reserves decode workspace before each supplier starts.
type ReceiptsSubscriptionPolicy = sub.ReceiptsSubscriptionPolicy

type ReceiptsProofKind = sub.ReceiptsProofKind

// ReceiptSupport describes the official values declared by distinct members
// in one attempt. It does not claim chain execution or fork-rule validation.
type ReceiptSupport = sub.ReceiptSupport

type ReceiptsDelivery = sub.ReceiptsDelivery

type ReceiptsPathDelta = sub.ReceiptsPathDelta

type ReceiptsEvent = sub.ReceiptsEvent

type ReceiptsTerminalError = sub.ReceiptsTerminalError

// ReceiptsSubscription follows its private Head's complete path from birth.
// It commits only complete content deltas; Next transfers caller ownership,
// and Close aborts unread delivery and joins all actual work.
type ReceiptsSubscription = sub.ReceiptsSubscription

const (
	ReceiptsTransactionsExcluded = sub.ReceiptsTransactionsExcluded
	ReceiptsEmptyBlock           = sub.ReceiptsEmptyBlock
	ReceiptsBlockCommitment      = sub.ReceiptsBlockCommitment
)

// DefaultHeadSubscriptionPolicy returns the bounded Head preset.
func DefaultHeadSubscriptionPolicy() HeadSubscriptionPolicy {
	return sub.DefaultHeadSubscriptionPolicy()
}

// DefaultLogsSubscriptionPolicy returns the bounded live-logs preset.
func DefaultLogsSubscriptionPolicy() LogsSubscriptionPolicy {
	return sub.DefaultLogsSubscriptionPolicy()
}

// DefaultReceiptsSubscriptionPolicy returns the bounded receipt preset.
func DefaultReceiptsSubscriptionPolicy() ReceiptsSubscriptionPolicy {
	return sub.DefaultReceiptsSubscriptionPolicy()
}

// SubscribeNewHead opens a typed stream of atomic path changes.
func (c *Client) SubscribeNewHead(ctx context.Context, policies ...HeadSubscriptionPolicy) (*HeadSubscription, error) {
	return c.impl.SubscribeNewHead(ctx, policies...)
}

// SubscribeFilterLogs follows the committed Head path from its birth anchor.
// Each Next result is a complete path delta, including zero-match blocks.
// Numeric/hash filters select that live path without replaying old history;
// crossing toBlock does not stop reorg tracking. latest is live, while safe,
// finalized, pending and unknown filter extensions are rejected locally.
func (c *Client) SubscribeFilterLogs(ctx context.Context, q ethapi.FilterQuery, policies ...LogsSubscriptionPolicy) (*LogsSubscription, error) {
	return c.impl.SubscribeFilterLogs(ctx, q, policies...)
}

// SubscribeTransactionReceipts follows the committed Head path from birth.
// nil, unset, and empty transaction hashes select all live receipts. A nonempty
// filter selects complete, proven block receipts locally; no older history is
// replayed. Each Next result atomically includes retractions and empty blocks.
func (c *Client) SubscribeTransactionReceipts(ctx context.Context, q *ethapi.TransactionReceiptsQuery, policies ...ReceiptsSubscriptionPolicy) (*ReceiptsSubscription, error) {
	return c.impl.SubscribeTransactionReceipts(ctx, q, policies...)
}
