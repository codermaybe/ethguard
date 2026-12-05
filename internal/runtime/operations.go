package runtime

import (
	"context"
	"encoding/json"
	"fmt"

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

func (r *Runtime) Anchor(ctx context.Context, tag string, reservation *CallReservation) (rpc.ReferenceEvidence, error) {
	limits, err := r.consumeEntry(ctx, rpc.Request{}, reservation, CallEntryAnchor)
	if err != nil {
		return rpc.ReferenceEvidence{Status: rpc.Unknown, Adjudication: r.callRejection(err).Adjudication}, err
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
func (r *Runtime) Read(ctx context.Context, req rpc.Request, reservation *CallReservation) (*rpc.Decision, error) {
	if err := r.checkReadMethod(req.Method); err != nil {
		return nil, err
	}
	limits, err := r.consumeEntry(ctx, req, reservation, CallEntryGenericRead)
	if err != nil {
		decision := r.callRejection(err)
		return &decision, err
	}
	decision, err := r.aggregator.AggregateWithLimits(ctx, req, limits)
	if err != nil {
		decision.Value = nil
	}
	return &decision, err
}

// Invalid arbitrary method text must not become an unbounded error or hash
// scan before admission. Ordinary construction retains its original contract.
func (r *Runtime) checkReadMethod(method string) error {
	const maxMethodDiagnosticBytes = 128
	if r.CallMemoryEnabled() && len(method) > maxMethodDiagnosticBytes {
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
