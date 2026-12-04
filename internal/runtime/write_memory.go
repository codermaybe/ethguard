package runtime

import (
	"fmt"
	"math"
	"unsafe"

	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/internal/rpccall/read"
	"github.com/codermaybe/ethguard/internal/sources/pool"
	"github.com/codermaybe/ethguard/rpc"
)

// The current wire envelope, fixed method, params quotes/0x and the largest
// uint64 request ID take 93 bytes before the hex payload. Reserve 96, with an
// actual max-ID wire test keeping this bound tied to the production encoder.
const writeRequestOverhead = 96

func writeRawLimit(l adjudication.RequestLimits) (uint64, error) {
	if err := l.Validate(); err != nil {
		return 0, err
	}
	if l.MaxBytes < writeRequestOverhead+2 || l.MaxItems < 1 {
		return 0, fmt.Errorf("runtime: broadcast requires room for one signed transaction and its envelope: %w", rpc.ErrInvalidRequest)
	}
	return uint64(l.MaxBytes-writeRequestOverhead) / 2, nil
}

func checkWriteInput(raw []byte, l adjudication.RequestLimits) error {
	limit, err := writeRawLimit(l)
	if err != nil {
		return err
	}
	if uint64(len(raw)) > limit {
		return fmt.Errorf("runtime: signed transaction exceeds the reserved wire request: %w", rpc.ErrMemoryBudget)
	}
	if len(raw) == 0 {
		return fmt.Errorf("%w: empty raw transaction", rpc.ErrInvalidRequest)
	}
	return nil
}

// writeMinimumBytes screens the complete declared Heavy amount. It includes
// RLP/native list amplification (including malformed wide lists), signature
// and hash encodings, request copies, both bounded readers, and overlapping
// response, interpreted rejection, decision and capture copies. Optional
// evidence is charged separately to E; configured source strings belong to B.
// The 256/12 coefficients, 64KiB and factor two are experimental allowances,
// not a heap, garbage or RSS bound. The declaration is never enlarged here.
func writeMinimumBytes(l read.ReceiveLimits, members int) (uint64, error) {
	t, err := writeRawLimit(l.Request)
	if err != nil {
		return 0, err
	}
	if members <= 0 || l.ResponseLimit <= 0 || l.IdentityResponseLimit <= 0 {
		return 0, fmt.Errorf("runtime: broadcast requires positive fleet and receive bounds: %w", rpc.ErrInvalidRequest)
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
	p, r, identity := uint64(l.Request.MaxBytes), uint64(l.ResponseLimit), uint64(l.IdentityResponseLimit)
	preparation := add(add(mul(256, t), mul(8, p)), 64<<10)
	metadata := uint64(unsafe.Sizeof(pool.Emission{})) + 4*uint64(unsafe.Sizeof(rpc.SourceAnswer{})) +
		4*uint64(unsafe.Sizeof(rpc.RPCError{})) + 4*uint64(unsafe.Sizeof(rpc.CandidateGroup{})) +
		8*uint64(unsafe.Sizeof(rpc.SourceRef{})) + 256
	perMember := add(mul(4, p), add(mul(3, add(r, 1)), mul(3, add(identity, 1))))
	perMember = add(perMember, add(mul(12, add(r, identity)), metadata))
	minimum := mul(2, add(add(preparation, mul(uint64(members), perMember)), 2*uint64(unsafe.Sizeof(rpc.WriteDecision{}))))
	if overflow {
		return 0, fmt.Errorf("runtime: broadcast minimum overflows: %w", rpc.ErrInvalidRequest)
	}
	return minimum, nil
}

func (r *Runtime) writeRejection(err error) *rpc.WriteDecision {
	return &rpc.WriteDecision{Status: rpc.WriteUnknown, Adjudication: r.callRejection(err).Adjudication}
}
