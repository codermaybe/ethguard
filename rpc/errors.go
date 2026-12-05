package rpc

import (
	"encoding/json"
	"errors"
)

// ProtocolError is an error carrying a JSON-RPC-style numeric code. Pool
// health, write adjudication and fault classification consume this capability
// without depending on a transport implementation or third-party error type.
// Native HTTP and WSS errors implement it through the shared wire codec.
type ProtocolError interface {
	error
	ErrorCode() int
}

// DataError is the decoded form of a protocol error's data field. The value
// is whatever the adapter's JSON codec produced; it has already lost the
// distinction between an absent field and a JSON null, which is why
// presence-preserving adapters also implement ErrorDataPresence. Decoded
// errors from custom transports or test oracles can supply this view alone.
type DataError interface {
	error
	ErrorData() any
}

// ErrorDataPresence is the raw-JSON form of a protocol error's data field.
// present is false when the field was absent on the wire and true for a JSON
// null or any other value; a present null is the raw bytes "null". Both native
// adapters preserve this distinction through the shared wire codec.
// ProtocolAnswer records it in RPCError.DataPresence. An error that exposes
// only a nil decoded DataError leaves presence unknown.
type ErrorDataPresence interface {
	error
	ErrorDataJSON() (json.RawMessage, bool)
}

// RateLimitError marks an error as explicit provider throttling (for example
// HTTP 429), which differs from being unreachable. Health accounting and the
// adaptive scheduler back off faster on these errors.
type RateLimitError interface {
	error
	IsRateLimit() bool
}

// HTTPStatusError exposes the HTTP status of a failed HTTP exchange. It is
// provided by the transport Adapter's error wrapper; JSON-RPC-over-WSS
// errors never implement it.
type HTTPStatusError interface {
	error
	HTTPStatusCode() int
}

// RPCError is the structured protocol error returned by a JSON-RPC upstream.
// Data is retained verbatim because contract-specific callers may need it.
type RPCError struct {
	Code         int
	Message      string
	Data         json.RawMessage
	DataPresence ErrorDataPresenceState
}

// Raw returns a stable JSON representation of the protocol error body. It is
// used only by policies that explicitly opt into treating protocol errors as
// clusterable values.
func (e RPCError) Raw() json.RawMessage {
	body := struct {
		Code    int             `json:"code"`
		Message string          `json:"message"`
		Data    json.RawMessage `json:"data,omitempty"`
	}{Code: e.Code, Message: e.Message, Data: e.Data}
	raw, _ := json.Marshal(body)
	return raw
}

// Clone isolates one structured protocol error's data bytes.
func (e *RPCError) Clone() *RPCError {
	if e == nil {
		return nil
	}
	out := *e
	out.Data = cloneRaw(out.Data)
	return &out
}

// Error classes for the decision pipeline.
var (
	ErrInsufficientSupport = errors.New("rpc: insufficient support")
	ErrGuaranteeNotMet     = errors.New("rpc: required guarantee not met")
	ErrHashMismatch        = errors.New("rpc: transaction hash does not match submitted payload")
	ErrConflict            = errors.New("rpc: conflicting responses")
	ErrNoValidResponse     = errors.New("rpc: no valid response")
	ErrMalformedResponse   = errors.New("rpc: malformed response")
	ErrInvalidRequest      = errors.New("rpc: invalid request")
)

// ErrorDataPresenceState describes how much of a JSON-RPC error's data
// member the calling adapter could establish for this invocation. It is a
// diagnostic fact only: resolver comparison keys continue to use RPCError.Raw
// and never use this state.
//
// Unknown means wire presence could not be established. For example, a custom
// transport or test oracle may expose only the decoded DataError view, where
// a missing member and an explicit JSON null both become nil. The native HTTP
// and WSS codecs preserve missing, null and value separately.
type ErrorDataPresenceState uint8

const (
	// ErrorDataPresenceUnknown means the wire presence could not be observed.
	ErrorDataPresenceUnknown ErrorDataPresenceState = iota
	// ErrorDataPresenceMissing means the error object omitted its data member.
	ErrorDataPresenceMissing
	// ErrorDataPresenceNull means the error object contained data: null.
	ErrorDataPresenceNull
	// ErrorDataPresenceValue means the error object contained a non-null data
	// value, including an empty string or a provider-specific JSON value.
	ErrorDataPresenceValue
)

func (s ErrorDataPresenceState) String() string {
	switch s {
	case ErrorDataPresenceUnknown:
		return "unknown"
	case ErrorDataPresenceMissing:
		return "missing"
	case ErrorDataPresenceNull:
		return "null"
	case ErrorDataPresenceValue:
		return "value"
	default:
		return "invalid"
	}
}

// ErrNotFound means an accepted result reports the requested object is absent.
// It is a native business conclusion, not a provider or conversion failure.
var ErrNotFound = errors.New("not found")

// ErrInvalidReadPlan reports an executable read plan whose required resolver
// capability is absent. It is a plan configuration error, not a request or
// provider failure.
var ErrInvalidReadPlan = errors.New("rpc: invalid read plan")

// ErrAnchorMismatch means a response does not belong to the reference used
// to prepare the request. It can be joined with ErrMalformedResponse so old
// callers retain the malformed-response classification.
var ErrAnchorMismatch = errors.New("rpc: anchor mismatch")

// ErrReorgDetected means a reference or its bound response changed while an
// anchored operation was being corroborated. It is evidence of movement, not a
// claim about canonical chain membership.
var ErrReorgDetected = errors.New("rpc: reorg detected")

// ErrUnsupportedTypedObject means the upstream object was structurally
// present but this go-ethereum build does not know its transaction type.
var ErrUnsupportedTypedObject = errors.New("rpc: unsupported typed object")

// ErrReferenceRequired reports that a prepared read needs its reference
// established before the request can be rewritten. The plan rejects missing
// or unsuitable evidence before business collection; the coordinator also
// rejects a missing stage or an establishment without evidence.
var ErrReferenceRequired = errors.New("rpc: reference required for moving-tag read")

// ErrInvalidCanonicalResult is the internal contract sentinel of the
// canonical seam: a constructor handed illegal output, a processor returned a
// result beside an error, a success observation lacks its result, or a
// consumer capability/slot pairing is broken. It is a process defect, not a
// provider verdict: the coordinator must distinguish it from
// ErrMalformedResponse before attributing anything to a source.
var ErrInvalidCanonicalResult = errors.New("rpc: invalid canonical result")

// ErrMemoryBudget identifies local resource admission failure. It never implies
// a provider failure, retry, or a change to the frozen voting denominator.
var ErrMemoryBudget = errors.New("rpc: memory budget exhausted")

var ErrInvalidOutcome = errors.New("rpc: invalid resolver outcome")

// ErrNotCanonicalScalar means the payload is outside the scalar encoder.
// eth_call reverts use it. The caller keeps the representative source's
// original payload and does not record a Fault.
var ErrNotCanonicalScalar = errors.New("rpc: result is not a canonical scalar")

func cloneErrors(errs []error) []error {
	if errs == nil {
		return nil
	}
	out := make([]error, len(errs))
	copy(out, errs)
	return out
}
