package ethguard

import (
	"context"

	"github.com/codermaybe/ethguard/internal/client"
)

// CallResult is the execution result carried by every public operation: the
// aggregation facts the call formed plus the call's final business
// conclusion. Decision belongs to an ordinary read; WriteDecision belongs to
// the broadcast. A synchronous write also retains its bounded ReceiptWait,
// whose read decisions each belong to their own polling attempt. Err equals
// the operation's trailing error and never accumulates past polling errors.
//
// A failed call keeps the facts its aggregation actually formed: a failed
// establishment keeps its reference evidence, a corroborated receipt-null
// keeps its null payload, a corroborated revert keeps its classification and
// data. Only a main aggregation failure clears Decision.Value on the public
// result; diagnostics (Support, Reject, Faults) are never erased by a
// non-nil Err.
type CallResult = client.CallResult

// ReceiptWaitResult retains at most two receipt-query outcomes, independently
// of the number of polls. A later interrupted query does not replace an older
// formed observation, and neither position borrows votes from another query.
type ReceiptWaitResult = client.ReceiptWaitResult

// ReceiptAttempt records one actual transaction-receipt query, not one source
// request. Sequence starts at one. Decision and Err belong to this query;
// CallResult.Err alone describes how the whole synchronous operation ended.
// A nil Decision means the query ended before it could form read evidence.
type ReceiptAttempt = client.ReceiptAttempt

// ResultCapture receives the execution result of exactly one public call.
// It is opt-in and invocation-scoped: WithResult puts a fresh capture on the
// context, the bound call publishes into it once, and Result reads that
// delivery back. Reading the capture never changes the business result or
// error.
//
// The state machine is lock-guarded: unbound → running → completed, with two
// terminal failure states. A handle that enters a second independent call —
// whether or not the first completed — is permanently invalidated, and
// Result then reports ErrCaptureReused forever. A call that exits abnormally
// (a propagated panic) marks the capture aborted; invalidation wins over an
// abnormal exit. Capture errors never enter business errors and never
// replace CallResult.Err.
type ResultCapture = client.ResultCapture

// StatusReport is a memory-only observation. Its slices belong to the caller.
// Mode describes the configured rule, not the evidence of a previous call.
type StatusReport = client.StatusReport

// MemoryStatus reports concurrency, rejections and tracked subscription bytes.
type MemoryStatus = client.MemoryStatus

// SourceStatus reuses existing health counters without retaining error chains.
// Health.LastError is nil; LastError contains the bounded diagnostic text.
type SourceStatus = client.SourceStatus

// ErrorSummary is the bounded diagnostic description of a terminal cause.
type ErrorSummary = client.ErrorSummary

// StallStatus describes the stage where a stream stopped making progress.
type StallStatus = client.StallStatus

// SubscriptionStatus describes one native stream and its optional adapter.
type SubscriptionStatus = client.SubscriptionStatus

// SourceSnapshot is a value copy of one configured member's identity and health.
// Error causes in Health are immutable shared values.
type SourceSnapshot = client.SourceSnapshot

// RevertError reports an accepted eth_call execution revert and preserves its
// data presence and representation. Data holds the native decoded bytes;
// DataRaw retains the original JSON and is not a fallback for nil Data.
// The message is the selected provider's context. The error makes no cross-source
// agreement claim; that guarantee belongs to CallResult.Decision.Status.
type RevertError = client.RevertError

// BinaryTransaction supplies an encoded transaction for the raw write path.
// Encoding does not establish validity: the private write implementation
// validates the frozen payload and derives the hash before broadcasting.
// Implementations must not mutate the returned bytes concurrently with the call.
type BinaryTransaction = client.BinaryTransaction

// Sentinel errors classify every failure mode of an aggregate call.
// EthGuard errors wrap exactly one class each; match with errors.Is rather
// than string comparison. The classes are part of the public stability
// contract (decision 0009): new classes may appear, existing ones will not
// be removed or merged.
//
//	ErrNotFound           an accepted result reports the requested object is absent
//	ErrNoEligibleSource   fan-out impossible: nothing registered, or every
//	                      source is quarantined, cooling down, or closed
//	ErrAllSourcesDown     fleet was contacted but no source produced a usable
//	                      transport-level response
//	ErrChainIDMismatch    a source reported a foreign chain and was rejected
//	ErrPoolClosed         the client's pool has been closed
//	ErrConflict           distinct candidate groups prevented acceptance
//	ErrInsufficientSupport one candidate group did not meet the fixed support bound
//	ErrGuaranteeNotMet    a formed result did not meet the requested guarantee
//	ErrHashMismatch       the reported write hash differs from submitted bytes
//	ErrNoValidResponse    sources answered but no response survived
//	                      normalization
//	ErrMalformedResponse  a resolved value cannot be shaped at a typed
//	                      boundary (typed object, anchor head)
//	ErrInvalidRequest     the request cannot be prepared at all (pending on
//	                      incomparable methods, contradictory anchors)
//	ErrCaptureReused      a ResultCapture handle entered a second independent
//	                      call; its result delivery is permanently invalid
//	ErrCaptureAborted     the call bound to a ResultCapture exited abnormally
//	                      (a propagated panic), so no normal result was
//	                      published
var (
	ErrNotFound               = client.ErrNotFound
	ErrNoEligibleSource       = client.ErrNoEligibleSource
	ErrAllSourcesDown         = client.ErrAllSourcesDown
	ErrChainIDMismatch        = client.ErrChainIDMismatch
	ErrPoolClosed             = client.ErrPoolClosed
	ErrConflict               = client.ErrConflict
	ErrInsufficientSupport    = client.ErrInsufficientSupport
	ErrGuaranteeNotMet        = client.ErrGuaranteeNotMet
	ErrHashMismatch           = client.ErrHashMismatch
	ErrNoValidResponse        = client.ErrNoValidResponse
	ErrMalformedResponse      = client.ErrMalformedResponse
	ErrInvalidRequest         = client.ErrInvalidRequest
	ErrAnchorMismatch         = client.ErrAnchorMismatch
	ErrReorgDetected          = client.ErrReorgDetected
	ErrUnsupportedTypedObject = client.ErrUnsupportedTypedObject
	ErrCaptureReused          = client.ErrCaptureReused
	ErrCaptureAborted         = client.ErrCaptureAborted
)

// WithResult returns a derived context carrying a fresh result capture.
// The capture alone enables nothing else: raw material collection still
// needs WithSourceEvidence.
func WithResult(ctx context.Context) (context.Context, *ResultCapture) {
	return client.WithResult(ctx)
}

// WithSourceEvidence configures raw source-evidence retention for the calls
// made on the derived context: budgetBytes bounds the total material bytes
// one call retains (each raw response at most 64 KiB, at most 256 records
// across raw and fields, each variable metadata text at most 4 KiB). A
// non-positive budget returns the original context and an error wrapping
// ErrInvalidRequest — nothing dials, nothing runs. The last configuration on
// a derivation chain wins. Collection is per call: internal reference
// rounds, the business fan-out, admission dependencies, and broadcast
// material share one call's budget, different calls never share a consumed
// count.
//
// WithSourceEvidence never changes a business rule: a spent budget stops
// retention only — never a request, a quorum, or a vote — and the transport
// response limits stay independent.
func WithSourceEvidence(ctx context.Context, budgetBytes int) (context.Context, error) {
	return client.WithSourceEvidence(ctx, budgetBytes)
}
