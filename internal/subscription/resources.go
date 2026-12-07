package subscription

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/codermaybe/ethguard/internal/sources/transport"
	"github.com/codermaybe/ethguard/rpc"
)

// Resources grants controlled execution through prepared rounds. MemoryObserver
// records existing lifetimes only and grants no reservation or processing rights.

// Resources connects a stream to its client's ledger without making the
// subscription package depend on runtime or carrying ownership in context.
type Resources interface {
	Prepare(RoundSpec) (PreparedRound, error)
	PrepareInput(life, setup context.Context, input any) (func(), error)
	AcquireResident(ctx context.Context, bytes, maxRound uint64) (func(), error)
}

type RoundKind uint8

const (
	RoundHead RoundKind = iota
	RoundContent
	RoundControl
)

// WorkingBytes preserves the stream's existing conservative processing floor.
// ResponseLimit covers a complete business envelope, including recovery calls.
// Control rounds reuse the client's small receive limits for one duplex source;
// their per-source amount excludes fleet work and HTTP header allowances.
type RoundSpec struct {
	Kind          RoundKind
	WorkingBytes  uint64
	ResponseLimit int64
}

type PreparedRound interface {
	Bytes() uint64
	ControlBytes() uint64
	BeginEntry(life, parent, request context.Context) (Round, error)
}

// Round owns one finite entry and, after admission, its complete working set.
// Processing is borrowed only around pure work, never network or user callbacks.
// Subscribe's later teardown is covered by a separately retained control owner.
type Round interface {
	AwaitAdmission() error
	AcquireProcessing(context.Context) (func(), error)
	Call(context.Context, Source, string, ...any) rpc.Response
	Subscribe(context.Context, Source, transport.NotificationPolicy, string, ...any) (transport.Subscription, error)
	Release()
}

type AdmissionReason uint8

const (
	AdmissionLifecycle AdmissionReason = iota
	AdmissionParent
	AdmissionRequest
	AdmissionResource
)

// AdmissionFailure is committed while admission holds the ledger lock. A later
// context cancellation must not replace this already chosen cause or category.
type AdmissionFailure struct {
	Reason AdmissionReason
	Cause  error
}

func (e *AdmissionFailure) Error() string { return fmt.Sprintf("subscription admission: %v", e.Cause) }

func (e *AdmissionFailure) Unwrap() error { return e.Cause }

func committedResource(err error) bool {
	var failure *AdmissionFailure
	return errors.As(err, &failure) && failure.Reason == AdmissionResource
}

func lifecycleAdmission(err error) bool {
	var failure *AdmissionFailure
	return errors.As(err, &failure) && failure.Reason == AdmissionLifecycle
}

func memoryFailure(err error) bool {
	var failure *AdmissionFailure
	return errors.Is(err, ErrMemoryBudget) || errors.Is(err, rpc.ErrMemoryBudget) || (errors.As(err, &failure) && failure.Reason == AdmissionResource)
}

func awaitRound(prepared PreparedRound, life, parent, request context.Context) (Round, error) {
	round, err := prepared.BeginEntry(life, parent, request)
	if err != nil {
		return nil, err
	}
	if err = round.AwaitAdmission(); err != nil {
		round.Release()
		return nil, err
	}
	return round, nil
}

func subscriptionCancellation(life, parent, request context.Context) error {
	for _, item := range []struct {
		ctx    context.Context
		reason AdmissionReason
	}{{life, AdmissionLifecycle}, {parent, AdmissionParent}, {request, AdmissionRequest}} {
		if item.ctx == nil {
			continue
		}
		err := item.ctx.Err()
		if err == nil {
			if deadline, ok := item.ctx.Deadline(); ok && !time.Now().Before(deadline) {
				err = context.DeadlineExceeded
			}
		}
		if err != nil {
			return &AdmissionFailure{Reason: item.reason, Cause: err}
		}
	}
	return nil
}

// MemoryObservation and MemoryObserver grant accounting only. They cannot
// reserve local capacity, process work or dispatch a call.
type MemoryObservation interface {
	Retain() func()
	Release()
}

type MemoryObserver interface {
	Active(bytes uint64, incomplete, overflow bool) MemoryObservation
	Resident(bytes uint64, incomplete, overflow bool) MemoryObservation
	Activity() MemoryObservation
}

type MemoryObservationOptions struct {
	Observer                             MemoryObserver
	RecoveryBytes                        uint64
	RecoveryIncomplete, RecoveryOverflow bool
	resident                             MemoryObservation
}

func (o *MemoryObservationOptions) active(bytes uint64, incomplete, overflow bool) MemoryObservation {
	if o == nil || o.Observer == nil {
		return nil
	}
	return o.Observer.Active(bytes, incomplete, overflow)
}

func (o *MemoryObservationOptions) activity() MemoryObservation {
	if o == nil || o.Observer == nil {
		return nil
	}
	return o.Observer.Activity()
}

func releaseObservation(o MemoryObservation) {
	if o != nil {
		o.Release()
	}
}

func retainObservation(o MemoryObservation) func() {
	if o == nil {
		return func() {}
	}
	return o.Retain()
}

func (o *MemoryObservationOptions) residentOwner(bytes uint64, overflow bool) MemoryObservation {
	if o == nil || o.Observer == nil {
		return nil
	}
	if o.resident != nil {
		return o.resident
	}
	return o.Observer.Resident(bytes, overflow, overflow)
}

func observedSum(a, b uint64) (uint64, bool) {
	if b > ^uint64(0)-a {
		return ^uint64(0), true
	}
	return a + b, false
}

func observedProduct(a, b uint64) (uint64, bool) {
	if b != 0 && a > ^uint64(0)/b {
		return ^uint64(0), true
	}
	return a * b, false
}
