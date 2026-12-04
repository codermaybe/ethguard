package subscription

import (
	"context"
	"fmt"
	"math"

	"github.com/codermaybe/ethguard/internal/sources/transport"
	"github.com/codermaybe/ethguard/rpc"
)

func prepareHeadResources(owner, setup context.Context, policy HeadSubscriptionPolicy, sources int, resources Resources) (*AtomicMemoryBudget, PreparedRound, PreparedRound, []func(), error) {
	budget := NewMemoryBudget(policy.MemoryBytes)
	if resources == nil {
		return budget, nil, nil, nil, nil
	}
	if err := owner.Err(); err != nil {
		return nil, nil, nil, nil, err
	}
	if policy.MaxMessageBytes > math.MaxInt64 || policy.MaxMessageBytes > (math.MaxUint64-16384)/256 {
		return nil, nil, nil, nil, ErrMemoryBudget
	}
	work, err := resources.Prepare(RoundSpec{Kind: RoundHead, WorkingBytes: policy.MaxMessageBytes*256 + 16384, ResponseLimit: int64(policy.MaxMessageBytes)})
	if err != nil {
		return nil, nil, nil, nil, err
	}
	control, err := resources.Prepare(RoundSpec{Kind: RoundControl})
	if err != nil {
		return nil, nil, nil, nil, err
	}
	if work == nil || control == nil || work.Bytes() == 0 || control.Bytes() == 0 || control.ControlBytes() < control.Bytes() {
		return nil, nil, nil, nil, fmt.Errorf("subscription: invalid prepared resource amounts: %w", rpc.ErrInvalidRequest)
	}
	if uint64(sources) > math.MaxUint64/control.ControlBytes() || uint64(sources)*control.ControlBytes() > policy.MemoryBytes {
		return nil, nil, nil, nil, ErrMemoryBudget
	}
	maxRound := max(work.Bytes(), control.Bytes())
	release, err := resources.AcquireResident(setup, policy.MemoryBytes, maxRound)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	budget.onDrained = release
	controls := make([]func(), 0, sources)
	for range sources {
		held, err := budget.Reserve(control.ControlBytes())
		if err != nil {
			for _, release := range controls {
				release()
			}
			budget.retire()
			return nil, nil, nil, nil, err
		}
		controls = append(controls, held)
	}
	return budget, work, control, controls, nil
}

func (s *HeadSubscription) subscribeSource(source Source) (transport.Subscription, error) {
	policy := transport.NotificationPolicy{Messages: s.policy.WireMessages, Bytes: s.policy.WireBytes, MaxMessageBytes: s.policy.MaxMessageBytes, Reserve: s.budget.Reserve}
	if s.control == nil {
		return source.SubscribeBounded(s.life, policy, "newHeads")
	}
	ctx := s.life
	cancel := func() {}
	if s.policy.RequestTimeout > 0 {
		ctx, cancel = context.WithTimeout(ctx, s.policy.RequestTimeout)
	}
	defer cancel()
	round, err := awaitRound(s.control, s.life, s.life, ctx)
	if err != nil {
		return nil, err
	}
	defer round.Release()
	return round.Subscribe(ctx, source, policy, "newHeads")
}

func (s *HeadSubscription) decodeNotification(raw []byte) (AnchorNode, PayloadLease, error) {
	if s.work == nil {
		return s.decode(raw)
	}
	round, err := awaitRound(s.work, s.life, s.life, s.life)
	if err != nil {
		return AnchorNode{}, PayloadLease{}, err
	}
	defer round.Release()
	return s.decodeWithRound(s.life, raw, round)
}
