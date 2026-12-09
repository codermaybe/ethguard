package read

import (
	"fmt"
	"math"
	"unsafe"

	"github.com/codermaybe/ethguard/internal/jsonsafe"
	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/internal/sources/pool"
	"github.com/codermaybe/ethguard/rpc"
)

// NativeWorkset is the auditable nominal amount for one native read. Fixed and
// PerMember already include their known shells and allocation allowances;
// HTTPHeader is the total addition for HTTP members only. The shell fields are
// explanatory subitems, not additional charges.
//
// TotalBytes = FixedBytes + members*PerMemberBytes + HTTPHeaderBytes + ExtensionBytes.
type NativeWorkset struct {
	TotalBytes            uint64
	FixedBytes            uint64
	PerMemberBytes        uint64
	HTTPHeaderBytes       uint64
	ExtensionBytes        uint64
	FixedKnownShellBytes  uint64
	MemberKnownShellBytes uint64
}

// NativeWorksetBytes derives one complete nominal read amount without looking
// at input values, invoking a marshaler, allocating member-sized storage or
// granting execution capabilities. Existing experimental policies continue to
// own their explicit amounts; this helper does not validate those policies.
//
// P/J are request bytes/items; R/I/F/D are business, identity, reference and
// dependency wire caps; T=max(R, retained response bytes).
//
//	Q = 4*P + 64*J
//	fixed = Q + 4*(T+I+F+D) + 64KiB + fixed known shells
//	member = 2*(P+96) + 2*(R+I+F+D) + (T+I+F+D)
//	         + member known shells + 16KiB
//	header = httpMembers*(4*httpHeaderLimit + 16KiB)
//	extensions = adjudication.ExtensionWorksetBytes(T, members)
//	total = fixed + members*member + header + extensions
//
// HTTP headers are additional to JSON-RPC body caps. A zero HTTP member count
// ignores httpHeaderLimit, so a duplex-only declaration pays no HTTP amount.
// Dependency calls are sequential; their retained products share T rather
// than multiplying all historical responses by MaxDependencies. Reference and
// identity material may overlap the business result and are separate terms.
//
// The fixed term owns processing scratch and final typed/captured delivery
// once per invocation. Members own request/receive buffers and saved canonical
// products, not another complete processing tree. Depth validates shape but
// does not replicate the bounded request. These are nominal allowances, not
// heap, garbage or RSS bounds. Optional source capture has its own E declaration.
func NativeWorksetBytes(limits ReceiveLimits, members, httpMembers int, httpHeaderLimit uint64) (NativeWorkset, error) {
	if members <= 0 || httpMembers < 0 || httpMembers > members ||
		(httpMembers > 0 && (httpHeaderLimit == 0 || httpHeaderLimit > math.MaxInt64)) {
		return NativeWorkset{}, fmt.Errorf("rpc: invalid native workset member/header declaration: %w", rpc.ErrInvalidRequest)
	}
	if limits.ResponseLimit <= 0 || limits.ResponseLimit > jsonsafe.MaxBodyBytes ||
		limits.IdentityResponseLimit <= 0 || limits.IdentityResponseLimit > jsonsafe.MaxBodyBytes ||
		limits.MaxRetainedResponseBytes <= 0 {
		return NativeWorkset{}, fmt.Errorf("rpc: invalid native workset response declaration: %w", rpc.ErrInvalidRequest)
	}
	if err := limits.validateAdditional(); err != nil {
		return NativeWorkset{}, err
	}
	if err := limits.Request.Validate(); err != nil {
		return NativeWorkset{}, err
	}

	var overflow bool
	add := func(a, b uint64) uint64 {
		if b > math.MaxUint64-a {
			overflow = true
			return 0
		}
		return a + b
	}
	mul := func(a, b uint64) uint64 {
		if b != 0 && a > math.MaxUint64/b {
			overflow = true
			return 0
		}
		return a * b
	}

	// These are real owning/view types at the read seam. Embedded fields are
	// already part of their enclosing shell. The extra Decisions cover direct
	// and captured delivery; their variable backing is in the fixed work term.
	// Allocator/map/tree internals are not invented as local shadow structs.
	fixedShells := add(uint64(unsafe.Sizeof(invocationState{})), uint64(unsafe.Sizeof(adjudication.ReadPlan{})))
	fixedShells = add(fixedShells, uint64(unsafe.Sizeof(adjudication.Outcome{})))
	fixedShells = add(fixedShells, uint64(unsafe.Sizeof(rpc.ReferenceEvidence{})))
	fixedShells = add(fixedShells, uint64(unsafe.Sizeof(rpc.PreparedRequest{})))
	fixedShells = add(fixedShells, mul(2, uint64(unsafe.Sizeof(rpc.Decision{}))))

	// A pool emission can overlap the retained member slot. Canonical/fact/
	// verdict/observation views borrow bodies but own their backing arrays.
	memberShells := add(uint64(unsafe.Sizeof(memberSlot{})), uint64(unsafe.Sizeof(pool.Emission{})))
	memberShells = add(memberShells, uint64(unsafe.Sizeof(dependencyUsage{})))
	memberShells = add(memberShells, uint64(unsafe.Sizeof(responseFacts{})))
	memberShells = add(memberShells, uint64(unsafe.Sizeof(adjudication.CanonicalObservation{})))
	memberShells = add(memberShells, uint64(unsafe.Sizeof(adjudication.SourceVerdict{})))
	memberShells = add(memberShells, uint64(unsafe.Sizeof(adjudication.CallResult{})))
	memberShells = add(memberShells, mul(2, uint64(unsafe.Sizeof(rpc.SourceSummary{}))))
	memberShells = add(memberShells, mul(4, uint64(unsafe.Sizeof(rpc.SourceRef{}))))
	memberShells = add(memberShells, mul(2, uint64(unsafe.Sizeof(rpc.Observation{}))))
	memberShells = add(memberShells, mul(2, uint64(unsafe.Sizeof(rpc.RPCError{}))))
	memberShells = add(memberShells, uint64(unsafe.Sizeof(rpc.SourceFault{})))
	memberShells = add(memberShells, uint64(unsafe.Sizeof(rpc.CandidateGroup{})))

	p, j := uint64(limits.Request.MaxBytes), limits.Request.MaxItems
	r, identity := uint64(limits.ResponseLimit), uint64(limits.IdentityResponseLimit)
	reference, dependency := uint64(limits.ReferenceCeiling()), uint64(limits.DependencyCeiling())
	retained := uint64(max(limits.ResponseLimit, limits.MaxRetainedResponseBytes))
	prepare := add(mul(4, p), mul(64, j))
	products := add(add(retained, identity), add(reference, dependency))
	fixed := add(add(prepare, mul(4, products)), add(64<<10, fixedShells))
	reader := mul(2, add(add(r, identity), add(reference, dependency)))
	member := add(add(mul(2, add(p, 96)), reader), add(products, add(memberShells, 16<<10)))
	var header uint64
	if httpMembers > 0 {
		header = mul(uint64(httpMembers), add(mul(4, httpHeaderLimit), 16<<10))
	}
	extensions, err := adjudication.ExtensionWorksetBytes(retained, members)
	if err != nil {
		return NativeWorkset{}, fmt.Errorf("rpc: invalid extension workset: %v: %w", err, rpc.ErrInvalidRequest)
	}
	total := add(add(add(fixed, mul(uint64(members), member)), header), extensions)
	if overflow {
		return NativeWorkset{}, fmt.Errorf("rpc: native workset overflows: %w", rpc.ErrInvalidRequest)
	}
	return NativeWorkset{
		TotalBytes: total, FixedBytes: fixed, PerMemberBytes: member, HTTPHeaderBytes: header, ExtensionBytes: extensions,
		FixedKnownShellBytes: fixedShells, MemberKnownShellBytes: memberShells,
	}, nil
}
