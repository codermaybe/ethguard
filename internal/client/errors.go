package client

import (
	"errors"

	"github.com/codermaybe/ethguard/internal/sources/pool"
	"github.com/codermaybe/ethguard/rpc"
)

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
	ErrNotFound               = rpc.ErrNotFound
	ErrNoEligibleSource       = pool.ErrNoEligibleSource
	ErrAllSourcesDown         = pool.ErrAllSourcesDown
	ErrChainIDMismatch        = pool.ErrChainIDMismatch
	ErrPoolClosed             = pool.ErrClosed
	ErrConflict               = rpc.ErrConflict
	ErrInsufficientSupport    = rpc.ErrInsufficientSupport
	ErrGuaranteeNotMet        = rpc.ErrGuaranteeNotMet
	ErrHashMismatch           = rpc.ErrHashMismatch
	ErrNoValidResponse        = rpc.ErrNoValidResponse
	ErrMalformedResponse      = rpc.ErrMalformedResponse
	ErrInvalidRequest         = rpc.ErrInvalidRequest
	ErrAnchorMismatch         = rpc.ErrAnchorMismatch
	ErrReorgDetected          = rpc.ErrReorgDetected
	ErrUnsupportedTypedObject = rpc.ErrUnsupportedTypedObject
	ErrCaptureReused          = errors.New("ethguard: result capture already bound to another call")
	ErrCaptureAborted         = errors.New("ethguard: result capture bound to an abnormally terminated call")
)
