package read

import (
	"errors"
	"math"
	"strconv"
	"testing"
	"unsafe"

	"github.com/codermaybe/ethguard/internal/jsonsafe"
	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/rpc"
)

func nativeWorksetSmallLimits() ReceiveLimits {
	return ReceiveLimits{
		Request:       adjudication.RequestLimits{MaxBytes: 8 << 10, MaxItems: 64, MaxDepth: 8, MaxDependencies: 4},
		ResponseLimit: 512, IdentityResponseLimit: 512, ReferenceResponseLimit: 4 << 10,
		DependencyResponseLimit: 4 << 10, MaxRetainedResponseBytes: 4 << 10,
	}
}

func requireNativeWorkset(t *testing.T, limits ReceiveLimits, members, httpMembers int, header uint64) NativeWorkset {
	t.Helper()
	amount, err := NativeWorksetBytes(limits, members, httpMembers, header)
	if err != nil {
		t.Fatal(err)
	}
	return amount
}

func requireNativeWorksetInvalid(t *testing.T, limits ReceiveLimits, members, httpMembers int, header uint64) {
	t.Helper()
	amount, err := NativeWorksetBytes(limits, members, httpMembers, header)
	if !errors.Is(err, rpc.ErrInvalidRequest) || amount != (NativeWorkset{}) {
		t.Fatalf("invalid declaration returned amount=%+v err=%v", amount, err)
	}
}

func TestNativeWorksetBytesSmallPartsAndHeadCompatibility(t *testing.T) {
	limits := nativeWorksetSmallLimits()
	one := requireNativeWorkset(t, limits, 1, 0, 0)
	// These hand-calculated terms exclude the architecture-dependent real
	// shells. The shell subitems must be included exactly once, before 2x.
	if one.FixedBytes != 1277952+2*one.FixedKnownShellBytes || one.PerMemberBytes != 973592+2*one.MemberKnownShellBytes {
		t.Fatalf("small declaration parts: %+v", one)
	}
	if one.FixedKnownShellBytes < uint64(unsafe.Sizeof(invocationState{})) ||
		one.MemberKnownShellBytes < uint64(unsafe.Sizeof(memberSlot{})) {
		t.Fatalf("known read shells missing: %+v", one)
	}
	for _, members := range []int{1, 3, 5} {
		t.Run(strconv.Itoa(members), func(t *testing.T) {
			amount := requireNativeWorkset(t, limits, members, 0, 0)
			if amount.FixedBytes != one.FixedBytes || amount.PerMemberBytes != one.PerMemberBytes || amount.HTTPHeaderBytes != 0 ||
				amount.TotalBytes != one.FixedBytes+uint64(members)*one.PerMemberBytes {
				t.Fatalf("membership did not scale only the member term: %+v", amount)
			}
			// Existing Head control adds its decode workspace and retained
			// response to Small A. No HTTP sources participate in this check.
			controlR := amount.TotalBytes + 256*uint64(limits.ResponseLimit) + 16384 + uint64(limits.ResponseLimit)
			fleet := uint64(members) * controlR
			if fleet > 32<<20 {
				t.Fatalf("default Head control exceeds 32MiB: members=%d A=%d controlR=%d fleet=%d", members, amount.TotalBytes, controlR, fleet)
			}
			t.Logf("members=%d A=%d fixed=%d perMember=%d knownFixed=%d knownMember=%d controlR=%d fleet=%d", members, amount.TotalBytes, amount.FixedBytes, amount.PerMemberBytes, amount.FixedKnownShellBytes, amount.MemberKnownShellBytes, controlR, fleet)
		})
	}
}

func TestNativeWorksetBytesHTTPMembersOwnOnlyHeaderAddition(t *testing.T) {
	limits := nativeWorksetSmallLimits()
	base := requireNativeWorkset(t, limits, 5, 0, 0)
	ignored := requireNativeWorkset(t, limits, 5, 0, math.MaxUint64)
	if ignored != base {
		t.Fatal("non-HTTP members inherited an HTTP declaration")
	}
	for _, members := range []int{1, 3, 5} {
		amount := requireNativeWorkset(t, limits, 5, members, 64<<10)
		wantHeader := uint64(members) * 4227072
		if amount.HTTPHeaderBytes != wantHeader || amount.TotalBytes-base.TotalBytes != wantHeader {
			t.Fatalf("HTTP header not isolated to HTTP members: %+v base=%+v", amount, base)
		}
		amount.TotalBytes -= wantHeader
		amount.HTTPHeaderBytes = 0
		if amount != base {
			t.Fatal("HTTP member selection changed native body or shell terms")
		}
	}
	positive := requireNativeWorkset(t, limits, 5, 2, 64<<10)
	ordinary := requireNativeWorkset(t, limits, 5, 2, 10<<20)
	if ordinary.TotalBytes-positive.TotalBytes != 2*64*((10<<20)-(64<<10)) {
		t.Fatal("effective HTTP header limit was not preserved")
	}
}

