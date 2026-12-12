package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/codermaybe/ethguard/internal/rpccall/adjudication"
	"github.com/codermaybe/ethguard/internal/rpccall/read"
	"github.com/codermaybe/ethguard/internal/rpccall/sourcecapture"
	"github.com/codermaybe/ethguard/internal/subscription"
	"github.com/codermaybe/ethguard/observe"
	"github.com/codermaybe/ethguard/rpc"
)

func (r *Runtime) Close() {
	r.limiter.Close()
	r.pool.Close()
}
func (r *Runtime) VotingMembers() int          { return r.pool.Len() }
func (r *Runtime) Mode() rpc.CorroborationMode { return r.corroboration.Mode }

func (r *Runtime) Anchor(ctx context.Context, tag string) (rpc.ReferenceEvidence, error) {
	release, err := r.limiter.Acquire(ctx, LaneLight)
	if err != nil {
		return rpc.ReferenceEvidence{Status: rpc.Unknown, Adjudication: callRejection(err).Adjudication}, err
	}
	defer release()
	limits := read.ReceiveLimits{
		ResponseLimit:          64 << 10,
		IdentityResponseLimit:  512,
		ReferenceResponseLimit: 64 << 10,
		EvidenceCapture:        sourcecapture.FromContext(ctx),
	}
	return r.reference.ReferenceForTagBounded(ctx, tag, limits)
}

func (r *Runtime) Normalize(method string, raw json.RawMessage) (string, error) {
	plan, ok := r.plans[method]
	if !ok {
		return "", fmt.Errorf("ethguard: %s has no comparison-key normalizer: %w", method, rpc.ErrInvalidRequest)
	}
	return plan.Normalize(raw)
}

// Read executes a registered read with the method's declared guarantee.
func (r *Runtime) Read(ctx context.Context, req rpc.Request) (*rpc.Decision, error) {
	if err := r.checkReadMethod(req.Method); err != nil {
		return nil, err
	}
	plan := r.plans[req.Method]
	lane := LaneLight
	if plan.Workload == adjudication.WorkloadHeavy {
		lane = LaneHeavy
	}
	release, err := r.limiter.Acquire(ctx, lane)
	if err != nil {
		decision := callRejection(err)
		return &decision, err
	}
	defer release()
	limits := defaultReceiveLimits(plan)
	limits.EvidenceCapture = sourcecapture.FromContext(ctx)
	decision, err := r.aggregator.AggregateWithLimits(ctx, req, limits)
	if err != nil {
		decision.Value = nil
	}
	return &decision, err
}

// Invalid arbitrary method text must not become an unbounded error or hash
// scan before admission.
func (r *Runtime) checkReadMethod(method string) error {
	const maxMethodDiagnosticBytes = 128
	if len(method) > maxMethodDiagnosticBytes {
		return fmt.Errorf("ethguard: method length %d is not a registered executable read: %w", len(method), rpc.ErrInvalidRequest)
	}
	if _, planned := r.plans[method]; planned {
		return nil
	}
	if method == rpc.WriteMethodEthSendRawTransaction {
		return fmt.Errorf("ethguard: %s is a write method; use SendRawTransaction: %w", method, rpc.ErrInvalidRequest)
	}
	return fmt.Errorf("ethguard: %s is not a registered executable read: %w", method, rpc.ErrInvalidRequest)
}

// ReadStrict runs a typed read through the method's corroboration gate.
func (r *Runtime) ReadStrict(ctx context.Context, req rpc.Request) (rpc.Decision, error) {
	plan := r.plans[req.Method]
	lane := LaneLight
	if plan.Workload == adjudication.WorkloadHeavy {
		lane = LaneHeavy
	}
	release, err := r.limiter.Acquire(ctx, lane)
	if err != nil {
		return callRejection(err), err
	}
	defer release()
	limits := defaultReceiveLimits(plan)
	limits.EvidenceCapture = sourcecapture.FromContext(ctx)
	decision, err := r.aggregator.AggregateStrict(ctx, req, limits)
	if err != nil {
		decision.Value = nil
	}
	return decision, err
}

func callRejection(err error) rpc.Decision {
	reason := rpc.ReasonUnassessed
	if errors.Is(err, rpc.ErrMemoryBudget) {
		reason = rpc.ReasonResourceLimit
	}
	return rpc.Decision{Status: rpc.Unknown, Adjudication: rpc.Adjudication{Reason: reason}}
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
