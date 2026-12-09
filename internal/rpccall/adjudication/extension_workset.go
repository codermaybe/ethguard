package adjudication

import (
	"fmt"
	"unsafe"

	"github.com/codermaybe/ethguard/internal/jsonsafe"
	"github.com/codermaybe/ethguard/rpc"
)

// ExtensionWorksetBytes declares staging, deduplication and independent
// delivery for all sources. T includes retained composites, not just wire
// bytes. Each source owns 3*T + 16KiB plus its sample shell; shared output and
// traversal shells are charged once. No caller adds another blanket factor.
// This linear nominal allowance is not an adversarial heap or RSS bound.
func ExtensionWorksetBytes(t uint64, members int) (uint64, error) {
	if t == 0 || members <= 0 {
		return 0, fmt.Errorf("invalid extension workset declaration: %w", rpc.ErrInvalidRequest)
	}
	var failed error
	add := func(a, b uint64) uint64 {
		n, e := extensionAdd(a, b)
		if e != nil {
			failed = e
		}
		return n
	}
	mul := func(a, b uint64) uint64 {
		n, e := extensionMul(a, b)
		if e != nil {
			failed = e
		}
		return n
	}
	perSource := add(add(mul(3, t), 16<<10), uint64(unsafe.Sizeof(ExtensionSample{})))
	fixed := add(mul(2, uint64(unsafe.Sizeof(rpc.ExtensionSet{}))), mul(2*uint64(jsonsafe.MaxNestingDepth), uint64(unsafe.Sizeof(""))))
	total := add(mul(uint64(members), perSource), fixed)
	if failed != nil {
		return 0, failed
	}
	return total, nil
}