func TestNativeWorksetBytesShapeDeltasAndFallbacks(t *testing.T) {
	limits := nativeWorksetSmallLimits()
	const members = 3
	base := requireNativeWorkset(t, limits, members, 0, 0)
	for _, tc := range []struct {
		name   string
		change func(*ReceiveLimits)
		delta  uint64
	}{
		{"request byte", func(l *ReceiveLimits) { l.Request.MaxBytes++ }, 8*9 + 8*members},
		{"request item", func(l *ReceiveLimits) { l.Request.MaxItems++ }, 512 * 9},
		{"request depth", func(l *ReceiveLimits) { l.Request.MaxDepth++ }, 2 * (4*(8<<10) + 256*64)},
		{"retained byte", func(l *ReceiveLimits) { l.MaxRetainedResponseBytes++ }, 64 * (members + 1)},
		{"identity byte", func(l *ReceiveLimits) { l.IdentityResponseLimit++ }, 70 * members},
		{"reference byte", func(l *ReceiveLimits) { l.ReferenceResponseLimit++ }, 70 * members},
		{"dependency byte", func(l *ReceiveLimits) { l.DependencyResponseLimit++ }, 70 * members},
		{"response below retained", func(l *ReceiveLimits) { l.ResponseLimit++ }, 6 * members},
		{"sequential dependency count", func(l *ReceiveLimits) { l.Request.MaxDependencies = math.MaxUint64 }, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			changed := limits
			tc.change(&changed)
			before := changed
			amount := requireNativeWorkset(t, changed, members, 0, 0)
			if changed != before || amount.TotalBytes-base.TotalBytes != tc.delta {
				t.Fatalf("shape delta: got=%d want=%d declaration changed=%t", amount.TotalBytes-base.TotalBytes, tc.delta, changed != before)
			}
		})
	}
	implicit := limits
	implicit.ReferenceResponseLimit, implicit.DependencyResponseLimit = 0, 0
	explicit := implicit
	explicit.ReferenceResponseLimit, explicit.DependencyResponseLimit = limits.ResponseLimit, limits.ResponseLimit
	if requireNativeWorkset(t, implicit, members, 0, 0) != requireNativeWorkset(t, explicit, members, 0, 0) {
		t.Fatal("zero reference/dependency ceilings did not fall back to response")
	}
	implicit.MaxRetainedResponseBytes = 1
	explicit.MaxRetainedResponseBytes = limits.ResponseLimit
	if requireNativeWorkset(t, implicit, members, 0, 0) != requireNativeWorkset(t, explicit, members, 0, 0) {
		t.Fatal("response failed to floor the retained declaration")
	}
}

func TestNativeWorksetBytesInvalidDeclarations(t *testing.T) {
	limits := nativeWorksetSmallLimits()
	for _, tc := range []struct {
		name   string
		change func(*ReceiveLimits)
	}{
		{"zero response", func(l *ReceiveLimits) { l.ResponseLimit = 0 }},
		{"negative response", func(l *ReceiveLimits) { l.ResponseLimit = -1 }},
		{"response safety cap", func(l *ReceiveLimits) { l.ResponseLimit = jsonsafe.MaxBodyBytes + 1 }},
		{"zero identity", func(l *ReceiveLimits) { l.IdentityResponseLimit = 0 }},
		{"identity safety cap", func(l *ReceiveLimits) { l.IdentityResponseLimit = jsonsafe.MaxBodyBytes + 1 }},
		{"negative reference", func(l *ReceiveLimits) { l.ReferenceResponseLimit = -1 }},
		{"reference safety cap", func(l *ReceiveLimits) { l.ReferenceResponseLimit = jsonsafe.MaxBodyBytes + 1 }},
		{"negative dependency", func(l *ReceiveLimits) { l.DependencyResponseLimit = -1 }},
		{"dependency safety cap", func(l *ReceiveLimits) { l.DependencyResponseLimit = jsonsafe.MaxBodyBytes + 1 }},
		{"zero retained", func(l *ReceiveLimits) { l.MaxRetainedResponseBytes = 0 }},
		{"negative retained", func(l *ReceiveLimits) { l.MaxRetainedResponseBytes = -1 }},
		{"zero request bytes", func(l *ReceiveLimits) { l.Request.MaxBytes = 0 }},
		{"request byte safety cap", func(l *ReceiveLimits) { l.Request.MaxBytes = jsonsafe.MaxBodyBytes + 1 }},
		{"zero request depth", func(l *ReceiveLimits) { l.Request.MaxDepth = 0 }},
		{"negative request depth", func(l *ReceiveLimits) { l.Request.MaxDepth = -1 }},
		{"request depth safety cap", func(l *ReceiveLimits) { l.Request.MaxDepth = jsonsafe.MaxNestingDepth + 1 }},
		{"undeclared full diagnostic amount", func(l *ReceiveLimits) { l.FieldAggregation.MaxLeaves = 1 }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			changed := limits
			tc.change(&changed)
			requireNativeWorksetInvalid(t, changed, 1, 0, 0)
		})
	}
	for _, tc := range []struct {
		members, httpMembers int
		header               uint64
	}{
		{0, 0, 0}, {-1, 0, 0}, {1, -1, 0}, {1, 2, 64 << 10}, {1, 1, 0}, {1, 1, math.MaxUint64},
	} {
		requireNativeWorksetInvalid(t, limits, tc.members, tc.httpMembers, tc.header)
	}
}

