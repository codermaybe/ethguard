package subscription

import (
	"context"
	"fmt"
	"time"

	"github.com/codermaybe/ethguard/internal/sources/transport"
	"github.com/codermaybe/ethguard/rpc"
)

// RuntimeHooks connects a subscription to optional runtime gates and lifecycle callbacks.
type RuntimeHooks struct {
	FetchGate      func(context.Context) (func(), error)
	DecodeGate     func(context.Context) (func(), error)
	OnBytesChanged func(delta int64)
	OnClose        func()
}

func firstRuntimeHooks(hooks []RuntimeHooks) RuntimeHooks {
	if len(hooks) == 0 {
		return RuntimeHooks{}
	}
	return hooks[0]
}

func (h RuntimeHooks) acquireFetch(ctx context.Context) (func(), error) {
	if h.FetchGate == nil {
		return func() {}, nil
	}
	return h.FetchGate(ctx)
}

func (h RuntimeHooks) acquireDecode(ctx context.Context) (func(), error) {
	if h.DecodeGate == nil {
		return func() {}, nil
	}
	return h.DecodeGate(ctx)
}

// Source supplies one fixed member's identity, bounded notifications, and
// same-source calls for recovery and content proofs. Call preserves the
// full response for evidence. The subscriber does not own the connection.
type Source interface {
	ID() string
	transport.BoundedSubscriber
	Call(context.Context, string, ...any) rpc.Response
}

// snapshotSources admits the fixed capable membership at the entry's membership
// stage. Source health cannot change this denominator.
func snapshotSources(load func() ([]Source, error), mode rpc.CorroborationMode) ([]Source, error) {
	sources, err := load()
	if err != nil {
		return nil, err
	}
	if len(sources) == 1 && mode != rpc.CorroborationForwarded {
		return nil, fmt.Errorf("%w: one subscription-capable source cannot satisfy strict subscription corroboration; configure at least two subscription-capable sources", rpc.ErrInvalidRequest)
	}
	return sources, nil
}

func waitSubscriptionRetry(stop <-chan struct{}, ctx context.Context, delay time.Duration) bool {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-stop:
		return false
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}
