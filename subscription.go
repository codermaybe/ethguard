package ethguard

import (
	"context"

	"github.com/codermaybe/ethguard/ethapi"
	"github.com/codermaybe/ethguard/internal/client"
)

// SubscriptionMemoryBudget admits ownership transferred by NextWithBudget.
// Reserve must be nonblocking and must not synchronously Close the same stream.
// Its returned release must be idempotent.
type SubscriptionMemoryBudget = client.SubscriptionMemoryBudget

// HeadSubscriptionPolicy has no implicit resource or business-time defaults.
// MemoryBytes, RetainedNodes and MaxConcurrentRequests must be positive.
// Zero durations disable that deadline/TTL; RetryDelay zero disables retries.
// MaxRecoveryAttempts zero disables the attempt limit (the memory limit remains).
type HeadSubscriptionPolicy = client.HeadSubscriptionPolicy

type HeadCommittedSample = client.HeadCommittedSample

// Estimate runs outside all core locks and sees only committed, same-hash
// observations. Initial is retained until a sample from at least two sources.
// The callback must return promptly and must not call this subscription's Close.
type HeadGatePolicy = client.HeadGatePolicy

type AnchorNode = client.AnchorNode

type HeadEvidenceTier = client.HeadEvidenceTier

type HeadPathWitness = client.HeadPathWitness

type HeadObjectSupplier = client.HeadObjectSupplier

type HeadEvaluation = client.HeadEvaluation

type HeadAuditRange = client.HeadAuditRange

type HeadAuditRecord = client.HeadAuditRecord

type HeadAuditKind = client.HeadAuditKind

type HeadAuditReason = client.HeadAuditReason

type HeadAcquisition = client.HeadAcquisition

type HeadEvidenceBasis = client.HeadEvidenceBasis

type HeadTerminalError = client.HeadTerminalError

type HeadPathChangeReason = client.HeadPathChangeReason

type HeadDelivery = client.HeadDelivery

type HeadPathDelta = client.HeadPathDelta

type HeadEvent = client.HeadEvent

// HeadSubscription owns all work for one stream. Next transfers event ownership;
// active Close discards queued events and joins every network operation.
type HeadSubscription = client.HeadSubscription

const (
	HeadPush                 = client.HeadPush
	HeadByHash               = client.HeadByHash
	HeadTipChanged           = client.HeadTipChanged
	HeadTipInvalidated       = client.HeadTipInvalidated
	HeadSessionDisconnected  = client.HeadSessionDisconnected
	HeadInvalidObject        = client.HeadInvalidObject
	HeadRequestFailed        = client.HeadRequestFailed
	HeadEvaluationReplaced   = client.HeadEvaluationReplaced
	HeadWaitExpired          = client.HeadWaitExpired
	HeadObserved             = client.HeadObserved
	HeadReconnected          = client.HeadReconnected
	HeadDisconnected         = client.HeadDisconnected
	HeadTipExpired           = client.HeadTipExpired
	HeadInvalidPush          = client.HeadInvalidPush
	HeadNullObject           = client.HeadNullObject
	HeadMalformedObject      = client.HeadMalformedObject
	HeadWrongTarget          = client.HeadWrongTarget
	HeadRequestTimeout       = client.HeadRequestTimeout
	HeadRequestFailure       = client.HeadRequestFailure
	HeadTargetChanged        = client.HeadTargetChanged
	HeadGateExpired          = client.HeadGateExpired
	HeadNotificationLimit    = client.HeadNotificationLimit
	HeadMessageTooLarge      = client.HeadMessageTooLarge
	HeadSourceSetupFailure   = client.HeadSourceSetupFailure
	HeadCorroborated         = client.HeadCorroborated
	HeadSingleSourceSelected = client.HeadSingleSourceSelected
	HeadForwarded            = client.HeadForwarded
	HeadInitialAnchor        = client.HeadInitialAnchor
	HeadContinuousAdvance    = client.HeadContinuousAdvance
	HeadReorg                = client.HeadReorg
	HeadPreBirthReorg        = client.HeadPreBirthReorg
)