func TestNativeWorksetBytesRequestItemExactAndOverflow(t *testing.T) {
	limits := nativeWorksetSmallLimits()
	limits.Request.MaxItems = 0
	base := requireNativeWorkset(t, limits, 1, 0, 0)
	slope := uint64(512 * (limits.Request.MaxDepth + 1))
	limits.Request.MaxItems = (math.MaxUint64 - base.TotalBytes) / slope
	amount := requireNativeWorkset(t, limits, 1, 0, 0)
	if amount.TotalBytes != base.TotalBytes+slope*limits.Request.MaxItems {
		t.Fatal("largest fitting item declaration lost precision")
	}
	limits.Request.MaxItems++
	requireNativeWorksetInvalid(t, limits, 1, 0, 0)
	limits.Request.MaxItems = math.MaxUint64
	requireNativeWorksetInvalid(t, limits, 1, 0, 0)
}

func TestNativeWorksetBytesRetainedExactAndOverflow(t *testing.T) {
	limits := nativeWorksetSmallLimits()
	const members = 3
	const slope uint64 = 64 * (members + 1)
	base := requireNativeWorkset(t, limits, members, 0, 0)
	withoutRetained := base.TotalBytes - slope*uint64(limits.MaxRetainedResponseBytes)
	largest := (math.MaxUint64 - withoutRetained) / slope
	if largest > math.MaxInt64 {
		t.Fatal("test retained boundary is not int64")
	}
	limits.MaxRetainedResponseBytes = int64(largest)
	amount := requireNativeWorkset(t, limits, members, 0, 0)
	if amount.TotalBytes != withoutRetained+slope*largest {
		t.Fatal("largest fitting retained declaration lost precision")
	}
	limits.MaxRetainedResponseBytes++
	requireNativeWorksetInvalid(t, limits, members, 0, 0)
	limits.MaxRetainedResponseBytes = math.MaxInt64
	requireNativeWorksetInvalid(t, limits, members, 0, 0)
}

func TestNativeWorksetBytesMemberPlatformBoundary(t *testing.T) {
	limits := nativeWorksetSmallLimits()
	one := requireNativeWorkset(t, limits, 1, 0, 0)
	largest := (math.MaxUint64 - one.FixedBytes) / one.PerMemberBytes
	if largest >= uint64(math.MaxInt) {
		// On a 32-bit platform the representable member count can remain a
		// valid pure declaration. No member-sized allocation is performed.
		amount := requireNativeWorkset(t, limits, math.MaxInt, 0, 0)
		if amount.TotalBytes != one.FixedBytes+uint64(math.MaxInt)*one.PerMemberBytes {
			t.Fatal("platform int maximum lost precision")
		}
		return
	}
	amount := requireNativeWorkset(t, limits, int(largest), 0, 0)
	if amount.TotalBytes != one.FixedBytes+largest*one.PerMemberBytes {
		t.Fatal("largest fitting member declaration lost precision")
	}
	requireNativeWorksetInvalid(t, limits, int(largest+1), 0, 0)
	requireNativeWorksetInvalid(t, limits, math.MaxInt, 0, 0)
}

func TestNativeWorksetBytesHeaderExactAndOverflow(t *testing.T) {
	limits := nativeWorksetSmallLimits()
	base := requireNativeWorkset(t, limits, 1, 0, 0)
	const fixedHeader uint64 = 2 * (16 << 10)
	largest := (math.MaxUint64 - base.TotalBytes - fixedHeader) / 64
	amount := requireNativeWorkset(t, limits, 1, 1, largest)
	if amount.TotalBytes != base.TotalBytes+fixedHeader+64*largest {
		t.Fatal("largest fitting HTTP header declaration lost precision")
	}
	requireNativeWorksetInvalid(t, limits, 1, 1, largest+1)
	requireNativeWorksetInvalid(t, limits, 1, 1, math.MaxInt64)
}

func TestNativeWorksetBytesDoesNotAllocateForMembers(t *testing.T) {
	limits := nativeWorksetSmallLimits()
	var amount NativeWorkset
	var err error
	allocs := testing.AllocsPerRun(100, func() {
		amount, err = NativeWorksetBytes(limits, 1000000, 0, 0)
	})
	if err != nil || amount.TotalBytes == 0 || allocs != 0 {
		t.Fatalf("pure workset allocated: amount=%+v err=%v allocs=%v", amount, err, allocs)
	}
}
