package adjudication

import (
	"fmt"
	"unsafe"

	"github.com/codermaybe/ethguard/internal/jsonsafe"
	"github.com/codermaybe/ethguard/internal/rpcschema/response"
	"github.com/codermaybe/ethguard/rpc"
)

// ExtensionWorksetBytes is the additional nominal workset for all N sources,
// including staging, grouping, output and an initial independent snapshot.
// The caller applies its existing allocation allowance in the same ledger.
// T includes maximum retained composite bytes, not only the wire cap.
//
// E=min(MaxValues,T/4), P=3T+E*(A+1), where A is the generated maximum escaped
// official parent prefix. Per source: 2P+3T+E*(value+ref+2*field+2*source)+sample.
// This conservative declaration is not an exact heap or RSS bound.
func ExtensionWorksetBytes(t uint64, members int) (uint64, error) {
	if t == 0 || members <= 0 {
		return 0, fmt.Errorf("invalid extension workset declaration: %w", rpc.ErrInvalidRequest)
	}
	digits := 1
	for index := jsonsafe.MaxValues - 1; index >= 10; index /= 10 {
		digits++
	}
	prefix, err := response.MaxResultPrefixBytes(digits)
	if err != nil {
		return 0, err
	}
	if prefix < 0 {
		return 0, fmt.Errorf("invalid generated extension prefix: %w", rpc.ErrInvalidOutcome)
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
	e := min(uint64(jsonsafe.MaxValues), t/4)
	p := add(mul(3, t), mul(e, add(uint64(prefix), 1)))
	entry := add(uint64(unsafe.Sizeof(extensionValue{})), uint64(unsafe.Sizeof(extensionRef{})))
	entry = add(entry, mul(2, uint64(unsafe.Sizeof(rpc.ExtensionField{}))))
	entry = add(entry, mul(2, uint64(unsafe.Sizeof(rpc.SourceRef{}))))
	perSource := add(add(mul(2, p), mul(3, t)), add(mul(e, entry), uint64(unsafe.Sizeof(ExtensionSample{}))))
	fixed := add(mul(2, uint64(unsafe.Sizeof(rpc.ExtensionSet{}))), mul(2*uint64(jsonsafe.MaxNestingDepth), uint64(unsafe.Sizeof(""))))
	total := add(mul(uint64(members), perSource), fixed)
	if failed != nil {
		return 0, failed
	}
	return total, nil
}
