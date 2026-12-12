package runtime

import (
	"context"
)

// MemorySnapshot reports live concurrency and subscription accounting for a Runtime.
type MemorySnapshot struct {
	LimitBytes          uint64
	InFlightLight       int
	InFlightHeavy       int
	WaitingCalls        int
	ActiveSyncWrites    int
	ActiveSubscriptions int
	SubscriptionBytes   uint64
	RejectedCalls       uint64
}

// MemoryStatus returns a point-in-time snapshot of runtime concurrency and memory limits.
func (r *Runtime) MemoryStatus() MemorySnapshot {
	subBytes := r.subBytes.Load()
	if subBytes < 0 {
		subBytes = 0
	}
	return MemorySnapshot{
		LimitBytes:          r.limiter.limitBytes,
		InFlightLight:       int(r.limiter.inFlightLight.Load()),
		InFlightHeavy:       int(r.limiter.inFlightHeavy.Load()),
		WaitingCalls:        int(r.limiter.waitingCalls.Load()),
		ActiveSyncWrites:    int(r.limiter.activeSyncWrites.Load()),
		ActiveSubscriptions: int(r.limiter.activeSubs.Load()),
		SubscriptionBytes:   uint64(subBytes),
		RejectedCalls:       r.limiter.rejectedCalls.Load(),
	}
}

// TrackSubscriptionBytes adjusts the tracked subscription byte counter.
func (r *Runtime) TrackSubscriptionBytes(delta int64) {
	r.subBytes.Add(delta)
}

// MaxRequestBytes returns the maximum allowed request size in bytes.
func (r *Runtime) MaxRequestBytes() int {
	return maxRequestBytes
}

// AdmitSubscription claims one subscription slot from the runtime limiter.
func (r *Runtime) AdmitSubscription() (func(), error) {
	return r.limiter.AdmitSubscription()
}

// AcquireSubFetch claims one slot in the subscription fetch lane.
func (r *Runtime) AcquireSubFetch(ctx context.Context) (func(), error) {
	return r.limiter.Acquire(ctx, LaneSubFetch)
}

// AcquireDecode claims one slot in the runtime decode gate.
func (r *Runtime) AcquireDecode(ctx context.Context) (func(), error) {
	return r.decodeGate.Acquire(ctx)
}
