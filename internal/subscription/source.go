package subscription

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/codermaybe/ethguard/internal/sources/transport"
	"github.com/codermaybe/ethguard/rpc"
)

// Source supplies one fixed member's identity and bounded subscription capability;
// the subscription owner never creates or owns the underlying connection.
// Head recovery and Logs content requests additionally use CallContext when
// implemented; Receipts content requests use Call returning rpc.Response.
// These capabilities are checked when the corresponding request runs. Their
// absence follows the request-failure path without changing fixed membership.
type Source interface {
	ID() string
	transport.BoundedSubscriber
}

type subscriptionUnarySource interface {
	CallContext(context.Context, string, ...any) (json.RawMessage, error)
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

// NewHead captures fixed membership before validating and starting its stream.
func NewHead(owner, setup context.Context, load func() ([]Source, error), p HeadSubscriptionPolicy, mode rpc.CorroborationMode, resources Resources) (*HeadSubscription, error) {
	return NewHeadObserved(owner, setup, load, p, mode, resources, nil)
}

func NewHeadObserved(owner, setup context.Context, load func() ([]Source, error), p HeadSubscriptionPolicy, mode rpc.CorroborationMode, resources Resources, observation *MemoryObservationOptions) (*HeadSubscription, error) {
	sources, err := snapshotSources(load, mode)
	if err != nil {
		return nil, err
	}
	return startNewHeadSubscriptionObserved(owner, setup, sources, p, mode, resources, observation)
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
