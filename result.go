package ethguard

import (
	"context"

	"github.com/codermaybe/ethguard/internal/client"
	"github.com/codermaybe/ethguard/rpc"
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
type CallResult struct {
	// Decision is the read-side result: reference evidence, the resolved
	// value, status, and diagnostics. nil for writes and for calls that
	// failed before any read adjudication.
	Decision *rpc.Decision
	// WriteDecision is the broadcast result of a write operation. nil for
	// reads.
	WriteDecision *rpc.WriteDecision
	// ReceiptWait records the last query and latest formed receipt observation
	// of a synchronous write. Nil means receipt waiting never began. Its facts
	// are retained even when optional source-evidence capture is disabled/full.
	ReceiptWait *ReceiptWaitResult
	// Uncertain is the optional source-evidence snapshot. WithSourceEvidence
	// enables it for root results directly and for view calls with a bound
	// ResultCapture. Its presence never changes the business outcome.
	Uncertain *UncertainResult
	// Err is the call's final business conclusion, identical to the
	// operation's trailing error. nil means the operation succeeded.
	Err error
}

// IsCorroborated reports whether the read reached the Corroborated class.
// Status records the guarantee level, while Err records the final conclusion.
// A corroborated revert or receipt-null reports true here while Err carries
// the classified business error. A write result never reports corroboration.
func (r CallResult) IsCorroborated() bool {
	return client.CallResult(r).IsCorroborated()
}

// IsWriteAccepted reports whether the write reached its support bound with a
// concrete transaction hash. It does not claim the transaction has been
// mined: acceptance is propagation, the receipt is a separate later read.
func (r CallResult) IsWriteAccepted() bool {
	return client.CallResult(r).IsWriteAccepted()
}

// Clone returns a caller-owned copy of the result and its mutable evidence.
func (r CallResult) Clone() CallResult {
	return CallResult(client.CallResult(r).Clone())
}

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
type ResultCapture client.ResultCapture

// Result returns the call result once it has been published. Each successful
// read owns its copy of the data. A failed capture reports its own error.
func (c *ResultCapture) Result() (CallResult, bool, error) {
	result, published, err := (*client.ResultCapture)(c).Result()
	return CallResult(result), published, err
}

// UncertainResult is an immutable snapshot of one call's collected source
// evidence: the retained raw responses, their top-level field expansion, and
// the retention counters. It is delivered on CallResult.Uncertain when the
// call ran with WithSourceEvidence and a consumer (a bound ResultCapture, or
// the native result itself) existed. Every slice and byte in a delivered
// snapshot is owned by the receiver — mutating one can never reach the
// capture or another copy.
type UncertainResult = client.UncertainResult

// UncertainField is one source's unnormalized value for a top-level response
// field.
type UncertainField = client.UncertainField

// UncertainResponse is one source's original response or error.
type UncertainResponse = client.UncertainResponse

// StatusReport is a memory-only observation. Its slices belong to the caller.
// Mode describes the configured rule, not the evidence of a previous call.
type StatusReport = client.StatusReport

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

// RevertError reports a fleet-corroborated execution revert of an eth_call.
// The corroborated observation is the data-aware comparison key (missing,
// null, empty, hex, or raw JSON). Message is the winning provider's own
// context and is carried separately from Decision.Value. None of the
// classified pipeline sentinels apply.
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
//	                      typed boundary, anchor head)
//	ErrInvalidRequest     the request cannot be prepared at all (pending on
//	                      incomparable methods, contradictory anchors)
//	ErrCaptureReused      a ResultCapture handle entered a second independent
//	                      call; its result delivery is permanently invalid
//	ErrCaptureAborted     the call bound to a ResultCapture exited abnormally
//	                      (a propagated panic), so no normal result was
//	                      published
var (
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
	ctx, capture := client.WithResult(ctx)
	return ctx, (*ResultCapture)(capture)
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
