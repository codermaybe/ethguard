package runtime

import (
	"context"
	"fmt"

	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/internal/sources/pool"
	"github.com/codermaybe/ethguard/rpc"
)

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
// It has no method plan, reference, source-evidence capture or adjudication.
func (r *Runtime) Sample(ctx context.Context, method string, params ...any) ([]rpc.Observation, error) {
	release, err := r.limiter.Acquire(ctx, LaneHeavy)
	if err != nil {
		return nil, err
	}
	defer release()
	reqLimits := adjudication.RequestLimits{
		MaxBytes:        maxRequestBytes,
		MaxItems:        16384,
		MaxDepth:        32,
		MaxDependencies: 1024,
	}
	boundedReq, err := rawSampleRequestLimits(method, reqLimits)
	if err != nil {
		return nil, err
	}
	frozen, _, err := adjudication.FreezeParamsBounded(params, boundedReq)
	if err != nil {
		return nil, err
	}
	emissions, collectErr := r.pool.Collect(ctx, method, frozen, pool.CollectOptions{
		Timeout:               r.collectTimeout,
		ResponseLimit:         8 << 20,
		IdentityResponseLimit: 512,
	})
	observations := make([]rpc.Observation, len(emissions))
	for i, emission := range emissions {
		observations[i] = rpc.Observation{Attempted: emission.Attempted, Source: emission.Src.Ref(), Response: emission.Response.Clone()}
	}
	return observations, collectErr
}
