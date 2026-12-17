package adjudication

import "github.com/codermaybe/ethguard/rpc"

// Basis is the voting basis frozen before any request of one logical call is
// issued. Members are the sources that occupy the denominator — including
// members a scheduling gate skipped and members that later fail — so a
// partially delivered fan-out can never shrink the required support
// (decisions 0025 and 0062). Basis is immutable after construction.
//
// The basis does not know pool sources. Members carry identity only
// (SourceRef); connection lifecycle and health stay in pool. This keeps the
// engine independent of pool connection and scheduling machinery.
type Basis struct {
	members []rpc.SourceRef
	// Corroboration is the adjudication snapshot captured at invocation
	// start: the mode and support floor frozen before any request.
	Corroboration Corroboration
}

// FreezeBasis captures the member set and adjudication snapshot for one
// invocation. It copies the member slice, so later mutation of the caller's
// slice cannot rewrite a frozen basis.
func FreezeBasis(members []rpc.SourceRef, corroboration Corroboration) Basis {
	return Basis{
		members:       append([]rpc.SourceRef(nil), members...),
		Corroboration: corroboration,
	}
}

// Size reports the voting-basis denominator. Every member counts, whether or
// not its request was attempted.
func (basis Basis) Size() int { return len(basis.members) }

// Required reports the support a winning cluster must hold against this
// basis. In Forwarded mode no corroboration claim is made and callers do not
// consult this value.
func (b Basis) Required() int {
	return b.Corroboration.Required(b.Size())
}

func (basis Basis) Member(index int) rpc.SourceRef { return basis.members[index] }
