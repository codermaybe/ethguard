package runtime

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/internal/sources/pool"
	"github.com/codermaybe/ethguard/internal/subscription"
	"github.com/codermaybe/ethguard/observe"
	"github.com/codermaybe/ethguard/rpc"
)

func (r *Runtime) Close() {
	if r.callMemory != nil {
		r.callMemory.Close()
	}
	r.pool.Close()
}
func (r *Runtime) VotingMembers() int          { return r.pool.Len() }
func (r *Runtime) Mode() rpc.CorroborationMode { return r.corroboration.Mode }

func (r *Runtime) Anchor(ctx context.Context, tag string) (rpc.ReferenceEvidence, error) {
	return r.reference.ReferenceForTag(ctx, tag)
}

func (r *Runtime) Normalize(method string, raw json.RawMessage) (string, error) {
	plan, ok := r.plans[method]
	if !ok {
		return "", fmt.Errorf("ethguard: %s has no canonical normalizer: %w", method, rpc.ErrInvalidRequest)
	}
	return plan.Normalize(raw)
}

// Read executes a registered read with the method's declared guarantee.
func (r *Runtime) Read(ctx context.Context, req rpc.Request) (*rpc.Decision, error) {
	if r.CallMemoryEnabled() {
		decision := r.callRejection(errCallMemoryUnsupported)
		return &decision, errCallMemoryUnsupported
	}
	if _, planned := r.plans[req.Method]; !planned {
		if req.Method == rpc.WriteMethodEthSendRawTransaction {
			return nil, fmt.Errorf("ethguard: %s is a write method; use SendRawTransaction: %w", req.Method, rpc.ErrInvalidRequest)
		}
		return nil, fmt.Errorf("ethguard: %s is not a registered executable read: %w", req.Method, rpc.ErrInvalidRequest)
	}
	decision, err := r.aggregator.Aggregate(ctx, req)
	if err != nil {
		decision.Value = nil
	}
	return &decision, err
}

// ReadStrict runs a typed read through the method's corroboration gate.
func (r *Runtime) ReadStrict(ctx context.Context, req rpc.Request, reservation *CallReservation) (rpc.Decision, error) {
	limits, err := r.consumeCall(ctx, req, reservation)
	if err != nil {
		return r.callRejection(err), err
	}
	decision, err := r.aggregator.AggregateStrict(ctx, req, limits)
	if err != nil {
		decision.Value = nil
	}
	return decision, err
}

// SourceSnapshot keeps connection handles inside the runtime.
type SourceSnapshot struct {
	Source rpc.SourceRef
	Health observe.HealthSnapshot
}

func (r *Runtime) Sources() []SourceSnapshot {
	sources := r.pool.Sources()
	snapshots := make([]SourceSnapshot, len(sources))
	for i, source := range sources {
		snapshots[i] = SourceSnapshot{Source: source.Ref(), Health: source.Health()}
	}
	return snapshots
}

// SubscriptionSources exposes the fixed bounded-subscription membership while
// retaining each *pool.Source as the dynamic value, including its same-source
// CallContext and Call capabilities.
func (r *Runtime) SubscriptionSources() ([]subscription.Source, error) {
	sources, err := r.pool.SubscriptionSources()
	if err != nil {
		return nil, fmt.Errorf("%w: %v", rpc.ErrInvalidRequest, err)
	}
	out := make([]subscription.Source, len(sources))
	for i, source := range sources {
		out[i] = source
	}
	return out, nil
}

// Sample collects raw source responses without running a read plan.
func (r *Runtime) Sample(ctx context.Context, method string, params []any) ([]rpc.Observation, error) {
	frozen, _, err := adjudication.FreezeParams(params)
	if err != nil {
		return nil, err
	}
	emissions, err := r.pool.Collect(ctx, method, frozen, pool.CollectOptions{Timeout: r.collectTimeout})
	observations := make([]rpc.Observation, len(emissions))
	for i, emission := range emissions {
		observations[i] = rpc.Observation{Attempted: emission.Attempted, Source: emission.Src.Ref(), Response: emission.Response.Clone()}
	}
	return observations, err
}