var (
	ErrHeadMemoryBudget      = client.ErrHeadMemoryBudget
	ErrHeadRecoveryExhausted = client.ErrHeadRecoveryExhausted
	ErrHeadAuditTimeout      = client.ErrHeadAuditTimeout
	ErrHeadClosed            = client.ErrHeadClosed
	ErrHeadTerminalReturned  = client.ErrHeadTerminalReturned
)

type ContentReason = client.ContentReason

type ContentRequestKind = client.ContentRequestKind

// ContentAudit records one bounded completion; it retains no raw answer or
// provider error string. Request identity includes its block and attempt.
type ContentAudit = client.ContentAudit

const (
	ContentRequestFailure    = client.ContentRequestFailure
	ContentInvalid           = client.ContentInvalid
	ContentRequestTimeout    = client.ContentRequestTimeout
	ContentResponseTooLarge  = client.ContentResponseTooLarge
	ContentStaleSession      = client.ContentStaleSession
	ContentRequestCanceled   = client.ContentRequestCanceled
	ContentRequestUnfinished = client.ContentRequestUnfinished
	ContentVerified          = client.ContentVerified
)

const (
	ContentLogProof     = client.ContentLogProof
	ContentTransactions = client.ContentTransactions
	ContentReceipts     = client.ContentReceipts
)

// LogsSubscriptionPolicy separates Head topology memory from log content
// memory. Both limits and content concurrency/response limits must be positive.
// MaxResponseBytes is an application admission limit; transport still owns its
// independent wire-body limit. Each active content supplier reserves a bounded
// decode workspace before its calls. Zero durations disable their deadlines;
// RetryDelay zero disables retries, MaxRecoveryAttempts zero disables its cap.
// A single request slot with no timeout can wait indefinitely for that source.
type LogsSubscriptionPolicy = client.LogsSubscriptionPolicy

type LogsProofKind = client.LogsProofKind

type LogsDelivery = client.LogsDelivery

type LogsPathDelta = client.LogsPathDelta

type LogsEvent = client.LogsEvent

type LogsTerminalError = client.LogsTerminalError

type LogsSubscription = client.LogsSubscription

const (
	LogsFilterExcluded  = client.LogsFilterExcluded
	LogsBloomExcluded   = client.LogsBloomExcluded
	LogsBlockCommitment = client.LogsBlockCommitment
)

// ReceiptsSubscriptionPolicy independently bounds Head topology and receipt
// content. Zero durations disable deadlines; zero RetryDelay disables retries.
// The response bound reserves decode workspace before each supplier starts.
type ReceiptsSubscriptionPolicy = client.ReceiptsSubscriptionPolicy

type ReceiptsProofKind = client.ReceiptsProofKind

// ReceiptSupport describes the official values declared by distinct members
// in one attempt. It does not claim chain execution or fork-rule validation.
type ReceiptSupport = client.ReceiptSupport

type ReceiptsDelivery = client.ReceiptsDelivery

type ReceiptsPathDelta = client.ReceiptsPathDelta

type ReceiptsEvent = client.ReceiptsEvent

type ReceiptsTerminalError = client.ReceiptsTerminalError

// ReceiptsSubscription follows its private Head's complete path from birth.
// It commits only complete content deltas; Next transfers caller ownership,
// and Close aborts unread delivery and joins all actual work.
type ReceiptsSubscription = client.ReceiptsSubscription

const (
	ReceiptsTransactionsExcluded = client.ReceiptsTransactionsExcluded
	ReceiptsEmptyBlock           = client.ReceiptsEmptyBlock
	ReceiptsBlockCommitment      = client.ReceiptsBlockCommitment
)

// DefaultHeadSubscriptionPolicy returns the bounded Head preset.
func DefaultHeadSubscriptionPolicy() HeadSubscriptionPolicy {
	return client.DefaultHeadSubscriptionPolicy()
}

// DefaultLogsSubscriptionPolicy returns the bounded live-logs preset.
func DefaultLogsSubscriptionPolicy() LogsSubscriptionPolicy {
	return client.DefaultLogsSubscriptionPolicy()
}

// DefaultReceiptsSubscriptionPolicy returns the bounded receipt preset.
func DefaultReceiptsSubscriptionPolicy() ReceiptsSubscriptionPolicy {
	return client.DefaultReceiptsSubscriptionPolicy()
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
