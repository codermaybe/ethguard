package runtime

import (
	"context"
	"errors"
	"fmt"
	"math"
	"unsafe"

	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/internal/rpccall/read"
	"github.com/codermaybe/ethguard/internal/sources/pool"
	"github.com/codermaybe/ethguard/rpc"
)

// rawSampleMinimumBytes screens a declared Heavy workset before admitting
// raw sampling. It never enlarges the declaration or creates another budget.
//
// P/J/d are the existing request byte/item/depth bounds; R/I are business and
// identity wire caps. Preparation includes nested encoder buffers and field,
// map, span and frozen-argument storage. Each member includes request encoding,
// bounded reader growth (3*(cap+1)), envelope/error storage and the final raw
// clone while emissions still exist. Configured source text belongs to B.
//
// The 256/8 allowances, outer factor two and 64KiB are explicit experimental
// margins pending calibration, not a Go heap, garbage or RSS theorem. A full
// diagnostic Heavy amount may conservatively pay for work Sample never does.
func rawSampleMinimumBytes(l read.ReceiveLimits, members int) (uint64, error) {
	if members <= 0 || l.ResponseLimit <= 0 || l.IdentityResponseLimit <= 0 {
		return 0, fmt.Errorf("runtime: raw sampling needs positive receive declarations: %w", rpc.ErrInvalidRequest)
	}
	if err := l.Request.Validate(); err != nil {
		return 0, err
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
	p, j, depth := uint64(l.Request.MaxBytes), l.Request.MaxItems, uint64(l.Request.MaxDepth)+1
	r, identity := uint64(l.ResponseLimit), uint64(l.IdentityResponseLimit)
	prepare := add(mul(mul(4, depth), p), mul(mul(256, depth), j))
	perMember := add(mul(4, add(p, 96)), add(mul(3, add(r, 1)), mul(3, add(identity, 1))))
	perMember = add(perMember, add(mul(8, add(r, identity)), r))
	perMember = add(perMember, uint64(unsafe.Sizeof(pool.Emission{})))
	perMember = add(perMember, uint64(unsafe.Sizeof(rpc.Observation{})))
	perMember = add(perMember, mul(2, uint64(unsafe.Sizeof(rpc.RPCError{}))))
	minimum := mul(2, add(add(prepare, mul(uint64(members), perMember)), 64<<10))
	if overflow {
		return 0, fmt.Errorf("runtime: raw sample minimum overflows: %w", rpc.ErrInvalidRequest)
	}
	return minimum, nil
}

// The method and parameters share P. Reuse the original scanner's JSON string
// rules; its three wrapper bytes are a conservative charge. Keep params at
// their original depth and item bound, including their nil/empty wire spelling.
func rawSampleRequestLimits(method string, limits adjudication.RequestLimits) (adjudication.RequestLimits, error) {
	methodLimits := limits
	methodLimits.MaxItems = 1
	facts, err := adjudication.CheckRequestInput([]any{method}, methodLimits)
	if err != nil {
		return adjudication.RequestLimits{}, err
	}
	if facts.InputBytes > uint64(limits.MaxBytes) || uint64(limits.MaxBytes)-facts.InputBytes < 2 {
		return adjudication.RequestLimits{}, fmt.Errorf("runtime: raw method leaves no parameter budget: %w", rpc.ErrMemoryBudget)
	}
	limits.MaxBytes -= int64(facts.InputBytes)
	return limits, nil
}

// Sample collects raw responses using the original eligible-source selection.
// It has no method plan, reference, source-evidence collector or adjudication.
func (r *Runtime) Sample(ctx context.Context, method string, params []any, reservation *CallReservation) ([]rpc.Observation, error) {
	limits, err := r.consumeEntry(ctx, rpc.Request{Method: method, Params: params}, reservation, CallEntryRawSample)
	if err != nil {
		return nil, err
	}
	var frozen []any
	if limits == (read.ReceiveLimits{}) {
		frozen, _, err = adjudication.FreezeParams(params)
	} else {
		frozen, err = r.prepareRawSample(ctx, method, params, limits.Request)
	}
	if err != nil {
		return nil, err
	}
	emissions, collectErr := r.pool.Collect(ctx, method, frozen, pool.CollectOptions{
		Timeout: r.collectTimeout, ResponseLimit: limits.ResponseLimit, IdentityResponseLimit: limits.IdentityResponseLimit,
	})
	// Collection has joined its producers. Even cancellation must deliver the
	// observations that formed, under the original A and the same leaf gate.
	release, err := reservation.AcquireProcessing(context.WithoutCancel(ctx))
	if err != nil {
		return nil, errors.Join(collectErr, err)
	}
	defer release()
	observations := make([]rpc.Observation, len(emissions))
	for i, emission := range emissions {
		observations[i] = rpc.Observation{Attempted: emission.Attempted, Source: emission.Src.Ref(), Response: emission.Response.Clone()}
	}
	return observations, collectErr
}

func (r *Runtime) prepareRawSample(ctx context.Context, method string, params []any, limits adjudication.RequestLimits) ([]any, error) {
	scope, err := adjudication.BeginProcessing(ctx, r.processing)
	if err != nil {
		return nil, err
	}
	defer scope.Close()
	request, err := rawSampleRequestLimits(method, limits)
	if err != nil {
		return nil, err
	}
	frozen, _, err := adjudication.FreezeParamsBoundedWithScope(params, request, scope)
	return frozen, err
}
