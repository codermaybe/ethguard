package adapterbridge

import "context"

type SubscriptionKind uint8

const (
	SubscriptionHeads SubscriptionKind = iota + 1
	SubscriptionLogs
	SubscriptionReceipts
)

type SubscriptionDeclaration struct {
	Kind SubscriptionKind
}

type SubscriptionOutcome struct {
	Handled       bool
	NativeStarted bool
	Committed     bool
	CoreErr       error
	AdapterErr    error
}

// SubscriptionOwner supplies the adapter's already allocated lifetime shell.
// Complete only closes its result channels after the shared owner has retired
// all bridge memory; it must not allocate, observe, or process payloads.
type SubscriptionOwner interface {
	Stop()
	Done() <-chan struct{}
	Complete()
}

// InputShape is the finite, conservatively consumed input shape, not its limit.
type InputShape struct {
	Bytes uint64
	Items uint64
}

type SubscriptionScope interface {
	Prepare(check func(InputLimits) (InputShape, error), convert func() error) error
	Stream() (StreamScope, error)
	Bind(owner SubscriptionOwner, run func(SubscriptionOutcome)) error
	Commit() error
}

type StreamScope interface {
	FixedBytes() uint64
	Reserve(uint64) (LocalReservation, error)
	Release()
}

// LocalReservation is an exact, noncopyable reservation. Process borrows the
// owning runtime's processing permit only while this reservation remains live.
type LocalReservation interface {
	Process(context.Context, func() error) error
	Release()
}

// ObservationLease records a lifetime without granting resource capabilities.
type ObservationLease interface {
	Retain() func()
	Release()
}
type SubscriptionObservation interface {
	Input(bytes uint64, incomplete, overflow bool) ObservationLease
	Stream() ObservationLease
}
