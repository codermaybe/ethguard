package runtime

import (
	"fmt"
	"math"

	"github.com/codermaybe/ethguard/rpc"
)

// transactionSyncRetainedBytes uses the complete worksets selected by the
// actual broadcast and receipt plans, including full diagnostics. Its units
// are experimental allowances, not measured live heap or RSS.
//
// Three write generations cover the runtime/direct result, its capture, and
// the adapter's independent audit result. Ten receipt generations cover the
// two retained positions, an overlapping replacement, the direct observation
// copy, two captured positions, two audit positions, the native typed receipt,
// and its geth projection. The fixed allowance covers the session/attempt and
// public-result shells. Optional material backing remains charged to E.
func transactionSyncRetainedBytes(broadcastBytes, receiptBytes uint64) (uint64, error) {
	const fixed = uint64(64 << 10)
	invalid := func() (uint64, error) {
		return 0, fmt.Errorf("runtime: invalid synchronous transaction retention amount: %w", rpc.ErrInvalidRequest)
	}
	if broadcastBytes == 0 || receiptBytes == 0 || broadcastBytes > math.MaxUint64/3 || receiptBytes > math.MaxUint64/10 {
		return invalid()
	}
	writes, receipts := 3*broadcastBytes, 10*receiptBytes
	if writes > math.MaxUint64-receipts || writes+receipts > math.MaxUint64-fixed {
		return invalid()
	}
	return writes + receipts + fixed, nil
}
