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
// P/J/d are request bytes/items/depth+1; R/I/F/D are business, identity,
// reference and dependency wire caps; T=max(R, retained response bytes).
//
//	Q = 4*d*P + 256*d*J
//	fixed = 2*(Q + 32*T + 64KiB + fixed known shells)
//	member = 2*(4*(P+96) + 3*((R+1)+(I+1)+(F+1)+(D+1))
//	            + 32*(T+I+F+D) + member known shells + 16KiB)
//	header = 2*httpMembers*(32*httpHeaderLimit + 16KiB)
//	extensions = 2*adjudication.ExtensionWorksetBytes(T, members)
//	total = fixed + members*member + header + extensions
//
// HTTP headers are additional to JSON-RPC body caps. A zero HTTP member count
// ignores httpHeaderLimit, so a duplex-only declaration pays no HTTP amount.
// Dependency calls are sequential; their retained products share T rather
// than multiplying all historical responses by MaxDependencies. Reference and
// identity material may overlap the business result and are separate terms.
//
// The 32x decode/map/typed-copy allowance, reader growth 3x, request growth 4x,
// fixed margins and outer factor two are experimental allowances pending
// measurement, not a bound on heap, garbage or RSS. Optional source material
// capture has its own E declaration. Complete unknown-field delivery is
// included through its single checked storage declaration, with the same
// outer allowance used for the other native work.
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
	// and captured delivery; their variable backing is in the 32x terms. Opaque
	// allocator/map/tree internals are not invented as local shadow structs.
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
	depth := add(uint64(limits.Request.MaxDepth), 1)
	r, identity := uint64(limits.ResponseLimit), uint64(limits.IdentityResponseLimit)
	reference, dependency := uint64(limits.ReferenceCeiling()), uint64(limits.DependencyCeiling())
	retained := uint64(max(limits.ResponseLimit, limits.MaxRetainedResponseBytes))
	prepare := add(mul(mul(4, depth), p), mul(mul(256, depth), j))
	fixed := mul(2, add(add(prepare, mul(32, retained)), add(64<<10, fixedShells)))
	reader := mul(3, add(add(add(r, 1), add(identity, 1)), add(add(reference, 1), add(dependency, 1))))
	decode := mul(32, add(add(retained, identity), add(reference, dependency)))
	member := mul(2, add(add(mul(4, add(p, 96)), reader), add(decode, add(memberShells, 16<<10))))
	var header uint64
	if httpMembers > 0 {
		header = mul(mul(2, uint64(httpMembers)), add(mul(32, httpHeaderLimit), 16<<10))
	}
	extensionBase, err := adjudication.ExtensionWorksetBytes(retained, members)
	if err != nil {
		return NativeWorkset{}, fmt.Errorf("rpc: invalid extension workset: %v: %w", err, rpc.ErrInvalidRequest)
	}
	extensions := mul(2, extensionBase)
	total := add(add(add(fixed, mul(uint64(members), member)), header), extensions)
	if overflow {
		return NativeWorkset{}, fmt.Errorf("rpc: native workset overflows: %w", rpc.ErrInvalidRequest)
	}
	return NativeWorkset{
		TotalBytes: total, FixedBytes: fixed, PerMemberBytes: member, HTTPHeaderBytes: header, ExtensionBytes: extensions,
		FixedKnownShellBytes: fixedShells, MemberKnownShellBytes: memberShells,
	}, nil
}
